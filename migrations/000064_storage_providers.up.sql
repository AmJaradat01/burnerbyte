-- Object storage providers (1.30).
--
-- Attachments can live on several providers at once: every stored object
-- records which provider holds it, one provider is active and receives new
-- writes, and reads, downloads and deletes always go to the object's own
-- provider.
--
-- storage_providers holds each provider's settings. config is the
-- non-secret part (bucket, endpoint, region, auth mode, access key ID) and is
-- returned by the admin API; secret_encrypted is the credential, encrypted by
-- the application with encryption.key, never returned and never logged.
--
-- The bootstrap provider (managed_by_config) is the storage every existing
-- install already uses: the minio: section of config.yaml / BB_MINIO_*
-- (with the 1.29 admin editor's saved settings on top), or the local
-- ./data/attachments directory when no MinIO endpoint is configured. Its
-- kind and settings are resolved from that configuration by the application
-- at startup, not stored here, so the minio: settings keep working exactly as
-- before. This migration creates it as the active provider and points every
-- existing attachment at it.
CREATE TABLE IF NOT EXISTS storage_providers (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    kind              TEXT NOT NULL CHECK (kind IN ('minio', 'local', 's3', 'r2', 'azure', 'gcs')),
    name              TEXT NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    config            JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(config) = 'object'),
    secret_encrypted  TEXT,
    managed_by_config BOOLEAN NOT NULL DEFAULT FALSE,
    is_active         BOOLEAN NOT NULL DEFAULT FALSE,
    created_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_by        UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_test_at      TIMESTAMPTZ,
    last_test_ok      BOOLEAN,
    last_test_message TEXT
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_storage_providers_name ON storage_providers (lower(btrim(name)));
-- At most one active provider and at most one config-managed provider...
CREATE UNIQUE INDEX IF NOT EXISTS uq_storage_providers_active ON storage_providers ((TRUE)) WHERE is_active;
CREATE UNIQUE INDEX IF NOT EXISTS uq_storage_providers_config ON storage_providers ((TRUE)) WHERE managed_by_config;
CREATE INDEX IF NOT EXISTS idx_storage_providers_created_by ON storage_providers (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_storage_providers_updated_by ON storage_providers (updated_by) WHERE updated_by IS NOT NULL;

-- ...and at least one: checked when each transaction commits, so switching
-- the active provider (clear the old flag, then set the new one) passes
-- through no state another session can see.
CREATE OR REPLACE FUNCTION storage_providers_one_active() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM storage_providers)
       AND (SELECT count(*) FROM storage_providers WHERE is_active) <> 1 THEN
        RAISE EXCEPTION 'exactly one storage provider must be active'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'storage_providers_one_active';
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS storage_providers_one_active ON storage_providers;
CREATE CONSTRAINT TRIGGER storage_providers_one_active
    AFTER INSERT OR UPDATE OR DELETE ON storage_providers
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION storage_providers_one_active();

-- The bootstrap provider, with a fixed id the application recognises. kind
-- 'minio' is the initial kind; the application settles it from the
-- configuration on first start (it becomes 'local' when no MinIO endpoint is
-- configured).
INSERT INTO storage_providers (id, kind, name, config, managed_by_config, is_active)
VALUES ('b0075742-0000-4000-8000-000000000001', 'minio', 'Bundled storage',
        '{"bootstrap_resolved": false}'::jsonb, TRUE, TRUE)
ON CONFLICT (id) DO NOTHING;

-- Every attachment records its provider. Adding a column with a constant
-- default is a catalogue-only change since PostgreSQL 11: existing rows read
-- the default without the table being rewritten, so the ACCESS EXCLUSIVE
-- lock is held for milliseconds however many rows there are. The default is
-- then dropped (also catalogue-only; existing rows keep the value), so a
-- writer that forgets the provider fails instead of silently writing to the
-- bootstrap one.
ALTER TABLE attachments ADD COLUMN IF NOT EXISTS provider_id UUID NOT NULL
    DEFAULT 'b0075742-0000-4000-8000-000000000001';
ALTER TABLE attachments ALTER COLUMN provider_id DROP DEFAULT;
-- NOT VALID: new rows are checked from now on; existing rows (which all hold
-- the bootstrap id) are validated by 000066 under a lock that does not block
-- reads or writes.
ALTER TABLE attachments DROP CONSTRAINT IF EXISTS attachments_provider_id_fkey;
ALTER TABLE attachments ADD CONSTRAINT attachments_provider_id_fkey
    FOREIGN KEY (provider_id) REFERENCES storage_providers(id) ON DELETE RESTRICT NOT VALID;

-- The deletion queue is keyed by provider and key: the same key can exist on
-- two providers (an object copied by a move), and each copy is deleted from
-- its own provider. The queue is small (it holds keys waiting to be
-- deleted), so rebuilding its primary key is quick.
ALTER TABLE storage_deletion_queue ADD COLUMN IF NOT EXISTS provider_id UUID NOT NULL
    DEFAULT 'b0075742-0000-4000-8000-000000000001';
ALTER TABLE storage_deletion_queue ALTER COLUMN provider_id DROP DEFAULT;
ALTER TABLE storage_deletion_queue DROP CONSTRAINT IF EXISTS storage_deletion_queue_pkey;
ALTER TABLE storage_deletion_queue ADD CONSTRAINT storage_deletion_queue_pkey PRIMARY KEY (provider_id, storage_key);
ALTER TABLE storage_deletion_queue DROP CONSTRAINT IF EXISTS storage_deletion_queue_provider_id_fkey;
ALTER TABLE storage_deletion_queue ADD CONSTRAINT storage_deletion_queue_provider_id_fkey
    FOREIGN KEY (provider_id) REFERENCES storage_providers(id) ON DELETE RESTRICT;

CREATE OR REPLACE FUNCTION enqueue_attachment_storage_deletion() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO storage_deletion_queue (provider_id, storage_key)
    SELECT DISTINCT provider_id, storage_key FROM deleted_attachments WHERE storage_key <> ''
    ON CONFLICT (provider_id, storage_key) DO NOTHING;
    RETURN NULL;
END;
$$;
