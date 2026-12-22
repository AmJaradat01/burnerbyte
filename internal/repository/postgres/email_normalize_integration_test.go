package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// Addresses are stored and looked up in canonical form, and the
// case-insensitive unique index (migration 000054) rejects a second account
// for the same address in different case.
func TestIntegration_UserEmailNormalized(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewUserRepo(pool)

	tag := uuid.NewString()[:8]
	u := &domain.User{ID: uuid.New(), Email: "  Mixed.Case-" + tag + "@Example.COM ", DisplayName: "M"}
	if err := repo.Create(ctx, u); err != nil {
		t.Fatalf("create: %v", err)
	}
	want := "mixed.case-" + tag + "@example.com"
	if u.Email != want {
		t.Fatalf("stored email %q, want %q", u.Email, want)
	}

	got, err := repo.GetByEmail(ctx, "MIXED.CASE-"+tag+"@example.com")
	if err != nil || got.ID != u.ID {
		t.Fatalf("lookup by differently-cased address failed: %v", err)
	}

	dup := &domain.User{ID: uuid.New(), Email: "mixed.case-" + tag + "@EXAMPLE.com", DisplayName: "D"}
	if err := repo.Create(ctx, dup); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate address in different case: want ErrConflict, got %v", err)
	}

	// The unique index also catches a row written around the repository.
	_, err = pool.Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1, $2, 'raw')`,
		uuid.New(), "MIXED.CASE-"+tag+"@example.com")
	if err == nil {
		t.Fatal("case-insensitive unique index missing")
	}
}

func TestIntegration_PendingInviteLookupIgnoresCase(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewOrgRepo(pool)
	orgID := seedOrg(t, pool)

	tag := uuid.NewString()[:8]
	// A legacy row written before normalisation.
	if _, err := pool.Exec(ctx,
		`INSERT INTO invites (id, org_id, email, org_role, token_hash, expires_at)
		 VALUES ($1, $2, $3, 'member', $4, now() + interval '1 day')`,
		uuid.New(), orgID, "Invitee-"+tag+"@Corp.com", "hash-"+tag); err != nil {
		t.Fatalf("seed invite: %v", err)
	}
	if invs, err := repo.ListPendingInvitesByEmail(ctx, " invitee-"+tag+"@corp.COM"); err != nil || len(invs) != 1 {
		t.Fatalf("pending invite not found case-insensitively: %v (%d)", err, len(invs))
	}
	if ok, err := repo.HasPendingInvite(ctx, orgID, "INVITEE-"+tag+"@corp.com"); err != nil || !ok {
		t.Fatalf("HasPendingInvite = %v, %v", ok, err)
	}
}
