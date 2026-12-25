package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// The teams page clears a team's max TTL by sending null. That used to decode
// to "no change" and the old value came back after a "Team updated" toast.
func TestIntegration_TeamSettings_NullClears(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newTeamSvcDB(pool, newFakeRedisInbox())
	org := seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)

	if _, err := svc.UpdateTeam(ctx, org, team, domain.UpdateTeamInput{Settings: &domain.TeamSettings{
		MaxInboxTTL: strp("2h"), DefaultInboxTTL: strp("1h"), MaxInboxesPerDomain: intp(4), AttachmentsEnabled: strp("disabled"),
	}}, true); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	decode := func(body string) domain.UpdateTeamInput {
		var in domain.UpdateTeamInput
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
		return in
	}

	// Clearing only the max keeps the default (still within the org max).
	got, err := svc.UpdateTeam(ctx, org, team, decode(`{"settings":{"max_inbox_ttl":null}}`), true)
	if err != nil {
		t.Fatalf("clear max: %v", err)
	}
	if got.Settings.MaxInboxTTL != nil || got.Settings.DefaultInboxTTL == nil || *got.Settings.DefaultInboxTTL != "1h" {
		t.Fatalf("max_inbox_ttl not cleared alone: %+v", got.Settings)
	}

	got, err = svc.UpdateTeam(ctx, org, team, decode(`{"settings":{"default_inbox_ttl":null,"attachments_enabled":null,"max_inboxes_per_domain":null}}`), true)
	if err != nil {
		t.Fatalf("clear rest: %v", err)
	}
	s := got.Settings
	if s.DefaultInboxTTL != nil || s.MaxInboxesPerDomain != nil || s.AttachmentsEnabled == nil || *s.AttachmentsEnabled != "inherit" {
		t.Fatalf("overrides not cleared: %+v", s)
	}
	reloaded, err := svc.GetTeam(ctx, org, team)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Settings.MaxInboxTTL != nil || reloaded.Settings.MaxInboxesPerDomain != nil {
		t.Fatalf("clears not persisted: %+v", reloaded.Settings)
	}
}
