ALTER TABLE sessions
    DROP COLUMN IF EXISTS authenticated_at,
    DROP COLUMN IF EXISTS replaced_by,
    DROP COLUMN IF EXISTS rotated_at;
