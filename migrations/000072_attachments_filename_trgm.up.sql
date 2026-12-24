-- The stored-files list (Settings, Stored files; GET /admin/storage/files)
-- searches attachments by part of their filename (ILIKE '%text%'), for the
-- page and for the totals of the filter. A trigram index serves that match;
-- on 200,000 attachments the totals went from a full scan to a bitmap index
-- scan of well under a millisecond.
-- CONCURRENTLY builds it without blocking writes; it must be the only
-- statement in the file. If a build is interrupted it leaves an INVALID
-- index: drop it (DROP INDEX CONCURRENTLY idx_attachments_filename_trgm)
-- and run the migration again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachments_filename_trgm ON attachments USING gin (filename gin_trgm_ops);
