-- Indexes on the foreign keys that 000060 did not cover. Every foreign key
-- whose parent rows can be deleted was checked for an index leading with its
-- columns; these were the ones without:
--
--   * the role columns pointing at roles. Deleting a custom role makes
--     PostgreSQL check that no membership or invite still uses it (the keys
--     are NO ACTION), which without an index scans org_memberships,
--     team_memberships, invites (twice) and invite_team_assignments while
--     the role row is locked. The existing indexes lead with org_id,
--     team_id, user_id or invite_id, which these lookups cannot use.
--   * role_permissions.permission_id. Permissions are removed by migrations
--     (the down steps of 000037 and 000047); the primary key leads with
--     role_id.
--
-- setup_state.completed_by stays unindexed, as in 000060: the table holds a
-- single row.
--
-- invites.team_role is NULL for org-only invites, so its index is partial.
-- golang-migrate runs this file in a transaction, so the indexes are built
-- without CONCURRENTLY: each CREATE INDEX blocks writes to its table (reads
-- continue) while it is built. These tables are small, so the pause is brief.
CREATE INDEX IF NOT EXISTS idx_org_memberships_role ON org_memberships(role, role_scope);
CREATE INDEX IF NOT EXISTS idx_team_memberships_role ON team_memberships(role, role_scope);
CREATE INDEX IF NOT EXISTS idx_invites_org_role ON invites(org_role, org_role_scope);
CREATE INDEX IF NOT EXISTS idx_invites_team_role ON invites(team_role, team_role_scope) WHERE team_role IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_invite_team_assignments_role ON invite_team_assignments(team_role, team_role_scope);
CREATE INDEX IF NOT EXISTS idx_role_permissions_permission ON role_permissions(permission_id);
