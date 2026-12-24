-- Quarter-hour activity rollups for the analytics range view.
--
-- The daily_* tables bucket by UTC calendar day, so they cannot be re-cut
-- into another time zone's days, and hourly_email_stats covers emails only,
-- per org. These tables keep emails received, inboxes created and storage
-- added per org and per team in 15-minute buckets (bucket_start is the UTC
-- instant the bucket begins). Every UTC offset in use is a multiple of 15
-- minutes (+05:30, +05:45, +12:45, ...), so the hour, day, week and month
-- boundaries of any IANA zone fall on a bucket edge, and the range queries
-- can group them with AT TIME ZONE exactly, across DST changes too.
--
-- Rows are sparse (a bucket only exists once something happened in it): at
-- most 35,040 rows per org or team per year. The primary keys lead with the
-- owner and then bucket_start, which is the shape of every read (one owner,
-- one time range) and also serves the foreign keys.
CREATE TABLE org_activity_buckets (
    org_id          UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    bucket_start    TIMESTAMPTZ NOT NULL,
    emails_received INT         NOT NULL DEFAULT 0,
    inboxes_created INT         NOT NULL DEFAULT 0,
    storage_bytes   BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (org_id, bucket_start),
    CONSTRAINT org_activity_buckets_quarter_hour CHECK (EXTRACT(EPOCH FROM bucket_start)::BIGINT % 900 = 0)
);

CREATE TABLE team_activity_buckets (
    team_id         UUID        NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    bucket_start    TIMESTAMPTZ NOT NULL,
    emails_received INT         NOT NULL DEFAULT 0,
    inboxes_created INT         NOT NULL DEFAULT 0,
    storage_bytes   BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (team_id, bucket_start),
    CONSTRAINT team_activity_buckets_quarter_hour CHECK (EXTRACT(EPOCH FROM bucket_start)::BIGINT % 900 = 0)
);

-- Backfill from the existing rollups, whose dates are UTC days.
--
-- Emails keep their hour where hourly_email_stats has it. What the daily
-- tables hold beyond that (inboxes, storage, team activity, and emails from
-- before hourly stats existed) has no time of day, so it is placed at 12:00
-- UTC: a day then stays the same calendar day in every zone from UTC-11 to
-- UTC+11, which is where daily and coarser buckets would otherwise shift.
INSERT INTO org_activity_buckets (org_id, bucket_start, emails_received)
SELECT org_id, (date + make_interval(hours => hour)) AT TIME ZONE 'UTC', emails_received
FROM hourly_email_stats
WHERE emails_received > 0;

INSERT INTO org_activity_buckets (org_id, bucket_start, emails_received, inboxes_created, storage_bytes)
SELECT d.org_id,
       (d.date + INTERVAL '12 hours') AT TIME ZONE 'UTC',
       GREATEST(d.emails_received - COALESCE(h.emails, 0), 0),
       d.inboxes_created,
       d.storage_bytes
FROM daily_email_stats d
LEFT JOIN (
    SELECT org_id, date, SUM(emails_received) AS emails
    FROM hourly_email_stats
    GROUP BY org_id, date
) h ON h.org_id = d.org_id AND h.date = d.date
WHERE d.emails_received > COALESCE(h.emails, 0) OR d.inboxes_created > 0 OR d.storage_bytes > 0
ON CONFLICT (org_id, bucket_start) DO UPDATE SET
    emails_received = org_activity_buckets.emails_received + EXCLUDED.emails_received,
    inboxes_created = org_activity_buckets.inboxes_created + EXCLUDED.inboxes_created,
    storage_bytes   = org_activity_buckets.storage_bytes + EXCLUDED.storage_bytes;

INSERT INTO team_activity_buckets (team_id, bucket_start, emails_received, inboxes_created, storage_bytes)
SELECT team_id, (date + INTERVAL '12 hours') AT TIME ZONE 'UTC', emails_received, inboxes_created, storage_bytes
FROM daily_team_email_stats
WHERE emails_received > 0 OR inboxes_created > 0 OR storage_bytes > 0;
