ALTER TABLE webhooks
    DROP COLUMN IF EXISTS consecutive_failures,
    DROP COLUMN IF EXISTS disabled_reason,
    DROP COLUMN IF EXISTS disabled_at;
