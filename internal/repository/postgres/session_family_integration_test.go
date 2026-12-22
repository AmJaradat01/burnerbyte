package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// Session-limit eviction used to fail on every call: PostgreSQL refuses
// FOR UPDATE in a query that also ranks with a window function, so the
// oldest sessions were never revoked and a user could exceed the limit.
func TestIntegration_SessionRepo_EvictionAndFamilyLiveness(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewSessionRepo(pool)

	userID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1,$2,'Evict')`,
		userID, "evict-"+userID.String()[:8]+"@example.com"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, userID) })

	families := make([]uuid.UUID, 3)
	for i := range families {
		families[i] = uuid.New()
		s := &domain.Session{ID: uuid.New(), UserID: userID, RefreshTokenHash: uuid.NewString(),
			TokenFamily: families[i], ExpiresAt: time.Now().Add(time.Hour)}
		if err := repo.Create(ctx, s); err != nil {
			t.Fatal(err)
		}
		// Oldest first: families[2] is the most recently used.
		if _, err := pool.Exec(ctx, `UPDATE sessions SET last_used_at = NOW() + make_interval(secs => $2) WHERE id = $1`, s.ID, i); err != nil {
			t.Fatal(err)
		}
	}

	revoked, err := repo.RevokeOldestExceedingFamilies(ctx, userID, 1)
	if err != nil {
		t.Fatalf("eviction failed: %v", err)
	}
	if len(revoked) != 2 {
		t.Fatalf("revoked %d families, want 2", len(revoked))
	}
	for i, f := range families {
		live, err := repo.FamilyActive(ctx, userID, f)
		if err != nil {
			t.Fatal(err)
		}
		if want := i == 2; live != want {
			t.Errorf("family %d live = %v, want %v", i, live, want)
		}
	}
	if live, _ := repo.FamilyActive(ctx, uuid.New(), families[2]); live {
		t.Error("a family must be checked against its own user")
	}
}
