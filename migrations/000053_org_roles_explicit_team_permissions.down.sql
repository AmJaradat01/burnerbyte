BEGIN;

DELETE FROM role_permissions rp
USING roles r, permissions p
WHERE rp.role_id = r.id AND rp.permission_id = p.id
  AND r.scope = 'org' AND r.value IN ('owner', 'admin') AND r.is_system = TRUE
  AND p.scope = 'team';

COMMIT;
