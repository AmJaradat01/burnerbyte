package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// failingPerms is a permission checker whose lookups fail, as
// *rbac.Checker's do when the database times out.
type failingPerms struct{ calls atomic.Int32 }

func (f *failingPerms) RequireTeamPermissionCtx(context.Context, uuid.UUID, uuid.UUID, string) error {
	f.calls.Add(1)
	return fmt.Errorf("%w: %w", rbac.ErrCheckFailed, context.DeadlineExceeded)
}

// A permission check that could not be completed reaches the caller as it
// is, not as a denial: the HTTP layer then answers 500 rather than 403/404,
// and a live inbox stream retries instead of closing for good. Real
// denials are unchanged.
func TestCheckFailuresAreNotDenials(t *testing.T) {
	f := newAPIKeyTeamFixture()
	inboxSvc := NewInboxService(nil, postgres.NewInboxRepo(f.db), nil, postgres.NewDomainAssignmentRepo(f.db), nil, nil, postgres.NewTeamRepo(f.db), nil, nil)
	emailSvc := NewEmailService(postgres.NewEmailRepo(f.db), postgres.NewInboxRepo(f.db), nil, nil)

	isCheckFailure := func(t *testing.T, what string, err error) {
		t.Helper()
		if !errors.Is(err, rbac.ErrCheckFailed) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s: err = %v, want the failed check with its cause", what, err)
		}
		if errors.Is(err, ErrTeamPermission) || errors.Is(err, postgres.ErrNotFound) {
			t.Fatalf("%s: err = %v reads as a denial", what, err)
		}
	}

	perms := &failingPerms{}
	inboxSvc.SetTeamPermissionChecker(perms)
	emailSvc.SetTeamPermissionChecker(perms)
	_, err := inboxSvc.AuthorizeInboxStream(sessionCtx(f.owner), f.inboxID, f.owner)
	isCheckFailure(t, "AuthorizeInboxStream", err)
	_, err = inboxSvc.GetInbox(sessionCtx(f.owner), f.inboxID, f.owner)
	isCheckFailure(t, "GetInbox", err)
	_, err = emailSvc.GetEmail(sessionCtx(f.owner), f.emailID, f.owner)
	isCheckFailure(t, "GetEmail", err)
	if perms.calls.Load() == 0 {
		t.Fatal("the checker was never consulted")
	}

	// A real denial is still ErrTeamPermission, and still says forbidden.
	inboxSvc.SetTeamPermissionChecker(denyPerms(PermEmailsView))
	_, err = inboxSvc.AuthorizeInboxStream(sessionCtx(f.owner), f.inboxID, f.owner)
	if !errors.Is(err, ErrTeamPermission) || !strings.HasPrefix(err.Error(), "forbidden") {
		t.Fatalf("role without emails.view: err = %v, want ErrTeamPermission", err)
	}
}

// For an API key, the inbox's team is looked up; a failed lookup is not
// "outside the key's team" (which callers report as not found).
func TestAPIKeyInboxTeamLookupFailure(t *testing.T) {
	f := newAPIKeyTeamFixture()
	inner := f.db.queryRowHandler
	var fail atomic.Bool
	f.db.queryRowHandler = func(sql string, args ...any) pgx.Row {
		if fail.Load() && strings.Contains(sql, "SELECT da.team_id FROM inboxes") {
			return &mockRow{err: context.DeadlineExceeded}
		}
		return inner(sql, args...)
	}
	inboxSvc := NewInboxService(nil, postgres.NewInboxRepo(f.db), nil, postgres.NewDomainAssignmentRepo(f.db), nil, nil, postgres.NewTeamRepo(f.db), nil, nil)
	inboxSvc.SetTeamPermissionChecker(allowAllPerms())
	ctx := keyCtx(f.owner, f.inboxTeam)

	if _, err := inboxSvc.AuthorizeInboxStream(ctx, f.inboxID, f.owner); err != nil {
		t.Fatalf("healthy: %v", err)
	}
	fail.Store(true)
	_, err := inboxSvc.AuthorizeInboxStream(ctx, f.inboxID, f.owner)
	if !errors.Is(err, rbac.ErrCheckFailed) || !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("lookup failed: err = %v, want a failed check, not \"not found\"", err)
	}
	fail.Store(false)

	// Unknown inbox team and another team's key are still denials.
	if err := enforceAPIKeyInboxTeam(ctx, teamLookup{err: postgres.ErrNotFound}, f.inboxID); !errors.Is(err, errInboxOutsideKeyTeam) {
		t.Fatalf("no team: %v", err)
	}
	if err := enforceAPIKeyInboxTeam(ctx, teamLookup{team: uuid.New()}, f.inboxID); !errors.Is(err, errInboxOutsideKeyTeam) {
		t.Fatalf("other team: %v", err)
	}
	if _, err := inboxSvc.AuthorizeInboxStream(keyCtx(f.owner, uuid.New()), f.inboxID, f.owner); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("key for another team: err = %v, want not found", err)
	}
}

type teamLookup struct {
	team uuid.UUID
	err  error
}

func (l teamLookup) TeamIDOf(context.Context, uuid.UUID) (uuid.UUID, error) { return l.team, l.err }
