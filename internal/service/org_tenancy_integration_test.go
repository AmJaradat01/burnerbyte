package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

type fakeSessionRevoker struct {
	mu      sync.Mutex
	revoked []uuid.UUID
}

func (f *fakeSessionRevoker) RevokeAllByUser(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, id)
	return nil
}

func (f *fakeSessionRevoker) MarkRevoked(_ context.Context, id uuid.UUID) {}

func (f *fakeSessionRevoker) has(id uuid.UUID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.revoked {
		if r == id {
			return true
		}
	}
	return false
}

func strp(s string) *string { return &s }
func intp(i int) *int       { return &i }

// RevokeInvite must not revoke another org's invite by id.
func TestIntegration_RevokeInvite_ScopedToOrg(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newOrgSvcDB(pool)

	orgA := seedOrg2(t, pool)
	orgB := seedOrg2(t, pool)
	inv := seedInvite(t, pool, orgB, "x-"+uuid.New().String()[:8]+"@corp.com", uuid.New().String())

	if _, err := svc.RevokeInvite(ctx, orgA, inv); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("cross-org revoke: got %v, want not found", err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invites WHERE id=$1`, inv); n != 1 {
		t.Fatal("other org's invite was deleted")
	}
	if _, err := svc.RevokeInvite(ctx, orgB, inv); err != nil {
		t.Fatalf("same-org revoke: %v", err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM invites WHERE id=$1`, inv); n != 0 {
		t.Fatal("invite not deleted")
	}
	if _, err := svc.RevokeInvite(ctx, orgB, inv); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("second revoke: got %v, want not found", err)
	}
}

func TestIntegration_UpdateSettings_ValidationAndPersistence(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newOrgSvcDB(pool)
	svc.SetPlatformMaxInboxTTL(func() time.Duration { return testDefaults().MaxInboxTTL })
	org := seedOrg2(t, pool)

	// Quota fields are system-admin only.
	if _, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{MaxDomains: intp(500)}, false); !errors.Is(err, ErrQuotaSettingRequiresSystemAdmin) {
		t.Fatalf("org admin raising max_domains: %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{MaxTeams: intp(5)}, true); err != nil {
		t.Fatalf("sysadmin max_teams: %v", err)
	}

	bad := []domain.OrgSettings{
		{MaxInboxTTL: strp("0s")},
		{MaxInboxTTL: strp("-1h")},
		{MaxInboxTTL: strp("forever")},
		{MaxInboxTTL: strp("1000h")}, // above platform max (24h)
		{DefaultInboxTTL: strp("0s")},
		{MaxInboxTTL: strp("1h"), DefaultInboxTTL: strp("2h")},
		{RenewalPolicy: strp("sometimes")},
		{RenewalPolicy: strp("fixed")}, // no renewal_ttl
		{RenewalTTL: strp("-5m")},
	}
	for i, s := range bad {
		if _, err := svc.UpdateSettings(ctx, org, s, false); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}

	got, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{
		MaxInboxTTL: strp("2h"), DefaultInboxTTL: strp("30m"),
		RenewalPolicy: strp("fixed"), RenewalTTL: strp("1h"),
	}, false)
	if err != nil {
		t.Fatalf("valid update: %v", err)
	}
	if got.Settings.RenewalPolicy == nil || *got.Settings.RenewalPolicy != "fixed" ||
		got.Settings.RenewalTTL == nil || *got.Settings.RenewalTTL != "1h" {
		t.Fatalf("renewal settings not returned: %+v", got.Settings)
	}
	reloaded, err := svc.GetSettings(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.RenewalPolicy == nil || *reloaded.RenewalPolicy != "fixed" || reloaded.RenewalTTL == nil {
		t.Fatalf("renewal settings not persisted: %+v", reloaded)
	}
	// A later partial update can't push default above the stored max.
	if _, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{DefaultInboxTTL: strp("3h")}, false); err == nil {
		t.Fatal("default above stored max accepted")
	}
}

// DeactivateUser expires the user's inboxes on the org's domains, keeps their
// inboxes elsewhere, and only revokes sessions once no org membership remains.
func TestIntegration_DeactivateUser_ExpiresInboxesAndScopesSessionRevocation(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	redis := newFakeRedisInbox()
	sessions := &fakeSessionRevoker{}
	svc := newOrgSvcDB(pool)
	svc.SetMemberAccessDeps(postgres.NewInboxRepo(pool), redis, sessions, sessions)

	orgA := seedOrg2(t, pool)
	orgB := seedOrg2(t, pool)
	owner := newUser(t, pool)
	seedOrgMember(t, pool, orgA, owner, "owner")
	user := newUser(t, pool)
	seedOrgMember(t, pool, orgA, user, "member")
	seedOrgMember(t, pool, orgB, user, "member")

	teamA := seedTeam(t, pool, orgA, false)
	seedTeamMember(t, pool, teamA, user, "member")
	domA, nameA := seedDomain(t, pool, orgA, true)
	inA, addrA := seedInbox(t, pool, seedAssignment(t, pool, teamA, domA, "full"), domA, user, nameA)

	teamB := seedTeam(t, pool, orgB, false)
	seedTeamMember(t, pool, teamB, user, "member")
	domB, nameB := seedDomain(t, pool, orgB, true)
	inB, _ := seedInbox(t, pool, seedAssignment(t, pool, teamB, domB, "full"), domB, user, nameB)

	res, err := svc.DeactivateUser(ctx, orgA, user)
	if err != nil {
		t.Fatalf("deactivate in A: %v", err)
	}
	if res.ExpiredInboxes != 1 || inboxActive(t, pool, inA) || !redis.wasDeleted(addrA) {
		t.Fatalf("org A inbox not expired: %+v", res)
	}
	if !inboxActive(t, pool, inB) {
		t.Fatal("org B inbox was expired")
	}
	if res.SessionsRevoked || res.SessionsStatus != SessionsRetained || sessions.has(user) {
		t.Fatalf("sessions revoked while user still belongs to org B: %+v", res)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE user_id=$1 AND team_id=$2`, user, teamA); n != 0 {
		t.Fatal("team membership in org A kept")
	}

	res, err = svc.DeactivateUser(ctx, orgB, user)
	if err != nil {
		t.Fatalf("deactivate in B: %v", err)
	}
	if !res.SessionsRevoked || res.SessionsStatus != SessionsRevoked || !sessions.has(user) {
		t.Fatalf("sessions not revoked after last org membership removed: %+v", res)
	}
	if _, err := svc.DeactivateUser(ctx, orgB, user); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("deactivate non-member: %v", err)
	}
}

// Two owners demoting each other concurrently must leave one owner.
func TestIntegration_ChangeRole_ConcurrentLastOwner(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newOrgSvcDB(pool)

	for iter := 0; iter < 10; iter++ {
		org := seedOrg2(t, pool)
		a, b := newUser(t, pool), newUser(t, pool)
		seedOrgMember(t, pool, org, a, "owner")
		seedOrgMember(t, pool, org, b, "owner")

		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = svc.ChangeRole(ctx, org, a, "admin") }()
		go func() { defer wg.Done(); _ = svc.ChangeRole(ctx, org, b, "admin") }()
		wg.Wait()

		if n := count(t, pool, `SELECT COUNT(*) FROM org_memberships WHERE org_id=$1 AND role='owner'`, org); n != 1 {
			t.Fatalf("iteration %d: %d owners left", iter, n)
		}
	}
}

// Inviting an existing member is rejected, and accepting an invite for an org
// the user already belongs to is idempotent instead of aborting the tx.
func TestIntegration_Invite_ExistingMember(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newOrgSvcDB(pool)

	org := seedOrg2(t, pool)
	email := "m-" + uuid.New().String()[:8] + "@corp.com"
	user := seedUser(t, pool, email)
	seedOrgMember(t, pool, org, user, "member")
	team := seedTeam(t, pool, org, false)

	bypassDNS(t)
	if _, err := svc.InviteMember(ctx, org, domain.InviteMemberInput{Email: email, OrgRole: "member"}, user); err == nil ||
		!strings.Contains(err.Error(), "already a member") {
		t.Fatalf("invite for an existing member: %v", err)
	}

	token := uuid.New().String()
	inv := seedInvite(t, pool, org, email, token)
	seedInviteTeam(t, pool, inv, team, "member")
	if _, err := svc.AcceptInvite(ctx, token, user, email); err != nil {
		t.Fatalf("accept for existing member: %v", err)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM org_memberships WHERE org_id=$1 AND user_id=$2`, org, user); n != 1 {
		t.Fatalf("org memberships = %d", n)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id=$1 AND user_id=$2`, team, user); n != 1 {
		t.Fatalf("team memberships = %d", n)
	}
}

// Deleting an org keeps its audit history, detached and stamped with the org.
func TestIntegration_DeleteOrg_KeepsAuditLogs(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	org := seedOrg2(t, pool)
	entry := uuid.New()
	mustExec(t, pool, `INSERT INTO audit_logs (id, org_id, action, resource_type, resource_id) VALUES ($1,$2,'team.created','team',$1)`, entry, org)

	if err := newOrgSvcDB(pool).DeleteOrg(ctx, org); err != nil {
		t.Fatalf("delete org: %v", err)
	}
	var orgID *uuid.UUID
	var deletedOrg string
	if err := pool.QueryRow(ctx, `SELECT org_id, metadata->>'deleted_org_id' FROM audit_logs WHERE id=$1`, entry).Scan(&orgID, &deletedOrg); err != nil {
		t.Fatalf("audit row gone: %v", err)
	}
	if orgID != nil || deletedOrg != org.String() {
		t.Fatalf("org_id=%v deleted_org_id=%q", orgID, deletedOrg)
	}
}

// Membership roles are validated against the roles table (migration 000052):
// custom roles can be granted, unknown or wrong-scope roles cannot, and an
// assigned role cannot be deleted.
func TestIntegration_MembershipRolesReferenceRolesTable(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	org := seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)
	value := "auditor-" + uuid.New().String()[:8]
	var roleID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO roles (scope, value, label, rank) VALUES ('org', $1, 'Auditor', 1) RETURNING id`, value).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM org_memberships WHERE role=$1`, value)
		_, _ = pool.Exec(context.Background(), `DELETE FROM roles WHERE scope='org' AND value=$1`, value)
	})

	u := newUser(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,$4)`, uuid.New(), u, org, value); err != nil {
		t.Fatalf("custom org role rejected: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,'nonexistent')`, uuid.New(), newUser(t, pool), org); err == nil {
		t.Fatal("unknown org role accepted")
	}
	// Scope-aware: an org-only role is not a valid team role.
	if _, err := pool.Exec(ctx, `INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1,$2,$3,$4)`, uuid.New(), u, team, value); err == nil {
		t.Fatal("org role accepted as a team role")
	}
	if err := postgres.NewRoleRepo(pool).DeleteRole(ctx, roleID); !errors.Is(err, postgres.ErrRoleInUse) {
		t.Fatalf("deleting an assigned role: %v", err)
	}
}
