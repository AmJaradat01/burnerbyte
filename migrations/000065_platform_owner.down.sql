DROP TRIGGER IF EXISTS users_keep_owner_admin ON users;
DROP FUNCTION IF EXISTS users_keep_owner_admin();
DROP TRIGGER IF EXISTS platform_owner_no_delete ON platform_owner;
DROP FUNCTION IF EXISTS platform_owner_no_delete();
DROP TRIGGER IF EXISTS platform_owner_is_admin ON platform_owner;
DROP FUNCTION IF EXISTS platform_owner_is_admin();
DROP TABLE IF EXISTS platform_owner;
