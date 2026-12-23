package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// seedCustomTeamRole creates a team role holding exactly perms and removes it
// (with its memberships) when the test ends.
func seedCustomTeamRole(t *testing.T, pool *pgxpool.Pool, perms ...string) string {
	t.Helper()
	ctx := context.Background()
	value := "custom-" + uuid.New().String()[:8]
	var roleID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO roles (scope, value, label, rank) VALUES ('team', $1, 'Custom', 1) RETURNING id`, value).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM team_memberships WHERE role=$1`, value)
		_, _ = pool.Exec(context.Background(), `DELETE FROM roles WHERE scope='team' AND value=$1`, value)
	})
	for _, p := range perms {
		mustExec(t, pool, `INSERT INTO role_permissions (role_id, permission_id) SELECT $1, id FROM permissions WHERE key=$2`, roleID, p)
	}
	return value
}

type flatRouteFixture struct {
	inboxFixture
	inboxSvc *InboxService
	emailSvc *EmailService
	inboxID  uuid.UUID
	emailID  uuid.UUID
}

// newFlatRouteFixture seeds a member with the given team role, an inbox the
// member created and one email in it, and services wired to the production
// RBAC checker over the database.
func newFlatRouteFixture(t *testing.T, pool *pgxpool.Pool, teamRole string) *flatRouteFixture {
	t.Helper()
	f := &flatRouteFixture{inboxSvc: newInboxSvcDB(pool, newFakeRedisInbox(), testCfg())}
	f.org = seedOrg2(t, pool)
	f.team = seedTeam(t, pool, f.org, false)
	f.domainID, f.domainName = seedDomain(t, pool, f.org, true)
	f.assignment = seedAssignment(t, pool, f.team, f.domainID, "full")
	f.user = newUser(t, pool)
	seedOrgMember(t, pool, f.org, f.user, "member")
	seedTeamMember(t, pool, f.team, f.user, teamRole)

	checker, _ := dbChecker(pool)
	f.inboxSvc.SetTeamPermissionChecker(checker)
	f.emailSvc = NewEmailService(postgres.NewEmailRepo(pool), postgres.NewInboxRepo(pool), nil, nil)
	f.emailSvc.SetTeamPermissionChecker(checker)

	var addr string
	f.inboxID, addr = seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)
	f.emailID = uuid.New()
	mustExec(t, pool, `INSERT INTO emails (id, inbox_id, from_address, to_address, expires_at) VALUES ($1,$2,'a@b.c',$3,$4)`,
		f.emailID, f.inboxID, addr, time.Now().Add(time.Hour))
	return f
}

func isForbidden(err error) bool { return err != nil && strings.Contains(err.Error(), "forbidden") }

// A signed-in member whose custom team role holds none of the inbox and email
// permissions can reach none of the flat routes, although they created the
// inbox and are on its team. Before, only API keys were checked there.
func TestIntegration_FlatRoutes_CustomRoleWithoutPermissions(t *testing.T) {
	pool := svcTestPool(t)
	role := seedCustomTeamRole(t, pool, "team.domains.view")
	f := newFlatRouteFixture(t, pool, role)
	ctx := asUser(f.user)

	calls := map[string]func() error{
		"CreateInboxByAssignment": func() error {
			_, err := f.inboxSvc.CreateInboxByAssignment(ctx, f.assignment, f.user, domain.CreateInboxInput{})
			return err
		},
		"GetInbox":  func() error { _, err := f.inboxSvc.GetInbox(ctx, f.inboxID, f.user); return err },
		"ExtendTTL": func() error { _, err := f.inboxSvc.ExtendTTL(ctx, f.inboxID, f.user, "10m"); return err },
		"DeleteInbox": func() error {
			_, err := f.inboxSvc.DeleteInbox(ctx, f.inboxID, f.user)
			return err
		},
		"AuthorizeInboxStream": func() error { _, err := f.inboxSvc.AuthorizeInboxStream(ctx, f.inboxID, f.user); return err },
		"GetEmail":             func() error { _, err := f.emailSvc.GetEmail(ctx, f.emailID, f.user); return err },
		"ListByInbox":          func() error { _, _, err := f.emailSvc.ListByInbox(ctx, f.inboxID, f.user, 1, 20); return err },
		"Search":               func() error { _, _, err := f.emailSvc.Search(ctx, f.inboxID, f.user, "a", 1, 20); return err },
		"MarkReadUnread":       func() error { return f.emailSvc.MarkReadUnread(ctx, f.emailID, f.user, true) },
		"MarkAllRead":          func() error { _, _, err := f.emailSvc.MarkAllRead(ctx, f.inboxID, f.user); return err },
		"DeleteEmail":          func() error { _, _, err := f.emailSvc.DeleteEmail(ctx, f.emailID, f.user); return err },
	}
	for name, call := range calls {
		if err := call(); !isForbidden(err) {
			t.Errorf("%s: want forbidden, got %v", name, err)
		}
	}
	if !inboxActive(t, pool, f.inboxID) {
		t.Fatal("inbox changed despite the refusals")
	}

	// The listing hides inboxes of teams whose role withholds view.
	_, total, err := f.inboxSvc.ListByUserWithStatus(ctx, f.user, "active", "", 1, 20)
	if err != nil || total != 0 {
		t.Fatalf("listing: total=%d err=%v, want 0", total, err)
	}
}

// Permissions are checked individually: view without manage reads but cannot
// change anything.
func TestIntegration_FlatRoutes_ViewOnlyRole(t *testing.T) {
	pool := svcTestPool(t)
	role := seedCustomTeamRole(t, pool, "team.inboxes.view", "team.emails.view")
	f := newFlatRouteFixture(t, pool, role)
	ctx := asUser(f.user)

	if _, err := f.inboxSvc.GetInbox(ctx, f.inboxID, f.user); err != nil {
		t.Fatalf("GetInbox: %v", err)
	}
	if _, err := f.emailSvc.GetEmail(ctx, f.emailID, f.user); err != nil {
		t.Fatalf("GetEmail: %v", err)
	}
	if _, err := f.inboxSvc.AuthorizeInboxStream(ctx, f.inboxID, f.user); err != nil {
		t.Fatalf("stream: %v", err)
	}
	if _, total, err := f.inboxSvc.ListByUserWithStatus(ctx, f.user, "active", "", 1, 20); err != nil || total != 1 {
		t.Fatalf("listing: total=%d err=%v", total, err)
	}
	if _, err := f.inboxSvc.CreateInboxByAssignment(ctx, f.assignment, f.user, domain.CreateInboxInput{}); !isForbidden(err) {
		t.Fatalf("create without team.inboxes.create: %v", err)
	}
	if _, err := f.inboxSvc.DeleteInbox(ctx, f.inboxID, f.user); !isForbidden(err) {
		t.Fatalf("delete without team.inboxes.manage: %v", err)
	}
	if _, _, err := f.emailSvc.DeleteEmail(ctx, f.emailID, f.user); !isForbidden(err) {
		t.Fatalf("delete email without team.emails.manage: %v", err)
	}
}

// The seeded member and lead roles keep every flat-route capability.
func TestIntegration_FlatRoutes_SystemRolesUnchanged(t *testing.T) {
	pool := svcTestPool(t)
	for _, role := range []string{"member", "lead"} {
		f := newFlatRouteFixture(t, pool, role)
		ctx := asUser(f.user)
		if _, err := f.inboxSvc.CreateInboxByAssignment(ctx, f.assignment, f.user, domain.CreateInboxInput{}); err != nil {
			t.Fatalf("%s create: %v", role, err)
		}
		if _, err := f.inboxSvc.ExtendTTL(ctx, f.inboxID, f.user, "10m"); err != nil {
			t.Fatalf("%s extend: %v", role, err)
		}
		if _, _, err := f.emailSvc.MarkAllRead(ctx, f.inboxID, f.user); err != nil {
			t.Fatalf("%s mark all read: %v", role, err)
		}
		if _, _, err := f.emailSvc.DeleteEmail(ctx, f.emailID, f.user); err != nil {
			t.Fatalf("%s delete email: %v", role, err)
		}
		in, err := f.inboxSvc.DeleteInbox(ctx, f.inboxID, f.user)
		if err != nil || in.ID != f.inboxID {
			t.Fatalf("%s delete inbox: %v", role, err)
		}
	}
}

// A key's creator demoted to a role without the permission loses it through
// the key too, whatever scopes the key was minted with.
func TestIntegration_FlatRoutes_APIKeyRecheckedAgainstCreatorRole(t *testing.T) {
	pool := svcTestPool(t)
	f := newFlatRouteFixture(t, pool, "member")
	keyCtx := context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{
		UserID: f.user, AuthMethod: auth.AuthMethodAPIKey, APIKeyTeamID: f.team,
		APIKeyScopes: []string{"team.emails.view", "team.inboxes.view"},
	})
	if _, err := f.emailSvc.GetEmail(keyCtx, f.emailID, f.user); err != nil {
		t.Fatalf("key while creator holds the permission: %v", err)
	}
	role := seedCustomTeamRole(t, pool, "team.inboxes.view")
	mustExec(t, pool, `UPDATE team_memberships SET role=$1 WHERE team_id=$2 AND user_id=$3`, role, f.team, f.user)
	checker, _ := dbChecker(pool)
	f.emailSvc.SetTeamPermissionChecker(checker)
	if _, err := f.emailSvc.GetEmail(keyCtx, f.emailID, f.user); !isForbidden(err) {
		t.Fatalf("key after the creator lost team.emails.view: %v", err)
	}
	// And a key never exceeds its own scopes.
	if _, _, err := f.emailSvc.DeleteEmail(keyCtx, f.emailID, f.user); !isForbidden(err) {
		t.Fatalf("key without team.emails.manage deleted an email")
	}
}

// The listings filter teams by permission. A check that could not be
// completed fails the listing; it does not silently drop the team, which
// would return a valid-looking but wrong list.
func TestIntegration_ListingsFailOnCheckFailure(t *testing.T) {
	pool := svcTestPool(t)
	f := newFlatRouteFixture(t, pool, "member")
	ctx := asUser(f.user)

	f.inboxSvc.SetTeamPermissionChecker(&failingPerms{})
	if _, _, err := f.inboxSvc.ListByUserWithStatus(ctx, f.user, "active", "", 1, 20); !errors.Is(err, rbac.ErrCheckFailed) {
		t.Fatalf("inbox listing: err = %v, want ErrCheckFailed", err)
	}

	assignSvc := NewDomainAssignmentService(pool, postgres.NewDomainAssignmentRepo(pool), postgres.NewDomainRepo(pool),
		postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), postgres.NewInboxRepo(pool), newFakeRedisInbox(), testDefaults())
	assignSvc.SetTeamPermissionChecker(&failingPerms{})
	if _, err := assignSvc.ListByUser(ctx, f.user); !errors.Is(err, rbac.ErrCheckFailed) {
		t.Fatalf("domain listing: err = %v, want ErrCheckFailed", err)
	}

	// With a working checker both list the team.
	checker, _ := dbChecker(pool)
	assignSvc.SetTeamPermissionChecker(checker)
	if got, err := assignSvc.ListByUser(ctx, f.user); err != nil || len(got) != 1 {
		t.Fatalf("domain listing: %d rows, err %v; want 1", len(got), err)
	}
}

// Minting an API key checks each scope against the creator's role. A check
// that could not be completed is not "you do not hold this scope".
func TestAPIKeyScopesHeld_CheckFailureIsNotDenial(t *testing.T) {
	s := &APIKeyService{perms: &failingPerms{}}
	owner := uuid.New()
	err := s.requireScopesHeld(sessionCtx(owner), owner, uuid.New(), uuid.New(), []string{"team.emails.view"})
	if !errors.Is(err, rbac.ErrCheckFailed) || strings.HasPrefix(err.Error(), "forbidden") {
		t.Fatalf("err = %v, want the failed check, not forbidden", err)
	}
}
