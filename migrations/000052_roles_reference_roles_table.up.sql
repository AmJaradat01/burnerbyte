-- Membership and invite roles were validated by hard-coded CHECK constraints
-- (owner/admin/member, lead/member), so a custom role created through the
-- roles API could be granted in the application but every insert of it failed
-- in the database. Validate against the roles table instead, scope-aware: each
-- table gets a constant scope column (org or team) and a composite foreign key
-- (scope, role) -> roles(scope, value). ON UPDATE CASCADE follows a role
-- rename; deleting a role that is still assigned is refused (the roles API
-- reports it as "role in use").

-- Role names may be up to 50 characters (roles.value).
ALTER TABLE org_memberships  ALTER COLUMN role      TYPE VARCHAR(50);
ALTER TABLE team_memberships ALTER COLUMN role      TYPE VARCHAR(50);
ALTER TABLE invites          ALTER COLUMN org_role  TYPE VARCHAR(50);
ALTER TABLE invites          ALTER COLUMN team_role TYPE VARCHAR(50);

ALTER TABLE org_memberships  DROP CONSTRAINT IF EXISTS org_memberships_role_check;
ALTER TABLE team_memberships DROP CONSTRAINT IF EXISTS team_memberships_role_check;
ALTER TABLE invites          DROP CONSTRAINT IF EXISTS invites_org_role_check;
ALTER TABLE invites          DROP CONSTRAINT IF EXISTS invites_team_role_check;

-- Safety net for existing data: every role value in use must exist in roles
-- before the foreign keys are added. On a healthy database these inserts are
-- no-ops (the system roles are seeded); anything else is registered as a
-- lowest-rank custom role rather than failing the migration.
INSERT INTO roles (scope, value, label, rank)
SELECT DISTINCT 'org', v, initcap(v), 0 FROM (
    SELECT role AS v FROM org_memberships
    UNION SELECT org_role FROM invites
) s
ON CONFLICT (scope, value) DO NOTHING;

INSERT INTO roles (scope, value, label, rank)
SELECT DISTINCT 'team', v, initcap(v), 0 FROM (
    SELECT role AS v FROM team_memberships
    UNION SELECT team_role FROM invites WHERE team_role IS NOT NULL
    UNION SELECT team_role FROM invite_team_assignments
) s
ON CONFLICT (scope, value) DO NOTHING;

ALTER TABLE org_memberships
    ADD COLUMN role_scope VARCHAR(10) NOT NULL DEFAULT 'org' CHECK (role_scope = 'org'),
    ADD CONSTRAINT org_memberships_role_fkey FOREIGN KEY (role_scope, role)
        REFERENCES roles (scope, value) ON UPDATE CASCADE;

ALTER TABLE team_memberships
    ADD COLUMN role_scope VARCHAR(10) NOT NULL DEFAULT 'team' CHECK (role_scope = 'team'),
    ADD CONSTRAINT team_memberships_role_fkey FOREIGN KEY (role_scope, role)
        REFERENCES roles (scope, value) ON UPDATE CASCADE;

ALTER TABLE invites
    ADD COLUMN org_role_scope  VARCHAR(10) NOT NULL DEFAULT 'org'  CHECK (org_role_scope = 'org'),
    ADD COLUMN team_role_scope VARCHAR(10) NOT NULL DEFAULT 'team' CHECK (team_role_scope = 'team'),
    ADD CONSTRAINT invites_org_role_fkey FOREIGN KEY (org_role_scope, org_role)
        REFERENCES roles (scope, value) ON UPDATE CASCADE,
    -- team_role is nullable; MATCH SIMPLE skips the check when it is NULL.
    ADD CONSTRAINT invites_team_role_fkey FOREIGN KEY (team_role_scope, team_role)
        REFERENCES roles (scope, value) ON UPDATE CASCADE;

ALTER TABLE invite_team_assignments
    ADD COLUMN team_role_scope VARCHAR(10) NOT NULL DEFAULT 'team' CHECK (team_role_scope = 'team'),
    ADD CONSTRAINT invite_team_assignments_team_role_fkey FOREIGN KEY (team_role_scope, team_role)
        REFERENCES roles (scope, value) ON UPDATE CASCADE;
