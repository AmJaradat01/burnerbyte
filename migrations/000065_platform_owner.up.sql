-- The platform owner (1.30): exactly one account, a system admin, that alone
-- may change object storage (add, edit, test, activate or remove providers,
-- and start, pause, resume or cancel file moves) and hand the role to another
-- system admin. Other system admins can read storage status only.
--
-- A single-row table (id is always TRUE) makes "at most one owner" a primary
-- key, and a transfer is one UPDATE of that row, so two concurrent transfers
-- serialize on its row lock and the second one sees the first's result.
-- user_id is ON DELETE RESTRICT: the owner's account cannot be deleted until
-- ownership is transferred, and the row itself cannot be deleted (trigger
-- below), so once there is an owner there always is one.
CREATE TABLE IF NOT EXISTS platform_owner (
    id               BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    user_id          UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    since            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- How the current owner got the role: 'setup' (completed the setup
    -- wizard), 'oldest_admin' (this migration's fallback, see below) or
    -- 'transfer'.
    assigned_via     TEXT NOT NULL CHECK (assigned_via IN ('setup', 'oldest_admin', 'transfer')),
    previous_user_id UUID REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_platform_owner_user ON platform_owner (user_id);
CREATE INDEX IF NOT EXISTS idx_platform_owner_previous_user ON platform_owner (previous_user_id) WHERE previous_user_id IS NOT NULL;

-- The owner is always a system admin.
CREATE OR REPLACE FUNCTION platform_owner_is_admin() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM users WHERE id = NEW.user_id AND is_system_admin) THEN
        RAISE EXCEPTION 'the platform owner must be a system admin'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'platform_owner_is_admin';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS platform_owner_is_admin ON platform_owner;
CREATE TRIGGER platform_owner_is_admin
    BEFORE INSERT OR UPDATE ON platform_owner
    FOR EACH ROW EXECUTE FUNCTION platform_owner_is_admin();

CREATE OR REPLACE FUNCTION platform_owner_no_delete() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'the platform owner cannot be removed, only transferred'
        USING ERRCODE = 'check_violation', CONSTRAINT = 'platform_owner_no_delete';
END;
$$;
DROP TRIGGER IF EXISTS platform_owner_no_delete ON platform_owner;
CREATE TRIGGER platform_owner_no_delete
    BEFORE DELETE ON platform_owner
    FOR EACH ROW EXECUTE FUNCTION platform_owner_no_delete();

-- A system admin who is the owner cannot be demoted.
CREATE OR REPLACE FUNCTION users_keep_owner_admin() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.is_system_admin AND NOT NEW.is_system_admin
       AND EXISTS (SELECT 1 FROM platform_owner WHERE user_id = OLD.id) THEN
        RAISE EXCEPTION 'the platform owner must stay a system admin; transfer ownership first'
            USING ERRCODE = 'check_violation', CONSTRAINT = 'users_keep_owner_admin';
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS users_keep_owner_admin ON users;
CREATE TRIGGER users_keep_owner_admin
    BEFORE UPDATE OF is_system_admin ON users
    FOR EACH ROW EXECUTE FUNCTION users_keep_owner_admin();

-- Backfill. The owner is the account that completed setup
-- (setup_state.completed_by) when it still exists and is still a system
-- admin. When it is NULL (the account was deleted, or the install predates
-- the column being set) or no longer an admin, the oldest system admin
-- (earliest created_at, then lowest id) becomes the owner, and the row says
-- so: assigned_via = 'oldest_admin'. A fresh database (setup not completed)
-- gets no owner here; completing the setup wizard creates it.
INSERT INTO platform_owner (id, user_id, assigned_via)
SELECT TRUE, c.id, c.via FROM (
    SELECT u.id, 'setup' AS via, 0 AS pri
      FROM setup_state s JOIN users u ON u.id = s.completed_by
     WHERE s.completed AND u.is_system_admin
    UNION ALL
    SELECT o.id, 'oldest_admin', 1
      FROM (SELECT id FROM users WHERE is_system_admin ORDER BY created_at, id LIMIT 1) o
     WHERE EXISTS (SELECT 1 FROM setup_state WHERE completed)
) c
ORDER BY c.pri
LIMIT 1
ON CONFLICT (id) DO NOTHING;

DO $$
DECLARE r RECORD;
BEGIN
    SELECT p.assigned_via, u.email INTO r FROM platform_owner p JOIN users u ON u.id = p.user_id;
    IF FOUND THEN
        RAISE NOTICE 'platform owner: % (assigned via %)', r.email, r.assigned_via;
    ELSE
        RAISE NOTICE 'platform owner: none yet (setup not completed)';
    END IF;
END;
$$;
