-- The org-level fallback in RBAC used to grant every team permission to any
-- org role with rank >= 2, and the permission cache was keyed by role value
-- alone, so the team "member" role's permissions overwrote the org "member"
-- role's and every org member could act in every team.
--
-- The cache is now keyed by scope, and the fallback only grants a team.* key
-- that the caller's ORG role explicitly holds. To keep the seeded behaviour
-- (org owners and admins manage every team in their org) those two roles are
-- granted every team-scoped permission here. Operators can now narrow that per
-- role from the admin roles page instead of it being hard-wired to a rank.
BEGIN;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
CROSS JOIN permissions p
WHERE r.scope = 'org' AND r.value IN ('owner', 'admin') AND r.is_system = TRUE
  AND p.scope = 'team'
ON CONFLICT DO NOTHING;

COMMIT;
