-- Transactional outbox for the side effects of storing a received email.
--
-- smtpd used to fire an email's webhook, audit entry and realtime event after
-- the email's transaction committed, so a crash (or Redis being down) between
-- the commit and those calls lost them, and a replay of the message skipped
-- them because the email already existed. Now the email's transaction also
-- inserts one row here, naming the effects still to perform (pending). smtpd
-- performs them right after the commit and removes each one it completed; a
-- row with effects left is claimed again by the outbox worker once it is due
-- (next_attempt_at), with FOR UPDATE SKIP LOCKED, so any number of smtpd
-- replicas can share the table. Every effect is safe to repeat: the webhook
-- event keeps its id (id below) on every delivery, the audit entry's id is
-- the event id, and realtime clients ignore an event they have already seen.
--
-- status: pending (effects left), done (none left; pruned after
-- workers.outbox_retention) or dead (an effect kept failing for longer than
-- workers.outbox_max_age; shown to system admins, who can retry or discard
-- it). payload holds what the effects need and is cleared once the row is
-- done, so the outbox keeps no message metadata longer than necessary.
CREATE TABLE event_outbox (
    id              UUID        PRIMARY KEY,
    event           TEXT        NOT NULL,
    aggregate_id    UUID        NOT NULL,
    org_id          UUID,
    payload         JSONB,
    pending         TEXT[]      NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'pending'
                                CONSTRAINT event_outbox_status CHECK (status IN ('pending', 'done', 'dead')),
    attempts        INT         NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    last_error      TEXT,
    created_at      TIMESTAMPTZ NOT NULL,
    completed_at    TIMESTAMPTZ
);

-- The worker's claim: due rows that still have effects.
CREATE INDEX event_outbox_due ON event_outbox (next_attempt_at) WHERE status = 'pending';
-- The admin dead-letter list, newest first.
CREATE INDEX event_outbox_dead ON event_outbox (created_at DESC) WHERE status = 'dead';
-- Retention of completed rows.
CREATE INDEX event_outbox_completed ON event_outbox (completed_at) WHERE status = 'done';

-- The analytics counts of a stored email, written in the email's own
-- transaction (so they count every stored email exactly once) and folded
-- into the counter and rollup tables right after the commit by smtpd, many
-- at a time. Writing the shared counter rows directly in every email's
-- transaction would hold their locks until its commit and serialize all
-- mail stored for one organization. They used to be updated by the api's
-- realtime subscriber: once per api replica, and not at all when the event
-- was lost. hour is the hour of day the email arrived (-1: none);
-- counted_at is when it was stored, which fixes its day and quarter-hour.
CREATE TABLE email_count_deltas (
    id            BIGSERIAL   PRIMARY KEY,
    org_id        UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    team_id       UUID        REFERENCES teams(id) ON DELETE SET NULL,
    counted_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    size_bytes    BIGINT      NOT NULL,
    hour          INT         NOT NULL,
    domain_name   TEXT        NOT NULL DEFAULT '',
    sender_domain TEXT        NOT NULL DEFAULT ''
);
CREATE INDEX email_count_deltas_org ON email_count_deltas (org_id);
CREATE INDEX email_count_deltas_team ON email_count_deltas (team_id);

-- A webhook delivery's id (X-BurnerByte-Delivery-ID, stored as
-- idempotency_key) is the same for every attempt, and now also for every
-- redelivery of the same event. The unique index made every log row after
-- the first one of a delivery fail to insert, so retries were never logged.
-- The plain index from 000012 still serves lookups by key.
DROP INDEX IF EXISTS idx_webhook_delivery_logs_idempotency_key_unique;
