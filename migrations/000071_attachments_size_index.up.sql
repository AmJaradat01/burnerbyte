-- The stored-files list (Settings, Stored files; GET /admin/storage/files)
-- can page through attachments by size (keyset on size_bytes, id). On
-- 200,000 attachments a page went from a full scan and sort to an index
-- scan (~4 ms).
-- CONCURRENTLY builds it without blocking writes; it must be the only
-- statement in the file. If a build is interrupted it leaves an INVALID
-- index: drop it (DROP INDEX CONCURRENTLY idx_attachments_size) and run the migration again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachments_size ON attachments (size_bytes, id);
