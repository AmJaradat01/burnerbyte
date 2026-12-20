-- The lower-casing of stored addresses is not reversible (the original case
-- was not kept) and is harmless to leave in place; only the index is dropped.
DROP INDEX IF EXISTS users_email_lower_key;
