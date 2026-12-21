package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/google/uuid"
)

// The General tab used to echo the whole settings object back. Once a system
// admin had set a quota (or a max_inbox_ttl above the platform maximum) every
// later save by an org admin was refused, although it did not change them.
func TestIntegration_UpdateSettings_EchoedQuotasAreNotAChange(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newOrgSvcDB(pool)
	svc.SetPlatformMaxInboxTTL(func() time.Duration { return 24 * time.Hour })
	org := seedOrg2(t, pool)

	// A system admin sets per-org quotas and a max TTL above the platform max.
	sysSet, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{
		MaxDomains: intp(50), MaxTeams: intp(7), MaxInboxesPerDomain: intp(9),
		MaxAttachmentSizeMB: intp(15), MaxInboxTTL: strp("72h"),
	}, true)
	if err != nil {
		t.Fatalf("system admin quota update: %v", err)
	}

	// The org admin's form resends everything and flips one policy.
	echo := sysSet.Settings
	enforce := true
	echo.EnforceSSO = &enforce
	got, err := svc.UpdateSettings(ctx, org, echo, false)
	if err != nil {
		t.Fatalf("org admin save with unchanged quotas refused: %v", err)
	}
	if got.Settings.EnforceSSO == nil || !*got.Settings.EnforceSSO {
		t.Fatal("enforce_sso not saved")
	}
	if *got.Settings.MaxDomains != 50 || *got.Settings.MaxInboxTTL != "72h" {
		t.Fatalf("quotas changed by an echo: %+v", got.Settings)
	}

	// Actually changing a quota still needs a system admin.
	changed := got.Settings
	changed.MaxDomains = intp(51)
	if _, err := svc.UpdateSettings(ctx, org, changed, false); !errors.Is(err, ErrQuotaSettingRequiresSystemAdmin) {
		t.Fatalf("org admin raising max_domains: got %v", err)
	}
	// So does adding a quota that was never set.
	other := seedOrg2(t, pool)
	if _, err := svc.UpdateSettings(ctx, other, domain.OrgSettings{MaxTeams: intp(3)}, false); !errors.Is(err, ErrQuotaSettingRequiresSystemAdmin) {
		t.Fatalf("org admin setting a new quota: got %v", err)
	}
	// And a new max TTL above the platform maximum.
	if _, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{MaxInboxTTL: strp("96h")}, false); err == nil {
		t.Fatal("org admin raised max_inbox_ttl above the platform maximum")
	}
}

// An empty TTL clears the org override so the platform default applies.
func TestIntegration_UpdateSettings_EmptyTTLClears(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newOrgSvcDB(pool)
	svc.SetPlatformMaxInboxTTL(func() time.Duration { return 24 * time.Hour })
	org := seedOrg2(t, pool)

	if _, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{
		MaxInboxTTL: strp("2h"), DefaultInboxTTL: strp("30m"),
		RenewalPolicy: strp("fixed"), RenewalTTL: strp("1h"),
	}, false); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
	// Clearing the fixed renewal TTL while the policy is still fixed is refused.
	if _, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{RenewalTTL: strp("")}, false); err == nil {
		t.Fatal("cleared renewal_ttl accepted while renewal_policy is fixed")
	}
	got, err := svc.UpdateSettings(ctx, org, domain.OrgSettings{
		MaxInboxTTL: strp(""), DefaultInboxTTL: strp("inherit"),
		RenewalPolicy: strp("original"), RenewalTTL: strp(""),
	}, false)
	if err != nil {
		t.Fatalf("clear TTLs: %v", err)
	}
	if got.Settings.MaxInboxTTL != nil || got.Settings.DefaultInboxTTL != nil || got.Settings.RenewalTTL != nil {
		t.Fatalf("TTL overrides not cleared: %+v", got.Settings)
	}
	reloaded, err := svc.GetSettings(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.MaxInboxTTL != nil || reloaded.DefaultInboxTTL != nil || reloaded.RenewalTTL != nil {
		t.Fatalf("cleared TTLs not persisted: %+v", reloaded)
	}
}

func TestIntegration_UpdateOrg_NameAndLogo(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := newOrgSvcDB(pool)
	org := seedOrg2(t, pool)

	for _, bad := range []string{"", "   "} {
		if _, err := svc.UpdateOrg(ctx, org, domain.UpdateOrgInput{Name: strp(bad)}); err == nil {
			t.Fatalf("empty name %q accepted", bad)
		}
	}
	if _, err := svc.UpdateOrg(ctx, org, domain.UpdateOrgInput{LogoURL: strp("http://cdn.example.com/a.png")}); err == nil {
		t.Fatal("http logo accepted")
	}
	// Org names are unique, so the name must not collide with earlier runs.
	name := "Acme Corp " + uuid.NewString()[:8]
	got, err := svc.UpdateOrg(ctx, org, domain.UpdateOrgInput{Name: strp("  " + name + " "), LogoURL: strp("https://cdn.example.com/a.png")})
	if err != nil {
		t.Fatalf("valid update: %v", err)
	}
	if got.Name != name || got.LogoURL == nil || *got.LogoURL != "https://cdn.example.com/a.png" {
		t.Fatalf("unexpected org: %+v", got)
	}
	// An empty logo removes it.
	got, err = svc.UpdateOrg(ctx, org, domain.UpdateOrgInput{LogoURL: strp("")})
	if err != nil || got.LogoURL == nil || *got.LogoURL != "" {
		t.Fatalf("clear logo: %v %+v", err, got)
	}
}
