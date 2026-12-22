package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// INET columns cast with ::text keep their netmask ("127.0.0.1/32"), which the
// sessions page showed. Every read of a stored client address must give the
// bare address, for IPv4 and IPv6 alike.
func TestIntegration_StoredIPAddressesReadBackBare(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	cases := []string{"203.0.113.7", "127.0.0.1", "2001:db8::42"}

	t.Run("sessions", func(t *testing.T) {
		repo := NewSessionRepo(pool)
		userID := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, display_name) VALUES ($1,$2,'IP')`,
			userID, "ip-"+userID.String()[:8]+"@example.com"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, userID) })

		ids := map[uuid.UUID]string{}
		for _, ip := range cases {
			s := &domain.Session{ID: uuid.New(), UserID: userID, RefreshTokenHash: uuid.NewString(),
				TokenFamily: uuid.New(), IPAddress: &ip, ExpiresAt: time.Now().Add(time.Hour)}
			if err := repo.Create(ctx, s); err != nil {
				t.Fatal(err)
			}
			ids[s.ID] = ip
		}

		list, err := repo.ListByUser(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != len(cases) {
			t.Fatalf("listed %d sessions, want %d", len(list), len(cases))
		}
		for _, s := range list {
			if s.IPAddress == nil || *s.IPAddress != ids[s.ID] {
				t.Errorf("ListByUser ip = %v, want %q", ipOrNil(s.IPAddress), ids[s.ID])
			}
		}
		for id, want := range ids {
			s, err := repo.GetByIDForUser(ctx, userID, id)
			if err != nil {
				t.Fatal(err)
			}
			if s.IPAddress == nil || *s.IPAddress != want {
				t.Errorf("GetByIDForUser ip = %v, want %q", ipOrNil(s.IPAddress), want)
			}
		}
	})

	t.Run("audit", func(t *testing.T) {
		repo := NewAuditRepo(pool)
		orgID := seedOrg(t, pool)
		for _, ip := range cases {
			if err := repo.Create(ctx, &domain.AuditEntry{ID: uuid.New(), OrgID: orgID, Action: "user.login",
				ResourceType: "user", ResourceID: uuid.New(), IPAddress: &ip, Severity: "info", Category: "auth"}); err != nil {
				t.Fatal(err)
			}
		}
		entries, _, err := repo.List(ctx, orgID, domain.AuditFilter{}, 1, 20)
		if err != nil {
			t.Fatal(err)
		}
		all, err := repo.ListAll(ctx, orgID, domain.AuditFilter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range append(entries, all...) {
			if e.IPAddress == nil || !slices.Contains(cases, *e.IPAddress) {
				t.Errorf("audit ip = %v, want one of %v", ipOrNil(e.IPAddress), cases)
			}
		}
	})
}

func ipOrNil(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
