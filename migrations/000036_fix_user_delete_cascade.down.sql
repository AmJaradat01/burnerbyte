-- Revert foreign key constraints back to original (no cascade), and restore
-- the NOT NULL constraints the up migration dropped.

ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_created_by_fkey;
ALTER TABLE api_keys ADD CONSTRAINT api_keys_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id);

ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_revoked_by_fkey;
ALTER TABLE api_keys ADD CONSTRAINT api_keys_revoked_by_fkey FOREIGN KEY (revoked_by) REFERENCES users(id);

ALTER TABLE webhooks DROP CONSTRAINT IF EXISTS webhooks_created_by_fkey;
ALTER TABLE webhooks ADD CONSTRAINT webhooks_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id);

ALTER TABLE audit_logs DROP CONSTRAINT IF EXISTS audit_logs_actor_id_fkey;
ALTER TABLE audit_logs ADD CONSTRAINT audit_logs_actor_id_fkey FOREIGN KEY (actor_id) REFERENCES users(id);

ALTER TABLE domain_assignments DROP CONSTRAINT IF EXISTS domain_assignments_assigned_by_fkey;
ALTER TABLE domain_assignments ADD CONSTRAINT domain_assignments_assigned_by_fkey FOREIGN KEY (assigned_by) REFERENCES users(id);

ALTER TABLE inboxes DROP CONSTRAINT IF EXISTS inboxes_created_by_fkey;
ALTER TABLE inboxes ADD CONSTRAINT inboxes_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id);

ALTER TABLE invites DROP CONSTRAINT IF EXISTS invites_invited_by_fkey;
ALTER TABLE invites ADD CONSTRAINT invites_invited_by_fkey FOREIGN KEY (invited_by) REFERENCES users(id);

ALTER TABLE setup_state DROP CONSTRAINT IF EXISTS setup_state_completed_by_fkey;
ALTER TABLE setup_state ADD CONSTRAINT setup_state_completed_by_fkey FOREIGN KEY (completed_by) REFERENCES users(id);

-- Restore NOT NULL on the columns that had it before 000036. While 000036 was
-- applied, deleting a user set these to NULL, and those rows cannot satisfy the
-- old constraint. Rather than delete them (inboxes, webhooks and API keys that
-- other people still use), the constraint is restored only on a column that has
-- no NULLs, and a NOTICE names any column left nullable so an administrator can
-- reassign the rows and add the constraint by hand.
DO $$
DECLARE
    col record;
    nulls bigint;
BEGIN
    FOR col IN
        SELECT * FROM (VALUES
            ('api_keys', 'created_by'),
            ('webhooks', 'created_by'),
            ('inboxes',  'created_by')
        ) AS c(tbl, name)
    LOOP
        EXECUTE format('SELECT count(*) FROM %I WHERE %I IS NULL', col.tbl, col.name) INTO nulls;
        IF nulls = 0 THEN
            EXECUTE format('ALTER TABLE %I ALTER COLUMN %I SET NOT NULL', col.tbl, col.name);
        ELSE
            RAISE NOTICE '000036 down: %.% has % row(s) whose creator was deleted; left nullable. Reassign them, then run: ALTER TABLE % ALTER COLUMN % SET NOT NULL',
                col.tbl, col.name, nulls, col.tbl, col.name;
        END IF;
    END LOOP;
END
$$;
