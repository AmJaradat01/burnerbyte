-- Email addresses were stored as typed on some paths (setup wizard admin and
-- invites, team member lookup) while login lower-cased its input, so a user
-- created as "Alice@Example.com" could never sign in, and the same address
-- could exist twice with different case. The application now normalises
-- (trim + lower-case) on every write and lookup; this brings existing rows in
-- line.
--
-- A row is only rewritten when no other user already owns its normalised
-- form. Such collisions are reported with RAISE NOTICE and left untouched for
-- an administrator to merge: failing the migration would block every upgrade
-- on data the operator has to resolve by hand anyway.
DO $$
DECLARE
    r RECORD;
BEGIN
    FOR r IN
        SELECT id, email
          FROM users
         WHERE email <> lower(btrim(email))
         ORDER BY created_at, id
    LOOP
        IF EXISTS (
            SELECT 1 FROM users u
             WHERE u.id <> r.id
               AND lower(btrim(u.email)) = lower(btrim(r.email))
        ) THEN
            RAISE NOTICE 'users.email normalisation skipped for user %: "%" collides with another account', r.id, r.email;
        ELSE
            UPDATE users SET email = lower(btrim(email)) WHERE id = r.id;
        END IF;
    END LOOP;
END
$$;

-- Invites carry no uniqueness constraint on email.
UPDATE invites SET email = lower(btrim(email)) WHERE email <> lower(btrim(email));

-- Enforce case-insensitive uniqueness from now on, unless collisions remain
-- (reported above); the index can be created once they have been merged.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM users GROUP BY lower(email) HAVING count(*) > 1
    ) THEN
        RAISE NOTICE 'users_email_lower_key not created: users.email has case-insensitive duplicates; merge them and re-create the index';
    ELSE
        CREATE UNIQUE INDEX IF NOT EXISTS users_email_lower_key ON users (lower(email));
    END IF;
END
$$;
