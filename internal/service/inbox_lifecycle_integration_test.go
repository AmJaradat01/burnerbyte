package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/smtp"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// ── Reserved local parts (role addresses) ──

// A member cannot claim admin@ or postmaster@ on the org's domain, by any
// spelling, through either create path; other aliases and random addresses
// still work.
func TestIntegration_CreateInbox_RefusesReservedAliases(t *testing.T) {
	pool := svcTestPool(t)
	f := seedInboxFixture(t, pool)
	cfg := testCfg()
	cfg.Defaults.ReservedInboxAliases = config.DefaultReservedInboxAliases
	redis := newFakeRedisInbox()
	svc := newInboxSvcDB(pool, redis, cfg)
	ctx := asUser(f.user)
	keyCtx := context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{
		UserID: f.user, AuthMethod: auth.AuthMethodAPIKey, APIKeyTeamID: f.team,
		APIKeyScopes: []string{"team.inboxes.create"},
	})

	for _, alias := range []string{"admin", "Postmaster", "WEBMASTER", "hostmaster", "administrator", "abuse"} {
		a := alias
		if _, err := svc.CreateInboxByAssignment(ctx, f.assignment, f.user, domain.CreateInboxInput{CustomAlias: &a}); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("session create %q: err = %v, want reserved", alias, err)
		}
		if _, err := svc.CreateInboxByAssignment(keyCtx, f.assignment, f.user, domain.CreateInboxInput{CustomAlias: &a}); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("API key create %q: err = %v, want reserved", alias, err)
		}
		if _, err := svc.CreateInbox(ctx, f.team, f.domainID, f.user, domain.CreateInboxInput{CustomAlias: &a}); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("team create %q: err = %v, want reserved", alias, err)
		}
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM inboxes WHERE domain_id = $1`, f.domainID); n != 0 {
		t.Fatalf("%d inboxes created with reserved aliases", n)
	}
	if len(redis.keys) != 0 {
		t.Fatalf("routing keys written for refused aliases: %v", redis.keys)
	}

	alias := "Signup-QA"
	ib, err := svc.CreateInboxByAssignment(ctx, f.assignment, f.user, domain.CreateInboxInput{CustomAlias: &alias})
	if err != nil || ib.Address != "signup-qa" {
		t.Fatalf("ordinary alias: %+v, %v", ib, err)
	}
	ib, err = svc.CreateInboxByAssignment(ctx, f.assignment, f.user, domain.CreateInboxInput{})
	if err != nil || isReservedAlias(ib.Address, cfg.Defaults.ReservedInboxAliases) {
		t.Fatalf("random address: %+v, %v", ib, err)
	}
}

// ── ExtendTTL: team cap and inactive inboxes ──

// The team's max_inbox_ttl caps extension exactly as it caps creation.
// Before, a team limited to 1h could extend an inbox to a week.
func TestIntegration_ExtendTTL_HonoursTeamMaxTTL(t *testing.T) {
	pool := svcTestPool(t)
	f := seedInboxFixture(t, pool)
	mustExec(t, pool, `UPDATE teams SET settings = '{"max_inbox_ttl":"1h"}'::jsonb WHERE id = $1`, f.team)
	cfg := testCfg()
	cfg.Defaults.MaxInboxTTL = 7 * 24 * time.Hour
	svc := newInboxSvcDB(pool, newFakeRedisInbox(), cfg)
	ctx := asUser(f.user)

	long := "2h"
	if _, err := svc.CreateInboxByAssignment(ctx, f.assignment, f.user, domain.CreateInboxInput{TTL: &long}); err == nil {
		t.Fatal("create above the team cap was accepted")
	}
	ib, err := svc.CreateInboxByAssignment(ctx, f.assignment, f.user, domain.CreateInboxInput{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExtendTTL(ctx, ib.ID, f.user, "160h"); err == nil || !strings.Contains(err.Error(), "exceed max TTL (1h0m0s)") {
		t.Fatalf("extend past the team cap: err = %v", err)
	}
	if _, err := svc.ExtendTTL(ctx, ib.ID, f.user, "30m"); err != nil {
		t.Fatalf("extend within the team cap: %v", err)
	}

	// The assignment cascade still applies on top of the team cap.
	mustExec(t, pool, `UPDATE teams SET settings = '{}'::jsonb WHERE id = $1`, f.team)
	mustExec(t, pool, `UPDATE domain_assignments SET settings = '{"max_inbox_ttl":"45m"}'::jsonb WHERE id = $1`, f.assignment)
	if _, err := svc.ExtendTTL(ctx, ib.ID, f.user, "50m"); err == nil || !strings.Contains(err.Error(), "45m0s") {
		t.Fatalf("extend past the assignment cap: err = %v", err)
	}
}

// An expired or deactivated inbox cannot be extended, and extending it never
// writes its routing key back to Redis, where smtpd would accept mail for it
// and then drop the message.
func TestIntegration_ExtendTTL_RefusesInactiveInbox(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	f := seedInboxFixture(t, pool)
	redis := newFakeRedisInbox()
	svc := newInboxSvcDB(pool, redis, testCfg())
	ctx := asUser(f.user)

	cases := map[string]string{
		// A member removed and re-added before cleanup ran.
		"expired by off-boarding": `UPDATE inboxes SET is_active = FALSE, expires_at = NOW() - interval '1 second' WHERE id = $1`,
		// Deactivated with time left on the clock.
		"deactivated": `UPDATE inboxes SET is_active = FALSE WHERE id = $1`,
		// TTL ran out, cleanup has not run yet.
		"ttl elapsed": `UPDATE inboxes SET expires_at = NOW() - interval '1 second' WHERE id = $1`,
	}
	for name, sql := range cases {
		id, addr := seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)
		mustExec(t, pool, sql, id)
		_, err := svc.ExtendTTL(ctx, id, f.user, "5m")
		if !errors.Is(err, ErrInboxExpired) || !errors.Is(err, postgres.ErrConflict) {
			t.Errorf("%s: err = %v, want ErrInboxExpired (409)", name, err)
		}
		if _, ok := redis.keys[addr]; ok {
			t.Errorf("%s: routing key written back to Redis", name)
		}
		if inboxActive(t, pool, id) {
			t.Errorf("%s: inbox revived", name)
		}
	}

	// A live inbox still extends and gets its key refreshed.
	id, addr := seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)
	if _, err := svc.ExtendTTL(ctx, id, f.user, "5m"); err != nil {
		t.Fatalf("live inbox: %v", err)
	}
	if redis.keys[addr] != id.String() {
		t.Fatal("live inbox's routing key not refreshed")
	}
}

// ── /my/domains ──

func newAssignmentSvcWithPerms(pool *pgxpool.Pool, cfg *config.Config) *DomainAssignmentService {
	svc := newAssignmentSvcDB(pool, newFakeRedisInbox())
	checker, _ := dbChecker(pool)
	svc.SetTeamPermissionChecker(checker)
	svc.SetDefaultsSource(cfg.RuntimeDefaults)
	return svc
}

// The listing holds one entry per assignment the caller can create an inbox
// on: archived teams, teams whose role withholds team.inboxes.create and
// read-only assignments are left out, a domain shared by two of the
// caller's teams appears once per team with the team's name, and max_ttl is
// the cap creation applies, team settings included.
func TestIntegration_ListMyDomains_OnlyCreatableAssignments(t *testing.T) {
	pool := svcTestPool(t)
	org := seedOrg2(t, pool)
	user := newUser(t, pool)
	seedOrgMember(t, pool, org, user, "member")
	domainID, _ := seedDomain(t, pool, org, true)
	noCreate := seedCustomTeamRole(t, pool, "team.inboxes.view")

	addTeam := func(archived bool, role, access string) (uuid.UUID, uuid.UUID) {
		team := seedTeam(t, pool, org, archived)
		seedTeamMember(t, pool, team, user, role)
		return team, seedAssignment(t, pool, team, domainID, access)
	}
	_, archivedA := addTeam(true, "member", "full")
	_, noCreateA := addTeam(false, noCreate, "full")
	_, readOnlyA := addTeam(false, "member", "read_only")
	teamB, assignB := addTeam(false, "member", "full")
	teamC, assignC := addTeam(false, "lead", "create_inbox")
	mustExec(t, pool, `UPDATE teams SET settings = '{"max_inbox_ttl":"1h","default_inbox_ttl":"2h"}'::jsonb WHERE id = $1`, teamB)

	cfg := testCfg()
	svc := newAssignmentSvcWithPerms(pool, cfg)
	got, err := svc.ListByUser(asUser(user), user)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[uuid.UUID]domain.DomainAssignment{}
	for _, a := range got {
		byID[a.ID] = a
	}
	for name, id := range map[string]uuid.UUID{"archived team": archivedA, "role without create": noCreateA, "read-only": readOnlyA} {
		if _, ok := byID[id]; ok {
			t.Errorf("%s assignment listed", name)
		}
	}
	b, okB := byID[assignB]
	c, okC := byID[assignC]
	if !okB || !okC || len(got) != 2 {
		t.Fatalf("listing = %+v, want the two creatable assignments", got)
	}
	if b.TeamName == "" || c.TeamName == "" || b.TeamName == c.TeamName || b.TeamID != teamB || c.TeamID != teamC {
		t.Fatalf("team names not distinguishing the entries: %q / %q", b.TeamName, c.TeamName)
	}
	if b.MaxTTL != "1h0m0s" || b.DefaultTTL != "1h0m0s" {
		t.Fatalf("team B limits = default %s max %s, want both capped at the team's 1h", b.DefaultTTL, b.MaxTTL)
	}
	if c.MaxTTL != cfg.Defaults.MaxInboxTTL.String() {
		t.Fatalf("team C max = %s, want the platform %s", c.MaxTTL, cfg.Defaults.MaxInboxTTL)
	}

	// An API key sees only its own team's assignments, and only with the
	// create scope.
	keyCtx := func(team uuid.UUID, scopes ...string) context.Context {
		return context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{
			UserID: user, AuthMethod: auth.AuthMethodAPIKey, APIKeyTeamID: team, APIKeyScopes: scopes,
		})
	}
	got, err = svc.ListByUser(keyCtx(teamC, "team.inboxes.create"), user)
	if err != nil || len(got) != 1 || got[0].ID != assignC {
		t.Fatalf("API key for team C: %+v, %v", got, err)
	}
	got, err = svc.ListByUser(keyCtx(teamC, "team.inboxes.view"), user)
	if err != nil || len(got) != 0 {
		t.Fatalf("API key without the create scope: %+v, %v", got, err)
	}
}

// ── Team and org deletion drop the inbox routing keys ──

func newMiniRedisInboxRepo(t *testing.T) *redisrepo.InboxRepo {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return redisrepo.NewInboxRepo(rdb)
}

// Deleting a team removes its inboxes' Redis keys, so smtpd refuses mail for
// them at RCPT instead of accepting it and dropping the message.
func TestIntegration_DeleteTeam_DropsInboxRoutingKeys(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	f := seedInboxFixture(t, pool)
	other := seedTeam(t, pool, f.org, false)
	otherAssign := seedAssignment(t, pool, other, f.domainID, "full")
	seedTeamMember(t, pool, other, f.user, "member")

	rdb := newMiniRedisInboxRepo(t)
	gone1, addr1 := seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)
	_, addr2 := seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)
	kept, keptAddr := seedInbox(t, pool, otherAssign, f.domainID, f.user, f.domainName)
	for addr, id := range map[string]uuid.UUID{addr1: gone1, addr2: uuid.New(), keptAddr: kept} {
		if err := rdb.Set(ctx, addr, id.String(), time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	router := smtp.NewRouter(postgres.NewDomainRepo(pool), rdb, postgres.NewInboxRepo(pool))
	if _, err := router.CanAccept(ctx, addr1); err != nil {
		t.Fatalf("before delete: %v", err)
	}

	svc := NewTeamService(pool, postgres.NewTeamRepo(pool), postgres.NewOrgRepo(pool), postgres.NewUserRepo(pool), nil, testCfg())
	svc.SetInboxDeps(postgres.NewInboxRepo(pool), rdb)
	if err := svc.DeleteTeam(ctx, f.org, f.team); err != nil {
		t.Fatal(err)
	}

	for _, addr := range []string{addr1, addr2} {
		if v, _ := rdb.Get(ctx, addr); v != "" {
			t.Errorf("routing key for %s survived the team deletion", addr)
		}
		if _, err := router.CanAccept(ctx, addr); err == nil {
			t.Errorf("smtpd still accepts mail for %s", addr)
		}
	}
	// Another team's inbox on the same domain is untouched.
	if v, _ := rdb.Get(ctx, keptAddr); v != kept.String() {
		t.Fatal("another team's routing key was removed")
	}
	if _, err := router.CanAccept(ctx, keptAddr); err != nil {
		t.Fatalf("another team's inbox stopped accepting mail: %v", err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM teams WHERE id = $1`, f.team); n != 0 {
		t.Fatal("team not deleted")
	}

	// A team in another org is 404 and nothing is touched.
	if err := svc.DeleteTeam(ctx, uuid.New(), other); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("foreign org: %v", err)
	}
}

// Deleting an org removes every inbox routing key on its domains.
func TestIntegration_DeleteOrg_DropsInboxRoutingKeys(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	f := seedInboxFixture(t, pool)
	rdb := newMiniRedisInboxRepo(t)
	id, addr := seedInbox(t, pool, f.assignment, f.domainID, f.user, f.domainName)
	if err := rdb.Set(ctx, addr, id.String(), time.Hour); err != nil {
		t.Fatal(err)
	}
	survivor := seedInboxFixture(t, pool)
	sid, saddr := seedInbox(t, pool, survivor.assignment, survivor.domainID, survivor.user, survivor.domainName)
	if err := rdb.Set(ctx, saddr, sid.String(), time.Hour); err != nil {
		t.Fatal(err)
	}

	svc := newOrgSvcDB(pool)
	svc.SetMemberAccessDeps(postgres.NewInboxRepo(pool), rdb, nil, nil)
	if err := svc.DeleteOrg(ctx, f.org); err != nil {
		t.Fatal(err)
	}
	if v, _ := rdb.Get(ctx, addr); v != "" {
		t.Fatal("routing key survived the org deletion")
	}
	if v, _ := rdb.Get(ctx, saddr); v != sid.String() {
		t.Fatal("another org's routing key was removed")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM organizations WHERE id = $1`, f.org); n != 0 {
		t.Fatal("org not deleted")
	}
}
