-- Restores the 000064 deletion trigger function and drops the move tables.
-- Source copies a move kept are not queued for deletion by this: their
-- record goes with the tables.
CREATE OR REPLACE FUNCTION enqueue_attachment_storage_deletion() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO storage_deletion_queue (provider_id, storage_key)
    SELECT DISTINCT provider_id, storage_key FROM deleted_attachments WHERE storage_key <> ''
    ON CONFLICT (provider_id, storage_key) DO NOTHING;
    RETURN NULL;
END;
$$;

DROP TABLE IF EXISTS storage_migration_items;
DROP TABLE IF EXISTS storage_migration_jobs;
