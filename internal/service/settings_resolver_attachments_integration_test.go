package service

import (
	"context"
	"errors"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// A team's attachments_enabled used to be stored and then ignored: the
// resolver smtpd uses only looked at the assignment, the domain and the org.
// It now sits between the assignment and the domain, and only callers with
// org.domains.manage may change it.
func TestIntegration_ResolveAttachmentsEnabled_TeamLevel(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	org := seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)
	domainID, _ := seedDomain(t, pool, org, true)
	assignment := seedAssignment(t, pool, team, domainID, "full")

	resolver := NewSettingsResolver(postgres.NewDomainAssignmentRepo(pool), postgres.NewDomainRepo(pool),
		postgres.NewOrgRepo(pool), postgres.NewTeamRepo(pool), config.DefaultsConfig{AttachmentsEnabled: true})
	svc := newTeamSvcDB(pool, newFakeRedisInbox())

	check := func(want bool, msg string) {
		t.Helper()
		got, err := resolver.ResolveAttachmentsEnabled(ctx, assignment)
		if err != nil {
			t.Fatalf("%s: %v", msg, err)
		}
		if got != want {
			t.Fatalf("%s: attachments enabled = %v, want %v", msg, got, want)
		}
	}
	setTeam := func(v string, orgLevel bool) error {
		_, err := svc.UpdateTeam(ctx, org, team, domain.UpdateTeamInput{Settings: &domain.TeamSettings{AttachmentsEnabled: strp(v)}}, orgLevel)
		return err
	}

	check(true, "nothing set: system default")

	// A team lead (no org.domains.manage) cannot change it.
	if err := setTeam("disabled", false); !errors.Is(err, ErrTeamAttachmentsRequireOrgPermission) {
		t.Fatalf("team-level change: err = %v, want ErrTeamAttachmentsRequireOrgPermission", err)
	}
	check(true, "refused change left the policy alone")

	// The org turns attachments off for the team.
	if err := setTeam("disabled", true); err != nil {
		t.Fatalf("org-level disable: %v", err)
	}
	check(false, "team disabled")

	// A team lead resending the current value is not a change.
	if err := setTeam("disabled", false); err != nil {
		t.Fatalf("unchanged value from a team lead: %v", err)
	}

	// The domain allowing attachments does not override the team.
	mustExec(t, pool, `UPDATE domains SET settings = '{"attachments_enabled":"enabled"}'::jsonb WHERE id = $1`, domainID)
	check(false, "team disabled beats domain enabled")

	// The assignment (this team on this domain) beats the team.
	mustExec(t, pool, `UPDATE domain_assignments SET settings = '{"attachments_enabled":"enabled"}'::jsonb WHERE id = $1`, assignment)
	check(true, "assignment enabled beats team disabled")
	mustExec(t, pool, `UPDATE domain_assignments SET settings = '{}'::jsonb WHERE id = $1`, assignment)

	// Team enabled beats a domain and org that turned it off.
	mustExec(t, pool, `UPDATE domains SET settings = '{"attachments_enabled":"disabled"}'::jsonb WHERE id = $1`, domainID)
	mustExec(t, pool, `UPDATE organizations SET settings = '{"attachments_enabled":false}'::jsonb WHERE id = $1`, org)
	if err := setTeam("enabled", true); err != nil {
		t.Fatalf("org-level enable: %v", err)
	}
	check(true, "team enabled beats domain and org disabled")

	// Back to inherit: the domain decides again.
	if err := setTeam("inherit", true); err != nil {
		t.Fatalf("org-level inherit: %v", err)
	}
	check(false, "team inherit falls through to domain disabled")

	// An invalid value is a validation error, whoever sends it.
	if err := setTeam("yes", false); err == nil || errors.Is(err, ErrTeamAttachmentsRequireOrgPermission) {
		t.Fatalf("invalid value: err = %v, want a validation error", err)
	}
}
