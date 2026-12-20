-- Restore cascading deletion of an org's audit rows. Rows already detached
-- from deleted orgs keep org_id NULL (allowed since 000044) and are left alone.
ALTER TABLE audit_logs DROP CONSTRAINT IF EXISTS audit_logs_org_id_fkey;
ALTER TABLE audit_logs
    ADD CONSTRAINT audit_logs_org_id_fkey
    FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE;

DROP TRIGGER IF EXISTS organizations_preserve_audit_logs ON organizations;
DROP FUNCTION IF EXISTS audit_logs_preserve_deleted_org();
