-- Also drop the archive a rollback of 000044 may have left behind: it holds
-- audit_logs rows, and with the table gone there is nothing to restore it to.
DROP TABLE IF EXISTS audit_logs_platform_archive;
DROP TABLE IF EXISTS audit_logs;
