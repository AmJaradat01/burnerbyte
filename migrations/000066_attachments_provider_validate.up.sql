-- Validates the attachments.provider_id foreign key added NOT VALID by
-- 000064. VALIDATE CONSTRAINT takes SHARE UPDATE EXCLUSIVE, which does not
-- block reads or writes of attachments, so mail keeps being stored while
-- the existing rows are checked. It runs as its own migration (its own
-- transaction) so 000064's brief ACCESS EXCLUSIVE lock is not held for the
-- length of this scan.
ALTER TABLE attachments VALIDATE CONSTRAINT attachments_provider_id_fkey;
