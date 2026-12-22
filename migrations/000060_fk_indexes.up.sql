-- Indexes on foreign-key columns that reference users, teams, organizations
-- and domains and had none. Deleting a referenced row (an account, a team)
-- makes PostgreSQL find the referencing rows to clear or delete them; without
-- an index that is a scan of the whole referencing table, under the deleting
-- transaction's locks. The scope locks of account, team and org deletion
-- also look these columns up.
--
-- Columns that are mostly NULL get partial indexes. setup_state.completed_by
-- is left out: the table holds a single row.
--
-- golang-migrate runs this file in a transaction, so the indexes are built
-- without CONCURRENTLY: each CREATE INDEX blocks writes to its table (reads
-- continue) while it is built. The tables are small next to emails and
-- inboxes, so the lock is brief.
CREATE INDEX IF NOT EXISTS idx_domain_assignments_assigned_by ON domain_assignments(assigned_by) WHERE assigned_by IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_webhooks_created_by ON webhooks(created_by) WHERE created_by IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_api_keys_created_by ON api_keys(created_by) WHERE created_by IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_api_keys_revoked_by ON api_keys(revoked_by) WHERE revoked_by IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_invites_invited_by ON invites(invited_by) WHERE invited_by IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_invites_team ON invites(team_id) WHERE team_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_sso_providers_default_team ON sso_providers(default_team_id) WHERE default_team_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_sso_domain_mappings_team ON sso_domain_mappings(team_id);
