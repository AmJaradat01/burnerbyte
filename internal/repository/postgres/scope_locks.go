package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// RowScope names a set of rows that one operation deletes, or updates in
// ways that conflict with account deletion: an organization and everything
// in it, teams, domains or domain assignments, together with the
// assignments and inboxes under them. An empty field selects nothing.
type RowScope struct {
	OrgID         uuid.UUID
	TeamIDs       []uuid.UUID
	DomainIDs     []uuid.UUID
	AssignmentIDs []uuid.UUID
}

func (s RowScope) args() []any {
	nz := func(ids []uuid.UUID) []uuid.UUID {
		if ids == nil {
			return []uuid.UUID{}
		}
		return ids
	}
	return []any{s.OrgID, nz(s.TeamIDs), nz(s.DomainIDs), nz(s.AssignmentIDs)}
}

// scopeCTE selects the scope's teams (t), domains (d), assignments (a) and
// inboxes (i). $1 org, $2 teams, $3 domains, $4 assignments.
const scopeCTE = `
	WITH t AS (SELECT id FROM teams WHERE org_id = $1 OR id = ANY($2::uuid[])),
	d AS (SELECT id FROM domains WHERE org_id = $1 OR id = ANY($3::uuid[])),
	a AS (SELECT id, assigned_by FROM domain_assignments
	       WHERE team_id IN (SELECT id FROM t) OR domain_id IN (SELECT id FROM d) OR id = ANY($4::uuid[])),
	i AS (SELECT id, created_by FROM inboxes
	       WHERE domain_assignment_id IN (SELECT id FROM a) OR domain_id IN (SELECT id FROM d))`

// ScopeUserIDs returns every user with a row in the scope that deleting it
// would remove, or that deleting the user would update or remove: org and
// team members, and whoever assigned one of its domains, created one of its
// inboxes, webhooks or API keys, revoked a key, sent an invite, acted in its
// audit log or has a notification about one of its inboxes. These are the
// users whose LockUserAccess the operation takes before its row locks.
func ScopeUserIDs(ctx context.Context, db database.DBTX, s RowScope) ([]uuid.UUID, error) {
	rows, err := db.Query(ctx, scopeCTE+`
		SELECT user_id FROM org_memberships WHERE org_id = $1
		UNION SELECT actor_id FROM audit_logs WHERE org_id = $1 AND actor_id IS NOT NULL
		UNION SELECT invited_by FROM invites
		       WHERE (org_id = $1 OR team_id IN (SELECT id FROM t)) AND invited_by IS NOT NULL
		UNION SELECT user_id FROM team_memberships WHERE team_id IN (SELECT id FROM t)
		UNION SELECT created_by FROM webhooks WHERE team_id IN (SELECT id FROM t) AND created_by IS NOT NULL
		UNION SELECT created_by FROM api_keys WHERE team_id IN (SELECT id FROM t) AND created_by IS NOT NULL
		UNION SELECT revoked_by FROM api_keys WHERE team_id IN (SELECT id FROM t) AND revoked_by IS NOT NULL
		UNION SELECT assigned_by FROM a WHERE assigned_by IS NOT NULL
		UNION SELECT created_by FROM i WHERE created_by IS NOT NULL
		UNION SELECT n.user_id FROM notifications n WHERE n.inbox_id IN (SELECT id FROM i)`, s.args()...)
	if err != nil {
		return nil, fmt.Errorf("list scope users: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// LockScopeRows locks the scope's rows FOR UPDATE, always in the order
// organization, teams, domains, assignments, inboxes (each by id), so two
// operations over overlapping scopes cannot deadlock on them. Once held,
// nothing can add a member, team, domain, assignment, inbox, webhook, key,
// invite, audit entry or inbox notification to the scope (each insert takes
// a key-share lock on one of these rows), so ScopeUserIDs is stable until
// the transaction ends. Returns ErrNotFound when the org or any of the named
// teams, domains or assignments does not exist.
func LockScopeRows(ctx context.Context, db database.DBTX, s RowScope) error {
	if s.OrgID != uuid.Nil {
		var id uuid.UUID
		err := db.QueryRow(ctx, `SELECT id FROM organizations WHERE id = $1 FOR UPDATE`, s.OrgID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock organization: %w", err)
		}
	}
	steps := []struct {
		name  string
		query string
		named []uuid.UUID
	}{
		{"teams", scopeCTE + `
			SELECT id FROM teams WHERE id IN (SELECT id FROM t) ORDER BY id FOR UPDATE`, s.TeamIDs},
		{"domains", scopeCTE + `
			SELECT id FROM domains WHERE id IN (SELECT id FROM d) ORDER BY id FOR UPDATE`, s.DomainIDs},
		{"assignments", scopeCTE + `
			SELECT id FROM domain_assignments WHERE id IN (SELECT id FROM a) ORDER BY id FOR UPDATE`, s.AssignmentIDs},
		{"inboxes", scopeCTE + `
			SELECT id FROM inboxes WHERE id IN (SELECT id FROM i) ORDER BY id FOR UPDATE`, nil},
	}
	for _, st := range steps {
		rows, err := db.Query(ctx, st.query, s.args()...)
		if err != nil {
			return fmt.Errorf("lock %s: %w", st.name, err)
		}
		locked, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("lock %s: %w", st.name, err)
		}
		if !containsAll(locked, st.named) {
			return ErrNotFound
		}
	}
	return nil
}

func containsAll(have, want []uuid.UUID) bool {
	set := make(map[uuid.UUID]struct{}, len(have))
	for _, id := range have {
		set[id] = struct{}{}
	}
	for _, id := range want {
		if _, ok := set[id]; !ok {
			return false
		}
	}
	return true
}
