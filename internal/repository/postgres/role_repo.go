package postgres

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// ErrUnknownPermission is returned by SetRolePermissions when a key does not
// exist, or is not grantable to a role of that scope (team roles may only hold
// team.* permissions; org roles may hold org.* and team.* permissions).
var ErrUnknownPermission = errors.New("unknown permission")

// ErrRoleInUse is returned by DeleteRole when members or invites still hold
// the role.
var ErrRoleInUse = errors.New("role is still assigned to members or invites")

type Role struct {
	ID          uuid.UUID `json:"id"`
	Scope       string    `json:"scope"`
	Value       string    `json:"value"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
	Rank        int       `json:"rank"`
	IsSystem    bool      `json:"is_system"`
	Permissions []string  `json:"permissions"`
}

type Permission struct {
	ID          uuid.UUID `json:"id"`
	Scope       string    `json:"scope"`
	Key         string    `json:"key"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
}

type RoleRepo struct {
	db database.DBTX
}

func NewRoleRepo(db database.DBTX) *RoleRepo {
	return &RoleRepo{db: db}
}

func (r *RoleRepo) WithTx(tx database.DBTX) *RoleRepo {
	return &RoleRepo{db: tx}
}

func (r *RoleRepo) ListRoles(ctx context.Context, scope string) ([]Role, error) {
	rows, err := r.db.Query(ctx,
		`SELECT id, scope, value, label, description, rank, is_system FROM roles WHERE scope = $1 ORDER BY rank DESC`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var roles []Role
	for rows.Next() {
		var role Role
		if err := rows.Scan(&role.ID, &role.Scope, &role.Value, &role.Label, &role.Description, &role.Rank, &role.IsSystem); err != nil {
			return nil, err
		}
		roles = append(roles, role)
	}
	// Load permissions for each role
	for i := range roles {
		perms, err := r.GetRolePermissions(ctx, roles[i].ID)
		if err != nil {
			return nil, err
		}
		roles[i].Permissions = perms
	}
	return roles, nil
}

func (r *RoleRepo) GetRolePermissions(ctx context.Context, roleID uuid.UUID) ([]string, error) {
	rows, err := r.db.Query(ctx,
		`SELECT p.key FROM role_permissions rp JOIN permissions p ON rp.permission_id = p.id WHERE rp.role_id = $1`, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var perms []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		perms = append(perms, key)
	}
	return perms, nil
}

func (r *RoleRepo) ListPermissions(ctx context.Context, scope string) ([]Permission, error) {
	rows, err := r.db.Query(ctx,
		`SELECT id, scope, key, label, description FROM permissions WHERE scope = $1 ORDER BY key`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var perms []Permission
	for rows.Next() {
		var p Permission
		if err := rows.Scan(&p.ID, &p.Scope, &p.Key, &p.Label, &p.Description); err != nil {
			return nil, err
		}
		perms = append(perms, p)
	}
	return perms, nil
}

func (r *RoleRepo) UpdateRole(ctx context.Context, id uuid.UUID, label, description string) error {
	_, err := r.db.Exec(ctx,
		`UPDATE roles SET label = $1, description = $2 WHERE id = $3`, label, description, id)
	return err
}

func (r *RoleRepo) GetRole(ctx context.Context, id uuid.UUID) (*Role, error) {
	var role Role
	err := r.db.QueryRow(ctx,
		`SELECT id, scope, value, label, description, rank, is_system FROM roles WHERE id = $1`, id).
		Scan(&role.ID, &role.Scope, &role.Value, &role.Label, &role.Description, &role.Rank, &role.IsSystem)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	perms, err := r.GetRolePermissions(ctx, role.ID)
	if err != nil {
		return nil, err
	}
	role.Permissions = perms
	return &role, nil
}

// SetRolePermissions replaces the role's permission set. Every key must exist
// and be grantable to the role's scope; otherwise nothing is changed and an
// error wrapping ErrUnknownPermission names the offending keys. Previously an
// unknown key was silently dropped. Callers should run this in the same
// transaction as any accompanying role write.
func (r *RoleRepo) SetRolePermissions(ctx context.Context, roleID uuid.UUID, permissionKeys []string) error {
	var scope string
	if err := r.db.QueryRow(ctx, `SELECT scope FROM roles WHERE id = $1`, roleID).Scan(&scope); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}

	keys := dedupeKeys(permissionKeys)
	if len(keys) > 0 {
		rows, err := r.db.Query(ctx,
			`SELECT key FROM permissions WHERE key = ANY($1) AND (scope = $2 OR ($2 = 'org' AND scope = 'team'))`,
			keys, scope)
		if err != nil {
			return err
		}
		found := make(map[string]bool, len(keys))
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return err
			}
			found[k] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var missing []string
		for _, k := range keys {
			if !found[k] {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("%w: %s", ErrUnknownPermission, strings.Join(missing, ", "))
		}
	}

	if _, err := r.db.Exec(ctx, `DELETE FROM role_permissions WHERE role_id = $1`, roleID); err != nil {
		return err
	}
	if len(keys) > 0 {
		if _, err := r.db.Exec(ctx,
			`INSERT INTO role_permissions (role_id, permission_id)
			 SELECT $1, id FROM permissions WHERE key = ANY($2)
			 ON CONFLICT DO NOTHING`, roleID, keys); err != nil {
			return err
		}
	}
	return nil
}

func dedupeKeys(keys []string) []string {
	seen := make(map[string]bool, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (r *RoleRepo) CreateRole(ctx context.Context, role *Role) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO roles (id, scope, value, label, description, rank, is_system) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		role.ID, role.Scope, role.Value, role.Label, role.Description, role.Rank, role.IsSystem)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return err
	}
	return nil
}

// DeleteRole deletes a non-system role. It returns ErrNotFound when no such
// custom role exists (system roles are never deleted) and ErrRoleInUse when a
// membership or invite still references it.
func (r *RoleRepo) DeleteRole(ctx context.Context, id uuid.UUID) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM roles WHERE id = $1 AND is_system = FALSE`, id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return ErrRoleInUse
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
