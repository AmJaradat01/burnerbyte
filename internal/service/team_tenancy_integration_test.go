package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

func newTeamSvcDB(pool *pgxpool.Pool, redis RedisInboxDeleter) *TeamService {
	svc := NewTeamService(pool, postgres.NewTeamRepo(pool), postgres.NewOrgRepo(pool), postgres.NewUserRepo(pool), nil, testCfg())
	svc.SetInboxDeps(postgres.NewInboxRepo(pool), redis)
	return svc
}

func userEmail(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) string {
	t.Helper()
	var e string
	if err := pool.QueryRow(context.Background(), `SELECT email FROM users WHERE id=$1`, id).Scan(&e); err != nil {
		t.Fatal(err)
	}
	return e
}

// Team membership requires org membership, for every add path.
func TestIntegration_TeamMembersMustBeOrgMembers(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newTeamSvcDB(pool, newFakeRedisInbox())

	org := seedOrg2(t, pool)
	otherOrg := seedOrg2(t, pool)
	creator := newUser(t, pool)
	seedOrgMember(t, pool, org, creator, "admin")
	insider := newUser(t, pool)
	seedOrgMember(t, pool, org, insider, "member")
	outsider := newUser(t, pool)
	seedOrgMember(t, pool, otherOrg, outsider, "member")

	verified, _ := seedDomain(t, pool, org, true)
	unverified, _ := seedDomain(t, pool, org, false)
	foreign, _ := seedDomain(t, pool, otherOrg, true)

	res, err := svc.CreateTeam(ctx, org, domain.CreateTeamInput{
		Name: "T " + uuid.New().String()[:8],
		Members: []domain.AddTeamMemberInput{
			{Email: userEmail(t, pool, insider), Role: "member"},
			{Email: userEmail(t, pool, insider), Role: "member"}, // duplicate: ignored, not a tx abort
			{Email: userEmail(t, pool, outsider), Role: "member"},
			{Email: "nobody-" + uuid.New().String()[:8] + "@corp.com", Role: "member"},
		},
		Domains: []domain.CreateTeamDomainInput{
			{DomainID: verified.String()},
			{DomainID: verified.String()}, // duplicate: ignored
			{DomainID: unverified.String()},
			{DomainID: foreign.String()},
		},
	}, creator)
	if err != nil {
		t.Fatalf("create team: %v", err)
	}
	teamID := res.Team.ID
	if len(res.FailedMembers) != 2 {
		t.Fatalf("failed members = %+v", res.FailedMembers)
	}
	for _, f := range res.FailedMembers {
		if f.Reason != ErrNotOrgMember.Error() {
			t.Fatalf("non-uniform failure reason %q", f.Reason)
		}
	}
	if res.AssignedDomains != 1 || len(res.FailedDomains) != 2 {
		t.Fatalf("domains: assigned=%d failed=%+v", res.AssignedDomains, res.FailedDomains)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id=$1`, teamID); n != 2 {
		t.Fatalf("team has %d members, want creator+insider", n)
	}

	if err := svc.AddMember(ctx, teamID, domain.AddTeamMemberInput{UserID: outsider.String(), Role: "member"}); !errors.Is(err, ErrNotOrgMember) {
		t.Fatalf("AddMember outsider: %v", err)
	}
	if err := svc.AddMember(ctx, teamID, domain.AddTeamMemberInput{UserID: insider.String(), Role: "member"}); !errors.Is(err, postgres.ErrConflict) {
		t.Fatalf("AddMember existing: %v", err)
	}
	r, err := svc.BulkAddMembers(ctx, teamID, []domain.AddTeamMemberInput{{UserID: outsider.String(), Role: "member"}})
	if err != nil || r.AddedCount != 0 || len(r.Failed) != 1 {
		t.Fatalf("bulk add outsider: %v %+v", err, r)
	}
}

// Removing or losing team membership expires the member's inboxes there.
func TestIntegration_TeamRemoveMember_ExpiresInboxes(t *testing.T) {
	pool := svcTestPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	redis := newFakeRedisInbox()
	svc := newTeamSvcDB(pool, redis)

	org := seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)
	lead, a, b := newUser(t, pool), newUser(t, pool), newUser(t, pool)
	for _, u := range []uuid.UUID{lead, a, b} {
		seedOrgMember(t, pool, org, u, "member")
	}
	seedTeamMember(t, pool, team, lead, "lead")
	seedTeamMember(t, pool, team, a, "member")
	seedTeamMember(t, pool, team, b, "member")
	dom, name := seedDomain(t, pool, org, true)
	asg := seedAssignment(t, pool, team, dom, "full")
	inA, addrA := seedInbox(t, pool, asg, dom, a, name)
	inB, addrB := seedInbox(t, pool, asg, dom, b, name)
	inLead, _ := seedInbox(t, pool, asg, dom, lead, name)

	if err := svc.RemoveMember(ctx, team, a); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if inboxActive(t, pool, inA) || !redis.wasDeleted(addrA) {
		t.Fatal("removed member's inbox still active")
	}
	if err := svc.LeaveTeam(ctx, org, team, b); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if inboxActive(t, pool, inB) || !redis.wasDeleted(addrB) {
		t.Fatal("leaving member's inbox still active")
	}
	if !inboxActive(t, pool, inLead) {
		t.Fatal("other member's inbox was expired")
	}
	if err := svc.RemoveMember(ctx, team, a); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("remove non-member: %v", err)
	}
}

// Concurrent removals of the two leads must leave one lead.
func TestIntegration_TeamLastLead_Concurrent(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newTeamSvcDB(pool, newFakeRedisInbox())

	ops := map[string]func(org, team, user uuid.UUID) error{
		"remove": func(_, team, user uuid.UUID) error { return svc.RemoveMember(ctx, team, user) },
		"leave":  func(org, team, user uuid.UUID) error { return svc.LeaveTeam(ctx, org, team, user) },
		"demote": func(_, team, user uuid.UUID) error { return svc.ChangeRole(ctx, team, user, "member") },
		"bulk": func(_, team, user uuid.UUID) error {
			_, err := svc.BulkRemoveMembers(ctx, team, []uuid.UUID{user})
			return err
		},
	}
	for name, op := range ops {
		for iter := 0; iter < 5; iter++ {
			org := seedOrg2(t, pool)
			team := seedTeam(t, pool, org, false)
			l1, l2 := newUser(t, pool), newUser(t, pool)
			seedTeamMember(t, pool, team, l1, "lead")
			seedTeamMember(t, pool, team, l2, "lead")

			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); _ = op(org, team, l1) }()
			go func() { defer wg.Done(); _ = op(org, team, l2) }()
			wg.Wait()

			if n := count(t, pool, `SELECT COUNT(*) FROM team_memberships WHERE team_id=$1 AND role='lead'`, team); n != 1 {
				t.Fatalf("%s iteration %d: %d leads left", name, iter, n)
			}
		}
	}
}

func TestIntegration_TeamSettings_TTLValidation(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newTeamSvcDB(pool, newFakeRedisInbox())
	org := seedOrg2(t, pool)
	mustExec(t, pool, `UPDATE organizations SET settings = '{"max_inbox_ttl":"2h"}'::jsonb WHERE id=$1`, org)
	team := seedTeam(t, pool, org, false)

	bad := []domain.TeamSettings{
		{MaxInboxTTL: strp("0s")},
		{MaxInboxTTL: strp("-1h")},
		{MaxInboxTTL: strp("bogus")},
		{MaxInboxTTL: strp("3h")}, // above org max
		{DefaultInboxTTL: strp("0s")},
		{DefaultInboxTTL: strp("3h")}, // above org max (no team max)
		{MaxInboxTTL: strp("1h"), DefaultInboxTTL: strp("90m")},
		{MaxInboxesPerDomain: intp(0)},
		{AttachmentsEnabled: strp("yes")},
	}
	for i, s := range bad {
		s := s
		if _, err := svc.UpdateTeam(ctx, org, team, domain.UpdateTeamInput{Settings: &s}, true); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
	got, err := svc.UpdateTeam(ctx, org, team, domain.UpdateTeamInput{Settings: &domain.TeamSettings{
		MaxInboxTTL: strp("1h"), DefaultInboxTTL: strp("30m"), AttachmentsEnabled: strp("disabled"),
	}}, true)
	if err != nil {
		t.Fatalf("valid update: %v", err)
	}
	if *got.Settings.MaxInboxTTL != "1h" || *got.Settings.DefaultInboxTTL != "30m" {
		t.Fatalf("settings: %+v", got.Settings)
	}
	// Lowering max below the stored default is rejected.
	if _, err := svc.UpdateTeam(ctx, org, team, domain.UpdateTeamInput{Settings: &domain.TeamSettings{MaxInboxTTL: strp("10m")}}, true); err == nil {
		t.Fatal("max below stored default accepted")
	}
	// Clearing works.
	got, err = svc.UpdateTeam(ctx, org, team, domain.UpdateTeamInput{Settings: &domain.TeamSettings{MaxInboxTTL: strp(""), DefaultInboxTTL: strp("")}}, true)
	if err != nil || got.Settings.MaxInboxTTL != nil || got.Settings.DefaultInboxTTL != nil {
		t.Fatalf("clear: %v %+v", err, got)
	}
}

// TransferTeam expires the team's inboxes, drops their Redis keys and drops
// members not in the target org, atomically.
func TestIntegration_TransferTeam_ExpiresInboxes(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	redis := newFakeRedisInbox()
	svc := newTeamSvcDB(pool, redis)

	src, dst := seedOrg2(t, pool), seedOrg2(t, pool)
	team := seedTeam(t, pool, src, false)
	stays, goes := newUser(t, pool), newUser(t, pool)
	seedOrgMember(t, pool, src, stays, "member")
	seedOrgMember(t, pool, dst, stays, "member")
	seedOrgMember(t, pool, src, goes, "member")
	seedTeamMember(t, pool, team, stays, "lead")
	seedTeamMember(t, pool, team, goes, "member")
	dom, name := seedDomain(t, pool, src, true)
	asg := seedAssignment(t, pool, team, dom, "full")
	_, addr := seedInbox(t, pool, asg, dom, goes, name)

	res, err := svc.TransferTeam(ctx, src, team, dst)
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	if res.ExpiredInboxes != 1 || !redis.wasDeleted(addr) {
		t.Fatalf("inbox not expired/key not dropped: %+v", res)
	}
	if res.Team.OrgID != dst || len(res.RemovedMembers) != 1 || res.RemovedMembers[0].UserID != goes {
		t.Fatalf("transfer result: %+v", res)
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM domain_assignments WHERE team_id=$1`, team); n != 0 {
		t.Fatal("assignments kept")
	}
	if _, err := svc.TransferTeam(ctx, src, team, dst); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("second transfer from old org: %v", err)
	}
}
