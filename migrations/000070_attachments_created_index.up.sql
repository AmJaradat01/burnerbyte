-- The stored-files list (Settings, Stored files; GET /admin/storage/files)
-- pages through attachments newest first by default (keyset on created_at,
-- id) and filters them by age. On 200,000 attachments a page went from a
-- full scan and sort (~110 ms) to an index scan (~1.5 ms).
-- CONCURRENTLY builds it without blocking writes; it must be the only
-- statement in the file. If a build is interrupted it leaves an INVALID
-- index: drop it (DROP INDEX CONCURRENTLY idx_attachments_created) and run the migration again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachments_created ON attachments (created_at, id);
