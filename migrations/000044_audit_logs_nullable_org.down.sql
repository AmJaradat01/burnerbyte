-- Restore NOT NULL on audit_logs.org_id. Platform-level (org-less) rows, and
-- rows kept from deleted orgs (000051), cannot satisfy it. They are moved to
-- audit_logs_platform_archive instead of being destroyed, and 000044 up moves
-- them back, so rolling back and forward again keeps the audit trail intact.
CREATE TABLE IF NOT EXISTS audit_logs_platform_archive (LIKE audit_logs INCLUDING DEFAULTS);

INSERT INTO audit_logs_platform_archive
SELECT * FROM audit_logs WHERE org_id IS NULL;

DELETE FROM audit_logs WHERE org_id IS NULL;
ALTER TABLE audit_logs ALTER COLUMN org_id SET NOT NULL;
