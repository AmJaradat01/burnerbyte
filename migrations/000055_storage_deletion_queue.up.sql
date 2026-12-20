-- Object-storage keys whose database rows are gone and whose objects must be
-- removed from MinIO / the local filesystem.
--
-- Attachments are deleted almost exclusively by cascade (email expiry, inbox
-- and domain/team/org deletion, transfers), so no application code path ever
-- saw the storage_key of the rows it removed and the objects leaked. An
-- AFTER DELETE trigger on attachments captures every key no matter which
-- statement or cascade removed the row; the storage_deletion worker drains
-- the queue with retries.
CREATE TABLE IF NOT EXISTS storage_deletion_queue (
    storage_key     TEXT PRIMARY KEY,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    attempts        INT NOT NULL DEFAULT 0,
    last_error      TEXT,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_storage_deletion_queue_due
    ON storage_deletion_queue (next_attempt_at);

-- The orphan sweeper and the local-file authorization both look attachments
-- up by key.
CREATE INDEX IF NOT EXISTS idx_attachments_storage_key ON attachments (storage_key);

CREATE OR REPLACE FUNCTION enqueue_attachment_storage_deletion() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO storage_deletion_queue (storage_key)
    SELECT DISTINCT storage_key FROM deleted_attachments WHERE storage_key <> ''
    ON CONFLICT (storage_key) DO NOTHING;
    RETURN NULL;
END;
$$;

-- Statement-level with a transition table: one INSERT per DELETE statement
-- (including each cascaded delete) instead of one per row.
DROP TRIGGER IF EXISTS attachments_enqueue_storage_deletion ON attachments;
CREATE TRIGGER attachments_enqueue_storage_deletion
    AFTER DELETE ON attachments
    REFERENCING OLD TABLE AS deleted_attachments
    FOR EACH STATEMENT
    EXECUTE FUNCTION enqueue_attachment_storage_deletion();
