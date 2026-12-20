-- Deleting an organization cascaded to its audit_logs, so the record of what
-- happened in the org (including who deleted what, and the deletion itself)
-- disappeared with it. Keep the rows instead: the FK now sets org_id to NULL,
-- and a BEFORE DELETE trigger first stamps each row's metadata with the org's
-- id and name so the history stays attributable. Rows with a NULL org_id are
-- listed by the system-admin platform audit view (GET /admin/audit).

CREATE OR REPLACE FUNCTION audit_logs_preserve_deleted_org() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE audit_logs
       SET metadata = COALESCE(metadata, '{}'::jsonb)
                      || jsonb_build_object('deleted_org_id', OLD.id::text,
                                            'deleted_org_name', OLD.name)
     WHERE org_id = OLD.id;
    RETURN OLD;
END;
$$;

DROP TRIGGER IF EXISTS organizations_preserve_audit_logs ON organizations;
CREATE TRIGGER organizations_preserve_audit_logs
    BEFORE DELETE ON organizations
    FOR EACH ROW EXECUTE FUNCTION audit_logs_preserve_deleted_org();

ALTER TABLE audit_logs DROP CONSTRAINT IF EXISTS audit_logs_org_id_fkey;
ALTER TABLE audit_logs
    ADD CONSTRAINT audit_logs_org_id_fkey
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE SET NULL;
