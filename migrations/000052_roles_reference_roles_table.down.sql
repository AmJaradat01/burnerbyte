-- Back to the fixed role sets. Rows holding a custom role cannot satisfy the
-- restored CHECK constraints, so they are downgraded to the base role of
-- their scope first.
ALTER TABLE invite_team_assignments DROP CONSTRAINT IF EXISTS invite_team_assignments_team_role_fkey;
ALTER TABLE invite_team_assignments DROP COLUMN IF EXISTS team_role_scope;

ALTER TABLE invites DROP CONSTRAINT IF EXISTS invites_team_role_fkey;
ALTER TABLE invites DROP CONSTRAINT IF EXISTS invites_org_role_fkey;
ALTER TABLE invites DROP COLUMN IF EXISTS team_role_scope;
ALTER TABLE invites DROP COLUMN IF EXISTS org_role_scope;

ALTER TABLE team_memberships DROP CONSTRAINT IF EXISTS team_memberships_role_fkey;
ALTER TABLE team_memberships DROP COLUMN IF EXISTS role_scope;

ALTER TABLE org_memberships DROP CONSTRAINT IF EXISTS org_memberships_role_fkey;
ALTER TABLE org_memberships DROP COLUMN IF EXISTS role_scope;

UPDATE org_memberships         SET role      = 'member' WHERE role      NOT IN ('owner', 'admin', 'member');
UPDATE invites                 SET org_role  = 'member' WHERE org_role  NOT IN ('owner', 'admin', 'member');
UPDATE team_memberships        SET role      = 'member' WHERE role      NOT IN ('lead', 'member');
UPDATE invites                 SET team_role = 'member' WHERE team_role NOT IN ('lead', 'member');
UPDATE invite_team_assignments SET team_role = 'member' WHERE team_role NOT IN ('lead', 'member');

ALTER TABLE org_memberships  ALTER COLUMN role      TYPE VARCHAR(20);
ALTER TABLE team_memberships ALTER COLUMN role      TYPE VARCHAR(20);
ALTER TABLE invites          ALTER COLUMN org_role  TYPE VARCHAR(20);
ALTER TABLE invites          ALTER COLUMN team_role TYPE VARCHAR(20);

ALTER TABLE org_memberships  ADD CONSTRAINT org_memberships_role_check  CHECK (role IN ('owner', 'admin', 'member'));
ALTER TABLE team_memberships ADD CONSTRAINT team_memberships_role_check CHECK (role IN ('lead', 'member'));
ALTER TABLE invites          ADD CONSTRAINT invites_org_role_check      CHECK (org_role IN ('owner', 'admin', 'member'));
ALTER TABLE invites          ADD CONSTRAINT invites_team_role_check     CHECK (team_role IN ('lead', 'member'));
