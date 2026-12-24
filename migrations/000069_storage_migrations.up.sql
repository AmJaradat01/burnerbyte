-- Moving stored files between storage providers (1.30).
--
-- A job moves a set of attachment objects to one target provider. The set is
-- either a list of attachment ids or a filter snapshot ("every file matching
-- this filter", resolved when the job starts); with include_new_files the
-- filter is resolved again once the queue drains, so files that arrived in
-- the meantime are moved too. Mode new_files_only moves nothing: it records
-- that the target became the active provider, so new files are written
-- there while existing ones stay where they are.
--
-- Each file of a job is one item. Workers in every API replica claim items
-- with FOR UPDATE SKIP LOCKED and a lease (claimed_until, claim_token), copy
-- the object, verify it (size and SHA-256 of the copy, compared with a
-- re-read from the target) and then switch the attachment's provider and key
-- in one transaction. A worker that dies leaves its items leased; they are
-- claimed again when the lease expires, so a job resumes after a crash or a
-- restart.
--
-- At most one job is active (queued, running, paused or cancelling) at a
-- time, so no two jobs ever move the same file.
CREATE TABLE IF NOT EXISTS storage_migration_jobs (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mode                    TEXT NOT NULL CHECK (mode IN ('move', 'new_files_only')),
    state                   TEXT NOT NULL CHECK (state IN ('queued', 'running', 'paused', 'cancelling', 'cancelled',
                                                           'completed', 'completed_with_errors', 'failed')),
    -- SET NULL keeps the history once a provider is removed; the name is
    -- kept for display. Removing a provider an active job targets is
    -- refused by the application first.
    target_provider_id      UUID REFERENCES storage_providers(id) ON DELETE SET NULL,
    target_provider_name    TEXT NOT NULL,
    selection_kind          TEXT NOT NULL CHECK (selection_kind IN ('ids', 'filter', 'none')),
    -- {"ids": [...]} or {"filter": {...}} with every relative age resolved
    -- to absolute times when the job was created.
    selection               JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(selection) = 'object'),
    include_new_files       BOOLEAN NOT NULL DEFAULT FALSE,
    activated_target        BOOLEAN NOT NULL DEFAULT FALSE,
    -- When the selection was resolved: files created after it are only
    -- added by a catch-up pass of an include_new_files job.
    snapshot_at             TIMESTAMPTZ,
    catchup_passes          INT NOT NULL DEFAULT 0,
    -- What happens to the source copy once a file is moved and verified:
    -- deleted after a short safety window (immediate; downloads that started
    -- on the source keep working), after source_deletion_days, or kept.
    source_deletion         TEXT NOT NULL CHECK (source_deletion IN ('immediate', 'delayed', 'keep')),
    source_deletion_days    INT CHECK (source_deletion_days BETWEEN 1 AND 365),
    concurrency             INT NOT NULL CHECK (concurrency BETWEEN 1 AND 32),
    -- Bytes per second for the whole job, 0 for no limit.
    bandwidth_bytes_per_sec BIGINT NOT NULL DEFAULT 0 CHECK (bandwidth_bytes_per_sec >= 0),
    -- Counters, kept in step with the items in the same transactions.
    total_items             BIGINT NOT NULL DEFAULT 0,
    total_bytes             BIGINT NOT NULL DEFAULT 0,
    moved_items             BIGINT NOT NULL DEFAULT 0,
    moved_bytes             BIGINT NOT NULL DEFAULT 0,
    failed_items            BIGINT NOT NULL DEFAULT 0,
    skipped_items           BIGINT NOT NULL DEFAULT 0,
    cancelled_items         BIGINT NOT NULL DEFAULT 0,
    error                   TEXT,
    created_by              UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at              TIMESTAMPTZ,
    finished_at             TIMESTAMPTZ,
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- Bumped on every change; the progress endpoint's ETag.
    version                 BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT storage_migration_jobs_delay_days CHECK ((source_deletion = 'delayed') = (source_deletion_days IS NOT NULL))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_storage_migration_jobs_active ON storage_migration_jobs ((TRUE))
    WHERE state IN ('queued', 'running', 'paused', 'cancelling');
CREATE INDEX IF NOT EXISTS idx_storage_migration_jobs_created ON storage_migration_jobs (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_storage_migration_jobs_target ON storage_migration_jobs (target_provider_id) WHERE target_provider_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_storage_migration_jobs_created_by ON storage_migration_jobs (created_by) WHERE created_by IS NOT NULL;

-- attachment_id and the provider ids carry no foreign keys: an item is the
-- record of what happened to a file and outlives it.
CREATE TABLE IF NOT EXISTS storage_migration_items (
    id                 BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    job_id             UUID NOT NULL REFERENCES storage_migration_jobs(id) ON DELETE CASCADE,
    attachment_id      UUID NOT NULL,
    filename           TEXT NOT NULL DEFAULT '',
    size_bytes         BIGINT NOT NULL DEFAULT 0,
    source_provider_id UUID NOT NULL,
    source_key         TEXT NOT NULL,
    -- The key on the target: the source key, or a fresh one when the target
    -- already has that key waiting to be deleted or kept from an earlier
    -- move, so a pending deletion can never remove the new copy.
    target_key         TEXT,
    state              TEXT NOT NULL DEFAULT 'pending'
                       CHECK (state IN ('pending', 'copying', 'moved', 'skipped', 'failed', 'cancelled')),
    attempts           INT NOT NULL DEFAULT 0,
    last_error         TEXT,
    checksum_sha256    TEXT,
    next_attempt_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    claimed_until      TIMESTAMPTZ,
    claim_token        UUID,
    -- After a move: the source copy is scheduled for deletion (queued in
    -- storage_deletion_queue, due at source_delete_at), kept, or released
    -- (queued for deletion with the file, or when the owner let it go).
    source_state       TEXT CHECK (source_state IN ('scheduled', 'kept', 'released')),
    source_delete_at   TIMESTAMPTZ,
    finished_at        TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (job_id, attachment_id)
);

-- Claiming: the due pending items of a job, and expired leases.
CREATE INDEX IF NOT EXISTS idx_storage_migration_items_claim ON storage_migration_items (job_id, next_attempt_at)
    WHERE state IN ('pending', 'copying');
-- The failure report.
CREATE INDEX IF NOT EXISTS idx_storage_migration_items_failed ON storage_migration_items (job_id, id) WHERE state = 'failed';
-- The rate over the last minute.
CREATE INDEX IF NOT EXISTS idx_storage_migration_items_finished ON storage_migration_items (job_id, finished_at) WHERE state = 'moved';
-- The stored-files list shows a file's move in progress.
CREATE INDEX IF NOT EXISTS idx_storage_migration_items_inflight ON storage_migration_items (attachment_id)
    WHERE state IN ('pending', 'copying');
-- The orphan sweep must not take a copy being written, nor a kept source
-- copy, for an orphan.
CREATE INDEX IF NOT EXISTS idx_storage_migration_items_target_key ON storage_migration_items (target_key)
    WHERE state IN ('pending', 'copying') AND target_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_storage_migration_items_kept ON storage_migration_items (source_provider_id, source_key)
    WHERE source_state = 'kept';
-- Deleting a file releases its kept and scheduled source copies.
CREATE INDEX IF NOT EXISTS idx_storage_migration_items_retained_attachment ON storage_migration_items (attachment_id)
    WHERE source_state IN ('scheduled', 'kept');

-- When a file is deleted (by any statement or cascade: expiry, inbox, org
-- deletion), its own object is queued for deletion as before, and so is
-- every source copy a move kept or scheduled for later deletion: a kept copy
-- lives as long as the file, not longer.
CREATE OR REPLACE FUNCTION enqueue_attachment_storage_deletion() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO storage_deletion_queue (provider_id, storage_key)
    SELECT DISTINCT provider_id, storage_key FROM deleted_attachments WHERE storage_key <> ''
    ON CONFLICT (provider_id, storage_key) DO NOTHING;

    -- A copy waiting out its deletion delay is deleted now.
    UPDATE storage_deletion_queue q
       SET next_attempt_at = LEAST(q.next_attempt_at, NOW())
      FROM storage_migration_items it
      JOIN deleted_attachments d ON d.id = it.attachment_id
     WHERE it.source_state = 'scheduled'
       AND q.provider_id = it.source_provider_id AND q.storage_key = it.source_key;

    -- A kept copy is queued.
    WITH released AS (
        UPDATE storage_migration_items it
           SET source_state = 'released', source_delete_at = NOW()
          FROM deleted_attachments d
         WHERE it.attachment_id = d.id AND it.source_state = 'kept'
        RETURNING it.source_provider_id, it.source_key
    )
    INSERT INTO storage_deletion_queue (provider_id, storage_key)
    SELECT DISTINCT source_provider_id, source_key FROM released WHERE source_key <> ''
    ON CONFLICT (provider_id, storage_key) DO NOTHING;
    RETURN NULL;
END;
$$;
