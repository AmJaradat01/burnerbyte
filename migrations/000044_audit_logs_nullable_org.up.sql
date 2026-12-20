-- Platform-level audit events (registration, login, password reset, account
-- deletion, session revocation) have no owning organization and were recorded
-- with org_id = uuid.Nil, which violated the NOT NULL + FK constraint and
-- caused those security-relevant events to silently fail to persist. Allow a
-- NULL org_id so org-less platform events are recorded. The FK already permits
-- NULL (NULL never violates a foreign key).
ALTER TABLE audit_logs ALTER COLUMN org_id DROP NOT NULL;

-- Bring back rows that a rollback of this migration moved aside (see the down
-- migration). The archive only exists after such a rollback. Columns are
-- matched by name, so a schema that changed in between still restores what it
-- can, and an actor deleted while the rows were archived is cleared, as the
-- ON DELETE SET NULL foreign key would have done.
DO $$
DECLARE
    cols text;
BEGIN
    IF to_regclass('audit_logs_platform_archive') IS NULL THEN
        RETURN;
    END IF;

    UPDATE audit_logs_platform_archive a
       SET actor_id = NULL
     WHERE actor_id IS NOT NULL
       AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id = a.actor_id);

    SELECT string_agg(quote_ident(c.column_name), ', ' ORDER BY c.ordinal_position)
      INTO cols
      FROM information_schema.columns c
     WHERE c.table_schema = current_schema()
       AND c.table_name = 'audit_logs_platform_archive'
       AND c.column_name IN (SELECT column_name FROM information_schema.columns
                              WHERE table_schema = current_schema()
                                AND table_name = 'audit_logs');

    EXECUTE format(
        'INSERT INTO audit_logs (%1$s) SELECT %1$s FROM audit_logs_platform_archive ON CONFLICT (id) DO NOTHING',
        cols);
    DROP TABLE audit_logs_platform_archive;
END
$$;
