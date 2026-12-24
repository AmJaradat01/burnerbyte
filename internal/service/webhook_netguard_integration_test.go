package service

import (
	"context"
	"strings"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// security.webhook_allowed_cidrs: a webhook may point into an allowed range
// of internal space and nowhere else internal, and loopback stays refused.
func TestIntegration_WebhookURL_AllowedInternalRanges(t *testing.T) {
	pool := svcTestPool(t)
	ctx := context.Background()
	svc := NewWebhookService(postgres.NewWebhookRepo(pool))
	org := seedOrg2(t, pool)
	team := seedTeam(t, pool, org, false)
	u := newUser(t, pool)
	create := func(url string) (*domain.Webhook, error) {
		return svc.Create(ctx, team, u, domain.CreateWebhookInput{URL: url, Events: []string{"email.received"}})
	}

	// Without exceptions every internal target is refused.
	if _, err := create("https://10.20.0.5/hook"); err == nil || !strings.Contains(err.Error(), "private/internal") {
		t.Fatalf("private target without an exception: got %v", err)
	}

	g, err := netguard.NewGuard([]string{"10.20.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetNetGuard(g)
	w, err := create("https://10.20.0.5:8443/hook")
	if err != nil {
		t.Fatalf("allowed range: %v", err)
	}
	for _, url := range []string{"https://10.21.0.5/hook", "https://192.168.1.1/hook", "https://127.0.0.1/hook", "https://169.254.169.254/latest"} {
		if _, err := create(url); err == nil {
			t.Errorf("create %s: accepted", url)
		}
		if _, err := svc.Update(ctx, team, w.ID, domain.UpdateWebhookInput{URL: &url}); err == nil {
			t.Errorf("update to %s: accepted", url)
		}
	}
	other := "https://10.20.9.9/other"
	if got, err := svc.Update(ctx, team, w.ID, domain.UpdateWebhookInput{URL: &other}); err != nil || got.URL != other {
		t.Fatalf("update within the allowed range: %v, %v", got, err)
	}
}
