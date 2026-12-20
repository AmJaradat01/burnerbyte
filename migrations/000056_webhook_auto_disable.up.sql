-- Consecutive delivery failures (reset on any success) and the audit trail
-- for webhooks the dispatcher disables automatically. failure_count keeps
-- its existing meaning; it is periodically reset by the webhook_retry job
-- and so cannot be used to detect a persistently dead endpoint.
ALTER TABLE webhooks
    ADD COLUMN IF NOT EXISTS consecutive_failures INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS disabled_reason      TEXT,
    ADD COLUMN IF NOT EXISTS disabled_at          TIMESTAMPTZ;
