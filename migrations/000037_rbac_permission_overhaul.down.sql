-- RBAC Permission Overhaul: rollback
-- Remove the permissions this migration added, their role_permission entries,
-- the grants it made of permissions that already existed (from 000024), and
-- the team viewer role, so roles and grants end up exactly as they were before.

BEGIN;

-- ============================================================
-- 1. Delete role_permissions for the newly added permissions
--    (this covers assignments to owner, admin, member, lead, member, viewer)
-- ============================================================
DELETE FROM role_permissions
WHERE permission_id IN (
    SELECT id FROM permissions WHERE key IN (
        'org.analytics.view',
        'org.settings.view',
        'org.members.view',
        'org.members.add',
        'org.teams.create',
        'org.teams.delete',
        'org.audit.export',
        'org.domains.view',
        'team.view',
        'team.members.view',
        'team.members.role',
        'team.domains.view',
        'team.webhooks.view',
        'team.apikeys.view',
        'team.inboxes.view',
        'team.inboxes.create',
        'team.analytics.view'
    )
);

-- ============================================================
-- 2. Revoke grants of pre-existing permissions made by the up migration.
--    Of the 000024 permissions, the up migration only widened the admin org
--    role: it granted every org permission except org.delete, which added
--    org.members.role (000024 gave admins everything else in that list).
--    org.teams.manage is also in the up migration's INSERT, but it already
--    existed from 000024 (ON CONFLICT DO NOTHING), so it is not deleted below.
-- ============================================================
DELETE FROM role_permissions rp
USING roles r, permissions p
WHERE rp.role_id = r.id AND rp.permission_id = p.id
  AND r.scope = 'org' AND r.value = 'admin'
  AND p.key = 'org.members.role';

-- ============================================================
-- 3. Remove the team viewer role. Rolling back 000038 re-creates it (an
--    earlier revision of this migration created it), but no role of that
--    name existed before this migration, so it goes with the rollback.
-- ============================================================
DELETE FROM role_permissions
WHERE role_id IN (SELECT id FROM roles WHERE scope = 'team' AND value = 'viewer');

DELETE FROM roles WHERE scope = 'team' AND value = 'viewer';

-- ============================================================
-- 4. Delete newly added permission keys
-- ============================================================
DELETE FROM permissions WHERE key IN (
    'org.analytics.view',
    'org.settings.view',
    'org.members.view',
    'org.members.add',
    'org.teams.create',
    'org.teams.delete',
    'org.audit.export',
    'org.domains.view',
    'team.view',
    'team.members.view',
    'team.members.role',
    'team.domains.view',
    'team.webhooks.view',
    'team.apikeys.view',
    'team.inboxes.view',
    'team.inboxes.create',
    'team.analytics.view'
);

COMMIT;
