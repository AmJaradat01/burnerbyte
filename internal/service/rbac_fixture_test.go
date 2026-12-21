package service

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// dbRoleSource adapts postgres.RoleRepo to rbac.RolePermissionRepo, as
// cmd/api does, so integration tests authorize against the seeded roles.
type dbRoleSource struct{ repo *postgres.RoleRepo }

func (a dbRoleSource) ListRoles(ctx context.Context, scope string) ([]rbac.Role, error) {
	pgRoles, err := a.repo.ListRoles(ctx, scope)
	if err != nil {
		return nil, err
	}
	roles := make([]rbac.Role, len(pgRoles))
	for i, r := range pgRoles {
		roles[i] = rbac.Role{Value: r.Value, Rank: r.Rank, Permissions: r.Permissions}
	}
	return roles, nil
}

// dbChecker builds the production RBAC checker over the test database. The
// permission cache is loaded now; call Refresh on it after changing roles.
func dbChecker(pool *pgxpool.Pool) (*rbac.Checker, *rbac.PermissionCache) {
	cache, err := rbac.NewPermissionCache(context.Background(), dbRoleSource{postgres.NewRoleRepo(pool)})
	if err != nil {
		panic(err)
	}
	return rbac.NewChecker(postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), cache), cache
}

// asUser is a context carrying an interactive session for userID.
func asUser(userID uuid.UUID) context.Context {
	return context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{UserID: userID, AuthMethod: auth.AuthMethodJWT})
}
