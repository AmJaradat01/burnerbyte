-- Index for attachments.provider_id (per-provider usage, the refusal to
-- remove a provider that still holds objects, and the FK check when a
-- provider row is deleted). CONCURRENTLY builds it without blocking writes;
-- it must be the only statement in the file, because it cannot run inside a
-- transaction block. If a build is interrupted it leaves an INVALID index:
-- drop it (DROP INDEX CONCURRENTLY idx_attachments_provider_id) and run the
-- migration again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachments_provider_id ON attachments (provider_id);
