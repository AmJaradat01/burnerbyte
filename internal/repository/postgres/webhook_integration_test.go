package postgres

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// Concurrent failed deliveries must each be counted (the counters were
// previously written from a stale in-memory snapshot), and the webhook must
// be disabled exactly once, with a reason, when the streak hits the limit.
func TestIntegration_WebhookFailureAccounting(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	repo := NewWebhookRepo(pool)
	orgID := seedOrg(t, pool)

	userID := uuid.New()
	teamID := uuid.New()
	hookID := uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`, []any{userID, "wh-" + userID.String()[:8] + "@x.test"}},
		{`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`, []any{teamID, orgID, "t-" + teamID.String()[:8]}},
		{`INSERT INTO webhooks (id, team_id, created_by, url, secret, events, active) VALUES ($1,$2,$3,'https://example.test/h','s','["email.received"]',true)`, []any{hookID, teamID, userID}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	const n = 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	disabledCount := 0
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			disabled, _, err := repo.RecordDeliveryFailure(ctx, hookID, 500, 7, "auto-disabled: test")
			if err != nil {
				t.Errorf("record failure: %v", err)
				return
			}
			if disabled {
				mu.Lock()
				disabledCount++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	wh, err := repo.GetByID(ctx, hookID)
	if err != nil {
		t.Fatal(err)
	}
	if wh.FailureCount != n || wh.ConsecutiveFailures != n {
		t.Fatalf("lost updates: failure_count=%d consecutive=%d, want %d", wh.FailureCount, wh.ConsecutiveFailures, n)
	}
	if wh.Active || wh.DisabledReason == nil || *wh.DisabledReason != "auto-disabled: test" || wh.DisabledAt == nil {
		t.Fatalf("webhook not disabled with reason: active=%v reason=%v", wh.Active, wh.DisabledReason)
	}
	if disabledCount != 1 {
		t.Fatalf("disable reported %d times, want exactly once", disabledCount)
	}

	// Re-activating clears the auto-disable state.
	wh.Active = true
	if err := repo.Update(ctx, wh); err != nil {
		t.Fatal(err)
	}
	wh, _ = repo.GetByID(ctx, hookID)
	if !wh.Active || wh.ConsecutiveFailures != 0 || wh.DisabledReason != nil || wh.DisabledAt != nil {
		t.Fatalf("re-activation did not reset state: %+v", wh)
	}

	// Success resets the streak.
	if _, _, err := repo.RecordDeliveryFailure(ctx, hookID, 0, 7, "x"); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordDeliverySuccess(ctx, hookID, 200); err != nil {
		t.Fatal(err)
	}
	wh, _ = repo.GetByID(ctx, hookID)
	if wh.ConsecutiveFailures != 0 || wh.LastStatus == nil || *wh.LastStatus != 200 {
		t.Fatalf("success did not reset: %+v", wh)
	}
}
