-- Back to one storage backend. Objects on providers other than the
-- bootstrap one stay where they are but are no longer referenced by the
-- older release; move them back to the bootstrap provider before rolling
-- back (see UPGRADING.md).
CREATE OR REPLACE FUNCTION enqueue_attachment_storage_deletion() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO storage_deletion_queue (storage_key)
    SELECT DISTINCT storage_key FROM deleted_attachments WHERE storage_key <> ''
    ON CONFLICT (storage_key) DO NOTHING;
    RETURN NULL;
END;
$$;

ALTER TABLE storage_deletion_queue DROP CONSTRAINT IF EXISTS storage_deletion_queue_provider_id_fkey;
-- One queued row per key: keep the bootstrap provider's copy when a key is
-- queued on several providers.
DELETE FROM storage_deletion_queue q
 USING storage_deletion_queue o
 WHERE q.storage_key = o.storage_key
   AND q.provider_id <> o.provider_id
   AND (o.provider_id = 'b0075742-0000-4000-8000-000000000001'
        OR (q.provider_id <> 'b0075742-0000-4000-8000-000000000001' AND q.provider_id > o.provider_id));
ALTER TABLE storage_deletion_queue DROP CONSTRAINT IF EXISTS storage_deletion_queue_pkey;
ALTER TABLE storage_deletion_queue ADD CONSTRAINT storage_deletion_queue_pkey PRIMARY KEY (storage_key);
ALTER TABLE storage_deletion_queue DROP COLUMN IF EXISTS provider_id;

ALTER TABLE attachments DROP CONSTRAINT IF EXISTS attachments_provider_id_fkey;
ALTER TABLE attachments DROP COLUMN IF EXISTS provider_id;

DROP TRIGGER IF EXISTS storage_providers_one_active ON storage_providers;
DROP FUNCTION IF EXISTS storage_providers_one_active();
DROP TABLE IF EXISTS storage_providers;
