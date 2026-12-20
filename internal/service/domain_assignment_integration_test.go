package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// An admin of org A must not unassign, inspect or force-delete org B's
// assignments by pairing A's orgId with B's teamId/domainId.
func TestIntegration_Unassign_CrossOrgIsNotFound(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	redis := newFakeRedisInbox()
	svc := newAssignmentSvcDB(pool, redis)

	attackerOrg := seedOrg2(t, pool)
	victimOrg := seedOrg2(t, pool)
	victimTeam := seedTeam(t, pool, victimOrg, false)
	victimDomain, name := seedDomain(t, pool, victimOrg, true)
	aID := seedAssignment(t, pool, victimTeam, victimDomain, "full")
	victim := newUser(t, pool)
	inboxID, _ := seedInbox(t, pool, aID, victimDomain, victim, name)

	for _, force := range []bool{false, true} {
		_, err := svc.Unassign(ctx, attackerOrg, victimTeam, victimDomain, force)
		if !errors.Is(err, postgres.ErrNotFound) {
			t.Fatalf("force=%v: cross-org unassign: got %v, want not found", force, err)
		}
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM domain_assignments WHERE id=$1`, aID); n != 1 {
		t.Fatal("victim assignment was removed")
	}
	if !inboxActive(t, pool, inboxID) {
		t.Fatal("victim inbox was expired")
	}
	if _, err := svc.GetInOrg(ctx, attackerOrg, victimTeam, victimDomain); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("GetInOrg cross-org: %v", err)
	}
}

// The 409 body lists only the assignment's own inboxes, not every inbox on the
// domain (which may belong to other teams).
func TestIntegration_Unassign_ConflictListsOnlyAssignmentInboxes(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	redis := newFakeRedisInbox()
	svc := newAssignmentSvcDB(pool, redis)

	org := seedOrg2(t, pool)
	teamA := seedTeam(t, pool, org, false)
	teamB := seedTeam(t, pool, org, false)
	dom, name := seedDomain(t, pool, org, true)
	aA := seedAssignment(t, pool, teamA, dom, "full")
	aB := seedAssignment(t, pool, teamB, dom, "full")
	u := newUser(t, pool)
	inA, addrA := seedInbox(t, pool, aA, dom, u, name)
	inB, _ := seedInbox(t, pool, aB, dom, u, name)

	res, err := svc.Unassign(ctx, org, teamA, dom, false)
	if !errors.Is(err, ErrAssignmentHasActiveInboxes) {
		t.Fatalf("want ErrAssignmentHasActiveInboxes, got %v", err)
	}
	if len(res.Inboxes) != 1 || res.Inboxes[0].ID != inA {
		t.Fatalf("conflict listed %+v, want only %s", res.Inboxes, inA)
	}

	res, err = svc.Unassign(ctx, org, teamA, dom, true)
	if err != nil {
		t.Fatalf("force unassign: %v", err)
	}
	if res.ExpiredInboxes != 1 {
		t.Fatalf("expired = %d, want 1", res.ExpiredInboxes)
	}
	if !redis.wasDeleted(addrA) {
		t.Fatal("redis address key not removed")
	}
	if !inboxActive(t, pool, inB) {
		t.Fatal("other team's inbox on the same domain must stay active")
	}
	if n := count(t, pool, `SELECT COUNT(*) FROM domain_assignments WHERE id=$1`, aA); n != 0 {
		t.Fatal("assignment not removed")
	}
}

func TestIntegration_AssignDomain_BindsTeamAndDomainToOrg(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newAssignmentSvcDB(pool, newFakeRedisInbox())

	orgA := seedOrg2(t, pool)
	orgB := seedOrg2(t, pool)
	teamA := seedTeam(t, pool, orgA, false)
	teamB := seedTeam(t, pool, orgB, false)
	domA, _ := seedDomain(t, pool, orgA, true)
	domB, _ := seedDomain(t, pool, orgB, true)
	actor := newUser(t, pool)

	// Org A admin assigning A's domain to B's team.
	_, err := svc.AssignDomain(ctx, orgA, teamB, domain.CreateAssignmentInput{DomainID: domA.String(), AccessLevel: "full"}, actor)
	if !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("foreign team: got %v, want not found", err)
	}
	// Org A admin assigning B's domain to A's team.
	_, err = svc.AssignDomain(ctx, orgA, teamA, domain.CreateAssignmentInput{DomainID: domB.String(), AccessLevel: "full"}, actor)
	if !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("foreign domain: got %v, want not found", err)
	}
	if _, err := svc.AssignDomain(ctx, orgA, teamA, domain.CreateAssignmentInput{DomainID: domA.String(), AccessLevel: "full"}, actor); err != nil {
		t.Fatalf("same-org assign: %v", err)
	}
}

func TestIntegration_UpdateAssignment_OrgControlledFieldsAndTTLClamp(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newAssignmentSvcDB(pool, newFakeRedisInbox())

	org := seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)
	dom, _ := seedDomain(t, pool, org, true)
	seedAssignment(t, pool, team, dom, "read_only")

	full := "full"
	if _, err := svc.UpdateAssignment(ctx, org, team, dom, domain.UpdateAssignmentInput{AccessLevel: &full}, false); !errors.Is(err, ErrOrgSettingRequiresOrgPermission) {
		t.Fatalf("team-level access_level change: got %v", err)
	}
	enabled := "enabled"
	if _, err := svc.UpdateAssignment(ctx, org, team, dom, domain.UpdateAssignmentInput{Settings: &domain.AssignmentSettings{AttachmentsEnabled: &enabled}}, false); !errors.Is(err, ErrOrgSettingRequiresOrgPermission) {
		t.Fatalf("team-level attachments change: got %v", err)
	}
	if _, err := svc.UpdateAssignment(ctx, org, team, dom, domain.UpdateAssignmentInput{AccessLevel: &full}, true); err != nil {
		t.Fatalf("org-level access_level change: %v", err)
	}

	for _, bad := range []string{"-1h", "0s", "nope"} {
		v := bad
		if _, err := svc.UpdateAssignment(ctx, org, team, dom, domain.UpdateAssignmentInput{Settings: &domain.AssignmentSettings{MaxInboxTTL: &v}}, false); err == nil {
			t.Fatalf("max_inbox_ttl %q accepted", bad)
		}
	}
	huge := "100000h"
	a, err := svc.UpdateAssignment(ctx, org, team, dom, domain.UpdateAssignmentInput{Settings: &domain.AssignmentSettings{MaxInboxTTL: &huge}}, false)
	if err != nil {
		t.Fatalf("clamp: %v", err)
	}
	if a.Settings.MaxInboxTTL == nil || *a.Settings.MaxInboxTTL != "24h0m0s" {
		t.Fatalf("max_inbox_ttl = %v, want clamped to system max 24h", a.Settings.MaxInboxTTL)
	}

	otherOrg := seedOrg2(t, pool)
	if _, err := svc.UpdateAssignment(ctx, otherOrg, team, dom, domain.UpdateAssignmentInput{AccessLevel: &full}, true); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("cross-org update: %v", err)
	}
}

func TestIntegration_WebhookStats_BoundToTeam(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := NewWebhookService(postgres.NewWebhookRepo(pool))

	org := seedOrg2(t, pool)
	teamA := seedTeam(t, pool, org, false)
	teamB := seedTeam(t, pool, org, false)
	u := newUser(t, pool)
	whID := uuid.New()
	mustExec(t, pool, `INSERT INTO webhooks (id, team_id, created_by, url, secret, events, active) VALUES ($1,$2,$3,'https://example.com/h','s','["email.received"]'::jsonb,TRUE)`,
		whID, teamA, u)

	if _, err := svc.GetWebhookStats(ctx, teamB, whID); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("cross-team stats: got %v, want not found", err)
	}
	if _, err := svc.GetWebhookStats(ctx, teamA, whID); err != nil {
		t.Fatalf("own stats: %v", err)
	}
	if err := svc.Delete(ctx, teamA, uuid.New()); !errors.Is(err, postgres.ErrNotFound) {
		t.Fatalf("delete missing: got %v, want not found", err)
	}
	bad := []string{"email.received", "bogus.event"}
	if _, err := svc.Update(ctx, teamA, whID, domain.UpdateWebhookInput{Events: bad}); err == nil {
		t.Fatal("update accepted an invalid event")
	}
}
