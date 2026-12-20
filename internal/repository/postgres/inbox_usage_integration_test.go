package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// InboxUsage backs the per-inbox count and byte limits enforced by the SMTP
// server; it must count only the given inbox and treat NULL sums as zero.
func TestIntegration_InboxUsage(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewEmailRepo(pool)

	f := seedAttachments(t, pool, 3)
	if _, err := pool.Exec(ctx, `UPDATE emails SET size_bytes = 100 WHERE inbox_id = $1`, f.inboxID); err != nil {
		t.Fatal(err)
	}
	count, size, err := repo.InboxUsage(ctx, f.inboxID)
	if err != nil {
		t.Fatal(err)
	}
	if count != 3 || size != 300 {
		t.Fatalf("usage = (%d, %d), want (3, 300)", count, size)
	}

	count, size, err = repo.InboxUsage(ctx, uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 || size != 0 {
		t.Fatalf("empty inbox usage = (%d, %d), want (0, 0)", count, size)
	}
}
