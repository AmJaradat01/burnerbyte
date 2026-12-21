package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// apiKeyTeamFixture is an inbox owned by owner and created on a domain
// assignment of inboxTeam, behind a mocked database.
type apiKeyTeamFixture struct {
	owner, inboxTeam, inboxID, emailID, assignmentID uuid.UUID
	db                                               *mockDBTX
	listSQL                                          []string
}

func newAPIKeyTeamFixture() *apiKeyTeamFixture {
	f := &apiKeyTeamFixture{
		owner: uuid.New(), inboxTeam: uuid.New(), inboxID: uuid.New(),
		emailID: uuid.New(), assignmentID: uuid.New(),
	}
	now := time.Now()
	f.db = &mockDBTX{
		queryRowHandler: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "SELECT COUNT(*) FROM inboxes"):
				f.listSQL = append(f.listSQL, sql)
				return &mockRow{values: []any{0}}
			case strings.Contains(sql, "SELECT da.team_id FROM inboxes"):
				return &mockRow{values: []any{f.inboxTeam}}
			case strings.Contains(sql, "FROM emails WHERE id"):
				return &mockRow{values: []any{
					f.emailID, f.inboxID, nil, "from@a.com", "to@b.com", nil, nil, nil,
					false, any(nil), int64(10), float32(0), true, now, now,
				}}
			case strings.Contains(sql, "JOIN team_memberships tm ON tm.team_id = da.team_id"):
				// InboxRepo.GetAccessibleByID: only the owner, still a member
				// of the inbox's team, sees the row.
				if len(args) < 2 || args[1] != f.owner {
					return &mockRow{err: pgx.ErrNoRows}
				}
				return &mockRow{values: []any{
					f.inboxID, f.assignmentID, uuid.New(), f.owner, "addr", "addr@b.com",
					true, now.Add(time.Hour), now, (*string)(nil), "b.com", uuid.New(), f.inboxTeam,
				}}
			case strings.Contains(sql, "inboxes i JOIN domains"):
				return &mockRow{values: []any{
					f.inboxID, f.assignmentID, uuid.New(), f.owner, "addr", "addr@b.com",
					true, now.Add(time.Hour), now, (*string)(nil), "b.com", uuid.New(),
				}}
			case strings.Contains(sql, "FROM domain_assignments da JOIN domains d") && strings.Contains(sql, "da.id = $1"):
				return &mockRow{values: []any{
					f.assignmentID, f.inboxTeam, uuid.New(), "full", []byte(`{}`), (*uuid.UUID)(nil), now, now, "b.com",
				}}
			case strings.Contains(sql, "SELECT org_id FROM teams"):
				return &mockRow{values: []any{uuid.New()}}
			case strings.Contains(sql, "FROM team_memberships"):
				return &mockRow{values: []any{uuid.New(), f.owner, f.inboxTeam, "member", now}}
			}
			return &mockRow{err: pgx.ErrNoRows}
		},
		queryHandler: func(sql string, args ...any) (pgx.Rows, error) {
			if strings.Contains(sql, "SELECT DISTINCT da.team_id") {
				// InboxRepo.ListInboxTeamsForUser: the owner's one team.
				return &mockRows{rows: [][]any{{f.inboxTeam, uuid.New()}}}, nil
			}
			f.listSQL = append(f.listSQL, sql)
			return &mockRows{}, nil
		},
	}
	return f
}

func keyCtx(owner, team uuid.UUID) context.Context {
	return context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{
		UserID: owner, AuthMethod: auth.AuthMethodAPIKey, APIKeyTeamID: team,
		APIKeyScopes: []string{"team.inboxes.view", "team.inboxes.create", "team.inboxes.manage", "team.emails.view", "team.emails.manage"},
	})
}

func sessionCtx(owner uuid.UUID) context.Context {
	return context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{UserID: owner, AuthMethod: auth.AuthMethodJWT})
}

func TestAPIKeyTeamBinding_FlatInboxAndEmailRoutes(t *testing.T) {
	f := newAPIKeyTeamFixture()
	inboxSvc := NewInboxService(nil, postgres.NewInboxRepo(f.db), nil, postgres.NewDomainAssignmentRepo(f.db), nil, nil, postgres.NewTeamRepo(f.db), nil, nil)
	inboxSvc.SetTeamPermissionChecker(allowAllPerms())
	emailSvc := NewEmailService(postgres.NewEmailRepo(f.db), postgres.NewInboxRepo(f.db), nil, nil)
	emailSvc.SetTeamPermissionChecker(allowAllPerms())

	ownTeam := keyCtx(f.owner, f.inboxTeam)
	otherTeam := keyCtx(f.owner, uuid.New())

	if _, err := inboxSvc.GetInbox(ownTeam, f.inboxID, f.owner); err != nil {
		t.Fatalf("key on the inbox's team denied: %v", err)
	}
	if _, err := inboxSvc.GetInbox(sessionCtx(f.owner), f.inboxID, f.owner); err != nil {
		t.Fatalf("session access changed: %v", err)
	}

	checks := map[string]func(ctx context.Context) error{
		"GetInbox":    func(ctx context.Context) error { _, err := inboxSvc.GetInbox(ctx, f.inboxID, f.owner); return err },
		"DeleteInbox": func(ctx context.Context) error { _, err := inboxSvc.DeleteInbox(ctx, f.inboxID, f.owner); return err },
		"ExtendTTL": func(ctx context.Context) error {
			_, err := inboxSvc.ExtendTTL(ctx, f.inboxID, f.owner, "1h")
			return err
		},
		"GetEmail": func(ctx context.Context) error { _, err := emailSvc.GetEmail(ctx, f.emailID, f.owner); return err },
		"ListByInbox": func(ctx context.Context) error {
			_, _, err := emailSvc.ListByInbox(ctx, f.inboxID, f.owner, 1, 20)
			return err
		},
		"Search": func(ctx context.Context) error {
			_, _, err := emailSvc.Search(ctx, f.inboxID, f.owner, "x", 1, 20)
			return err
		},
		"MarkReadUnread": func(ctx context.Context) error { return emailSvc.MarkReadUnread(ctx, f.emailID, f.owner, true) },
		"MarkAllRead": func(ctx context.Context) error {
			_, _, err := emailSvc.MarkAllRead(ctx, f.inboxID, f.owner)
			return err
		},
		"DeleteEmail": func(ctx context.Context) error {
			_, _, err := emailSvc.DeleteEmail(ctx, f.emailID, f.owner)
			return err
		},
	}
	for name, call := range checks {
		err := call(otherTeam)
		// Inaccessible inboxes and emails are indistinguishable from missing
		// ones, so a key for another team gets "not found", never the data.
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Errorf("%s: key for another team must be refused as not found, got %v", name, err)
		}
	}
}

func TestAPIKeyTeamBinding_CreateAndList(t *testing.T) {
	f := newAPIKeyTeamFixture()
	inboxSvc := NewInboxService(nil, postgres.NewInboxRepo(f.db), nil, postgres.NewDomainAssignmentRepo(f.db), nil, nil, postgres.NewTeamRepo(f.db), nil, nil)
	inboxSvc.SetTeamPermissionChecker(allowAllPerms())

	// Creating an inbox on an assignment of a team other than the key's is
	// refused even though the creator is a member of that team.
	_, err := inboxSvc.CreateInboxByAssignment(keyCtx(f.owner, uuid.New()), f.assignmentID, f.owner, domain.CreateInboxInput{})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("cross-team inbox creation must be refused, got %v", err)
	}

	// Every listing is restricted to the teams the caller may view; a key
	// bound to another team may view none of the owner's teams.
	listTeams := func(ctx context.Context) []uuid.UUID {
		t.Helper()
		f.listSQL = nil
		var got []uuid.UUID
		f.db.queryHandler = func(sql string, args ...any) (pgx.Rows, error) {
			if strings.Contains(sql, "SELECT DISTINCT da.team_id") {
				return &mockRows{rows: [][]any{{f.inboxTeam, uuid.New()}}}, nil
			}
			if ids, ok := args[1].([]uuid.UUID); ok {
				got = ids
			}
			f.listSQL = append(f.listSQL, sql)
			return &mockRows{}, nil
		}
		if _, _, err := inboxSvc.ListByUserWithStatus(ctx, f.owner, "active", "", 1, 20); err != nil {
			t.Fatal(err)
		}
		for _, sql := range f.listSQL {
			if !strings.Contains(sql, "da.team_id = ANY(") {
				t.Fatalf("listing not team-restricted: %s", sql)
			}
		}
		return got
	}
	if got := listTeams(keyCtx(f.owner, uuid.New())); len(got) != 0 {
		t.Fatalf("key for another team must list no teams, got %v", got)
	}
	if got := listTeams(keyCtx(f.owner, f.inboxTeam)); len(got) != 1 || got[0] != f.inboxTeam {
		t.Fatalf("key for the inbox team must list it, got %v", got)
	}
	if got := listTeams(sessionCtx(f.owner)); len(got) != 1 || got[0] != f.inboxTeam {
		t.Fatalf("session must list its team, got %v", got)
	}
}

func TestAPIKeyTeamBinding_Attachments(t *testing.T) {
	owner := uuid.New()
	svc := newAttachmentSvcWithOwner(owner)
	// newAttachmentSvcWithOwner answers the inbox-team lookup with no rows, so
	// a key cannot prove the inbox is on its team: fail closed.
	err := svc.AuthorizeKeyAccess(keyCtx(owner, uuid.New()), "burnerbyte/attachments/x/y/file.pdf", owner)
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("attachment access through a key outside the inbox's team: %v", err)
	}
	if err := svc.AuthorizeKeyAccess(sessionCtx(owner), "burnerbyte/attachments/x/y/file.pdf", owner); err != nil {
		t.Fatalf("session access changed: %v", err)
	}
}
