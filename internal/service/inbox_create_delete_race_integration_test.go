package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/smtp"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
)

// DB + real-Redis tests (TEST_DATABASE_URL, TEST_REDIS_URL) for inbox
// creation racing the paths that remove inboxes and drop their SMTP routing
// keys. Each test interleaves the two deterministically: the create is held
// just before its commit, with its row and routing key written, the deletion
// is started and observed waiting on the create's lock in pg_stat_activity,
// and only then is the create released. Before the fix the create wrote its
// key after committing, so a deletion that ran in between left a key behind
// for an inbox that no longer existed and smtpd accepted mail for it.

type raceFixture struct {
	inboxFixture
	pool   *pgxpool.Pool
	keys   *redisrepo.InboxRepo
	inbox  *InboxService
	router *smtp.Router
}

func newRaceFixture(t *testing.T) *raceFixture {
	t.Helper()
	pool := svcTestPool(t)
	keys := redisrepo.NewInboxRepo(redistest.Client(t))
	f := &raceFixture{
		inboxFixture: seedInboxFixture(t, pool),
		pool:         pool,
		keys:         keys,
		inbox:        newInboxSvcDB(pool, keys, testCfg()),
		router:       smtp.NewRouter(postgres.NewDomainRepo(pool), keys, postgres.NewInboxRepo(pool)),
	}
	return f
}

// holdCreateBeforeCommit installs the pre-commit hook. reached receives the
// inbox once a create is inside it; the create stays there until release is
// closed.
func holdCreateBeforeCommit(t *testing.T) (reached chan *domain.Inbox, release chan struct{}) {
	t.Helper()
	reached = make(chan *domain.Inbox, 1)
	release = make(chan struct{})
	// A failing test must not leave the create parked in the hook, holding a
	// pool connection the cleanup's pool.Close would wait for.
	failed := make(chan struct{})
	prev := inboxCreateBeforeCommit
	inboxCreateBeforeCommit = func(_ context.Context, in *domain.Inbox) {
		reached <- in
		select {
		case <-release:
		case <-failed:
		}
	}
	t.Cleanup(func() {
		close(failed)
		inboxCreateBeforeCommit = prev
	})
	return reached, release
}

// waitForLockWaiter waits until another of this test's backends (one of
// pool's connections) is blocked on a lock, i.e. the operation started in
// another goroutine has reached the lock the test holds. It also returns
// once finished has a value: an operation that did not wait at all.
//
// Only pool's own backends count: other packages' tests run at the same time
// on the shared database, and one of them waiting on any lock (a sweeplock,
// a row) does not mean the operation here has reached its lock.
func waitForLockWaiter[T any](t *testing.T, pool *pgxpool.Pool, finished chan T) {
	t.Helper()
	app := pool.Config().ConnConfig.RuntimeParams["application_name"]
	if app == "" {
		t.Fatal("waitForLockWaiter needs a pool from svcTestPool, whose connections are named")
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if len(finished) > 0 {
			return
		}
		var n int
		err := pool.QueryRow(context.Background(),
			`SELECT COUNT(*) FROM pg_stat_activity
			  WHERE datname = current_database() AND pid <> pg_backend_pid() AND application_name = $1
			    AND wait_event_type = 'Lock'`, app).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the concurrent operation never waited on the create's lock")
}

type createResult struct {
	inbox *domain.Inbox
	err   error
}

// raceCreateFirst runs a create, holds it before commit, starts remove,
// waits for remove to block on the create's lock, then lets both finish.
// It returns the created inbox.
func raceCreateFirst(t *testing.T, f *raceFixture, remove func(ctx context.Context) error) *domain.Inbox {
	t.Helper()
	ctx := context.Background()
	reached, release := holdCreateBeforeCommit(t)

	created := make(chan createResult, 1)
	go func() {
		in, err := f.inbox.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{})
		created <- createResult{in, err}
	}()
	var pending *domain.Inbox
	select {
	case pending = <-reached:
	case r := <-created:
		t.Fatalf("create finished without reaching the hook: %v", r.err)
	case <-time.After(15 * time.Second):
		t.Fatal("create never reached the pre-commit hook")
	}
	// The key is already written while the create is uncommitted.
	if v, _ := f.keys.Get(ctx, pending.FullAddress); v != pending.ID.String() {
		t.Fatalf("routing key before commit = %q", v)
	}

	removed := make(chan error, 1)
	go func() { removed <- remove(ctx) }()
	waitForLockWaiter(t, f.pool, removed)
	close(release)

	r := <-created
	if r.err != nil {
		t.Fatalf("create: %v", r.err)
	}
	if err := <-removed; err != nil {
		t.Fatalf("remove: %v", err)
	}
	return r.inbox
}

// assertNoRoute checks the inbox's routing key is gone and smtpd refuses mail
// for its address.
func assertNoRoute(t *testing.T, f *raceFixture, in *domain.Inbox) {
	t.Helper()
	ctx := context.Background()
	if v, _ := f.keys.Get(ctx, in.FullAddress); v != "" {
		t.Fatalf("stale routing key left for %s -> %s", in.FullAddress, v)
	}
	if _, err := f.router.CanAccept(ctx, in.FullAddress); err == nil {
		t.Fatalf("smtpd still accepts mail for %s", in.FullAddress)
	}
}

func assertInboxGoneOrInactive(t *testing.T, f *raceFixture, id uuid.UUID) {
	t.Helper()
	if n := count(t, f.pool, `SELECT COUNT(*) FROM inboxes WHERE id = $1 AND is_active AND expires_at > NOW()`, id); n != 0 {
		t.Fatal("the inbox created during the removal is still active")
	}
}

func TestIntegration_InboxCreateRace_DeleteTeam(t *testing.T) {
	f := newRaceFixture(t)
	svc := NewTeamService(f.pool, postgres.NewTeamRepo(f.pool), postgres.NewOrgRepo(f.pool), postgres.NewUserRepo(f.pool), nil, testCfg())
	svc.SetInboxDeps(postgres.NewInboxRepo(f.pool), f.keys)
	in := raceCreateFirst(t, f, func(ctx context.Context) error { return svc.DeleteTeam(ctx, f.org, f.team) })
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

func TestIntegration_InboxCreateRace_DeleteOrg(t *testing.T) {
	f := newRaceFixture(t)
	svc := newOrgSvcDB(f.pool)
	svc.SetMemberAccessDeps(postgres.NewInboxRepo(f.pool), f.keys, nil, nil)
	in := raceCreateFirst(t, f, func(ctx context.Context) error { return svc.DeleteOrg(ctx, f.org) })
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

func newDomainSvcRace(f *raceFixture) *DomainService {
	return NewDomainService(f.pool, postgres.NewDomainRepo(f.pool), postgres.NewOrgRepo(f.pool),
		postgres.NewInboxRepo(f.pool), f.keys, nil, testCfg())
}

func TestIntegration_InboxCreateRace_DeleteDomain(t *testing.T) {
	f := newRaceFixture(t)
	svc := newDomainSvcRace(f)
	in := raceCreateFirst(t, f, func(ctx context.Context) error { return svc.DeleteDomain(ctx, f.org, f.domainID) })
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

func TestIntegration_InboxCreateRace_BulkDeleteDomains(t *testing.T) {
	f := newRaceFixture(t)
	svc := newDomainSvcRace(f)
	in := raceCreateFirst(t, f, func(ctx context.Context) error {
		res, err := svc.BulkDelete(ctx, f.org, []uuid.UUID{f.domainID}, true)
		if err == nil && res.DeletedCount != 1 {
			return errors.New("domain not deleted")
		}
		return err
	})
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

func TestIntegration_InboxCreateRace_RemoveMember(t *testing.T) {
	f := newRaceFixture(t)
	svc := NewTeamService(f.pool, postgres.NewTeamRepo(f.pool), postgres.NewOrgRepo(f.pool), postgres.NewUserRepo(f.pool), nil, testCfg())
	svc.SetInboxDeps(postgres.NewInboxRepo(f.pool), f.keys)
	in := raceCreateFirst(t, f, func(ctx context.Context) error { return svc.RemoveMember(ctx, f.team, f.user) })
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

func TestIntegration_InboxCreateRace_DeactivateOrgMember(t *testing.T) {
	f := newRaceFixture(t)
	svc := newOrgSvcDB(f.pool)
	svc.SetMemberAccessDeps(postgres.NewInboxRepo(f.pool), f.keys, nil, nil)
	in := raceCreateFirst(t, f, func(ctx context.Context) error {
		_, err := svc.DeactivateUser(ctx, f.org, f.user)
		return err
	})
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

func TestIntegration_InboxCreateRace_TransferTeam(t *testing.T) {
	f := newRaceFixture(t)
	target := seedOrg2(t, f.pool)
	svc := NewTeamService(f.pool, postgres.NewTeamRepo(f.pool), postgres.NewOrgRepo(f.pool), postgres.NewUserRepo(f.pool), nil, testCfg())
	svc.SetInboxDeps(postgres.NewInboxRepo(f.pool), f.keys)
	in := raceCreateFirst(t, f, func(ctx context.Context) error {
		_, err := svc.TransferTeam(ctx, f.org, f.team, target)
		return err
	})
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

func TestIntegration_InboxCreateRace_UnassignDomain(t *testing.T) {
	f := newRaceFixture(t)
	svc := NewDomainAssignmentService(f.pool, postgres.NewDomainAssignmentRepo(f.pool), postgres.NewDomainRepo(f.pool),
		postgres.NewOrgRepo(f.pool), postgres.NewTeamRepo(f.pool), postgres.NewInboxRepo(f.pool), f.keys, testDefaults())
	in := raceCreateFirst(t, f, func(ctx context.Context) error {
		_, err := svc.Unassign(ctx, f.org, f.team, f.domainID, true)
		return err
	})
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

func TestIntegration_InboxCreateRace_DeleteAccount(t *testing.T) {
	f := newRaceFixture(t)
	cfg := testJWTConfig()
	cfg.Password.BcryptCost = 4
	svc := NewAuthService(f.pool, postgres.NewUserRepo(f.pool), postgres.NewSessionRepo(f.pool),
		nil, postgres.NewEmailVerificationRepo(f.pool), nil, nil, nil, nil, nil,
		auth.NewTokenManager(cfg.JWT), nil, nil, cfg, nil, nil, nil)
	svc.revocationCache = &fakeRevocations{}
	svc.SetInboxKeyDeleter(f.keys)
	in := raceCreateFirst(t, f, func(ctx context.Context) error { return svc.DeleteUser(ctx, f.user) })
	assertInboxGoneOrInactive(t, f, in.ID)
	assertNoRoute(t, f, in)
}

// The other order: the removal holds its lock first. The create waits for
// it and then fails, without leaving a routing key behind.

// raceRemoveFirst runs statements in a transaction, starts a create while it
// is uncommitted, waits for the create to block on it, commits, and returns
// the create's error.
func raceRemoveFirst(t *testing.T, f *raceFixture, statements ...string) error {
	t.Helper()
	ctx := context.Background()
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, s := range statements {
		if _, err := tx.Exec(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	created := make(chan createResult, 1)
	go func() {
		in, err := f.inbox.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{})
		created <- createResult{in, err}
	}()
	waitForLockWaiter(t, f.pool, created)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	r := <-created
	if r.err == nil {
		t.Fatalf("create succeeded after the removal committed: %+v", r.inbox)
	}
	return r.err
}

func assertNoInboxKeysOnDomain(t *testing.T, f *raceFixture) {
	t.Helper()
	n := count(t, f.pool, `SELECT COUNT(*) FROM inboxes WHERE domain_id = $1`, f.domainID)
	if n != 0 {
		t.Fatalf("%d inboxes created on the removed domain/assignment", n)
	}
	// The create's key, if it had written one, would carry a random local
	// part; none may exist for the domain.
	keys, err := redistest.Client(t).Keys(context.Background(), "inbox:*@"+f.domainName).Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Fatalf("routing keys left for the removed domain: %v", keys)
	}
}

func TestIntegration_InboxCreateRace_DomainDeletedFirst(t *testing.T) {
	f := newRaceFixture(t)
	err := raceRemoveFirst(t, f,
		`SELECT id FROM domains WHERE id = '`+f.domainID.String()+`' FOR UPDATE`,
		`DELETE FROM domains WHERE id = '`+f.domainID.String()+`'`)
	if !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("create after the domain went: %v, want not found", err)
	}
	assertNoInboxKeysOnDomain(t, f)
}

func TestIntegration_InboxCreateRace_TeamDeletedFirst(t *testing.T) {
	f := newRaceFixture(t)
	err := raceRemoveFirst(t, f,
		`SELECT id FROM domain_assignments WHERE team_id = '`+f.team.String()+`' FOR UPDATE`,
		`DELETE FROM teams WHERE id = '`+f.team.String()+`'`)
	if !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("create after the team went: %v, want not found", err)
	}
	assertNoInboxKeysOnDomain(t, f)
}

func TestIntegration_InboxCreateRace_MemberRemovedFirst(t *testing.T) {
	f := newRaceFixture(t)
	err := raceRemoveFirst(t, f,
		`DELETE FROM team_memberships WHERE team_id = '`+f.team.String()+`' AND user_id = '`+f.user.String()+`'`)
	if !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("create after the member was removed: %v, want not found", err)
	}
	assertNoInboxKeysOnDomain(t, f)
}
