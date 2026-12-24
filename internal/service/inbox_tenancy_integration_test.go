package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

func newInboxSvcDB(pool *pgxpool.Pool, redis RedisInboxStore, cfg *config.Config) *InboxService {
	svc := NewInboxService(pool, postgres.NewInboxRepo(pool), redis,
		postgres.NewDomainAssignmentRepo(pool), postgres.NewDomainRepo(pool), postgres.NewOrgRepo(pool),
		postgres.NewTeamRepo(pool), nil, cfg)
	checker, _ := dbChecker(pool)
	svc.SetTeamPermissionChecker(checker)
	return svc
}

type inboxFixture struct {
	org, team, domainID, assignment, user uuid.UUID
	domainName                            string
}

func seedInboxFixture(t *testing.T, pool *pgxpool.Pool) inboxFixture {
	t.Helper()
	f := inboxFixture{org: seedOrg2(t, pool)}
	f.team = seedTeam(t, pool, f.org, false)
	f.domainID, f.domainName = seedDomain(t, pool, f.org, true)
	f.assignment = seedAssignment(t, pool, f.team, f.domainID, "full")
	f.user = newUser(t, pool)
	seedOrgMember(t, pool, f.org, f.user, "member")
	seedTeamMember(t, pool, f.team, f.user, "member")
	return f
}

// Concurrent creates can't overshoot the domain limit, and a domain-level
// max_inboxes_per_domain is enforced.
func TestIntegration_CreateInbox_DomainLimitIsAtomic(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newInboxSvcDB(pool, newFakeRedisInbox(), testCfg())
	f := seedInboxFixture(t, pool)
	mustExec(t, pool, `UPDATE domains SET settings='{"max_inboxes_per_domain":3}'::jsonb WHERE id=$1`, f.domainID)

	users := make([]uuid.UUID, 10)
	for i := range users {
		users[i] = newUser(t, pool)
		seedTeamMember(t, pool, f.team, users[i], "member")
	}
	var wg sync.WaitGroup
	for _, u := range users {
		wg.Add(1)
		go func(u uuid.UUID) {
			defer wg.Done()
			_, _ = svc.CreateInbox(ctx, f.team, f.domainID, u, domain.CreateInboxInput{})
		}(u)
	}
	wg.Wait()
	if n := count(t, pool, `SELECT COUNT(*) FROM inboxes WHERE domain_id=$1 AND is_active`, f.domainID); n != 3 {
		t.Fatalf("domain has %d active inboxes, limit is 3", n)
	}
	if _, err := svc.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{}); err == nil ||
		!strings.Contains(err.Error(), "limit reached") {
		t.Fatalf("create past limit: %v", err)
	}
}

// A team's max_inboxes_per_domain counts only that team's inboxes on the
// domain, not other teams'.
func TestIntegration_CreateInbox_TeamLimitCountsOwnInboxes(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newInboxSvcDB(pool, newFakeRedisInbox(), testCfg())
	f := seedInboxFixture(t, pool)
	mustExec(t, pool, `UPDATE teams SET settings='{"max_inboxes_per_domain":1}'::jsonb WHERE id=$1`, f.team)

	other := seedTeam(t, pool, f.org, false)
	otherAsg := seedAssignment(t, pool, other, f.domainID, "full")
	for i := 0; i < 3; i++ {
		seedInbox(t, pool, otherAsg, f.domainID, newUser(t, pool), f.domainName)
	}
	if _, err := svc.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{}); err != nil {
		t.Fatalf("first inbox blocked by other team's inboxes: %v", err)
	}
	if _, err := svc.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{}); err == nil ||
		!strings.Contains(err.Error(), "team inbox limit") {
		t.Fatalf("second inbox: %v", err)
	}
}

// The default TTL never exceeds the effective max.
func TestIntegration_CreateInbox_DefaultTTLCappedByMax(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newInboxSvcDB(pool, newFakeRedisInbox(), testCfg())
	f := seedInboxFixture(t, pool)
	mustExec(t, pool, `UPDATE organizations SET settings='{"default_inbox_ttl":"48h","max_inbox_ttl":"1h"}'::jsonb WHERE id=$1`, f.org)

	inbox, err := svc.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{})
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(inbox.ExpiresAt) > time.Hour+time.Minute {
		t.Fatalf("expires in %s, max is 1h", time.Until(inbox.ExpiresAt))
	}
}

// The shared demo user is exempt from the 50/user cap; instead its oldest
// inboxes are expired to stay within demo.max_inboxes.
func TestIntegration_CreateInbox_DemoCapEvictsOldest(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	redis := newFakeRedisInbox()
	f := seedInboxFixture(t, pool)
	cfg := testCfg()
	cfg.Demo = config.DemoConfig{UserID: f.user.String(), MaxInboxes: 2}
	svc := newInboxSvcDB(pool, redis, cfg)

	var created []*domain.Inbox
	for i := 0; i < 4; i++ {
		in, err := svc.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{})
		if err != nil {
			t.Fatalf("demo create %d: %v", i, err)
		}
		created = append(created, in)
		time.Sleep(5 * time.Millisecond) // distinct created_at ordering
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM inboxes WHERE created_by=$1 AND is_active AND expires_at > NOW()`, f.user); n != 2 {
		t.Fatalf("demo user has %d active inboxes, cap is 2", n)
	}
	if inboxActive(t, pool, created[0].ID) || !redis.wasDeleted(created[0].FullAddress) {
		t.Fatal("oldest demo inbox not evicted")
	}
	if !inboxActive(t, pool, created[3].ID) {
		t.Fatal("newest demo inbox evicted")
	}

	// An ordinary user is still capped.
	normal := newUser(t, pool)
	seedTeamMember(t, pool, f.team, normal, "member")
	for i := 0; i < maxActiveInboxesPerUser; i++ {
		seedInbox(t, pool, f.assignment, f.domainID, normal, f.domainName)
	}
	if _, err := svc.CreateInbox(ctx, f.team, f.domainID, normal, domain.CreateInboxInput{}); err == nil ||
		!strings.Contains(err.Error(), "per user") {
		t.Fatalf("ordinary user past cap: %v", err)
	}
}

// Inboxes and their emails are only reachable by the creator while still a
// team member; everything else is 404, never 403.
func TestIntegration_InboxAccess_RequiresCurrentTeamMembership(t *testing.T) {
	pool := svcTestPool(t)
	svc := newInboxSvcDB(pool, newFakeRedisInbox(), testCfg())
	emailSvc := NewEmailService(postgres.NewEmailRepo(pool), postgres.NewInboxRepo(pool), nil, nil)
	checker, _ := dbChecker(pool)
	emailSvc.SetTeamPermissionChecker(checker)
	f := seedInboxFixture(t, pool)
	ctx := asUser(f.user)
	inboxID, _ := seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)

	if _, err := svc.GetInbox(ctx, inboxID, f.user); err != nil {
		t.Fatalf("owner: %v", err)
	}
	stranger := newUser(t, pool)
	if _, err := svc.GetInbox(ctx, inboxID, stranger); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("stranger: %v", err)
	}

	mustExec(t, pool, `DELETE FROM team_memberships WHERE team_id=$1 AND user_id=$2`, f.team, f.user)
	if _, err := svc.GetInbox(ctx, inboxID, f.user); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("former member GetInbox: %v", err)
	}
	if _, err := svc.ExtendTTL(ctx, inboxID, f.user, "10m"); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("former member ExtendTTL: %v", err)
	}
	if _, err := svc.DeleteInbox(ctx, inboxID, f.user); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("former member DeleteInbox: %v", err)
	}
	if _, _, err := emailSvc.ListByInbox(ctx, inboxID, f.user, 1, 20); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("former member ListByInbox: %v", err)
	}
}

// ExtendTTL rejects non-positive extensions and moves stored emails' expiry
// with the inbox.
func TestIntegration_ExtendTTL_ValidatesAndExtendsEmails(t *testing.T) {
	pool := svcTestPool(t)
	svc := newInboxSvcDB(pool, newFakeRedisInbox(), testCfg())
	f := seedInboxFixture(t, pool)
	ctx := asUser(f.user)
	inboxID, addr := seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)
	emailID := uuid.New()
	mustExec(t, pool, `INSERT INTO emails (id, inbox_id, from_address, to_address, expires_at) VALUES ($1,$2,'a@b.c',$3,$4)`,
		emailID, inboxID, addr, time.Now().Add(time.Hour))

	for _, ext := range []string{"0s", "-5m"} {
		if _, err := svc.ExtendTTL(ctx, inboxID, f.user, ext); err == nil {
			t.Fatalf("extension %q accepted", ext)
		}
	}
	in, err := svc.ExtendTTL(ctx, inboxID, f.user, "3h")
	if err != nil {
		t.Fatal(err)
	}
	var emailExp time.Time
	if err := pool.QueryRow(ctx, `SELECT expires_at FROM emails WHERE id=$1`, emailID).Scan(&emailExp); err != nil {
		t.Fatal(err)
	}
	if emailExp.Before(in.ExpiresAt.Add(-time.Second)) {
		t.Fatalf("email expires %s, inbox %s", emailExp, in.ExpiresAt)
	}
}

// Inbox search treats LIKE metacharacters literally.
func TestIntegration_InboxSearch_EscapesLikePatterns(t *testing.T) {
	pool := svcTestPool(t)
	svc := newInboxSvcDB(pool, newFakeRedisInbox(), testCfg())
	f := seedInboxFixture(t, pool)
	ctx := asUser(f.user)
	seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)
	seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)

	for _, q := range []string{"%", "_", `\`} {
		_, total, err := svc.ListByUserWithStatus(ctx, f.user, "active", q, 1, 20)
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}
		if total != 0 {
			t.Fatalf("search %q matched %d inboxes; metacharacters must be literal", q, total)
		}
	}
	_, total, err := svc.ListByUserWithStatus(ctx, f.user, "active", f.domainName, 1, 20)
	if err != nil || total != 2 {
		t.Fatalf("plain search: %v total=%d", err, total)
	}
}
