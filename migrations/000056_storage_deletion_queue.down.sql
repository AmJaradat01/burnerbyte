DROP TRIGGER IF EXISTS attachments_enqueue_storage_deletion ON attachments;
DROP FUNCTION IF EXISTS enqueue_attachment_storage_deletion();
DROP INDEX IF EXISTS idx_attachments_storage_key;
DROP TABLE IF EXISTS storage_deletion_queue;
