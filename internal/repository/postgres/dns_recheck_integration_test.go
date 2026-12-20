package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// The recheck walks domains by keyset and persists the hysteresis counters
// alongside the flags; both must round-trip.
func TestIntegration_DNSRecheckState(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewDomainRepo(pool)
	orgID := seedOrg(t, pool)

	domainID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified, spf_verified) VALUES ($1,$2,$3,true,true,false)`,
		domainID, orgID, "dns-"+domainID.String()[:8]+".test"); err != nil {
		t.Fatalf("seed domain: %v", err)
	}

	var found *DNSRecheckState
	after := uuid.Nil
	for found == nil {
		batch, err := repo.ListDNSRecheckBatch(ctx, after, 500)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		for i := range batch {
			if batch[i].ID == domainID {
				found = &batch[i]
			}
		}
		if len(batch) < 500 {
			break
		}
		after = batch[len(batch)-1].ID
	}
	if found == nil {
		t.Fatal("seeded domain not returned by the keyset walk")
	}
	if !found.MXVerified || found.SPFVerified || found.MXNegative != 0 {
		t.Fatalf("unexpected initial state: %+v", *found)
	}

	found.MXNegative = 1
	found.TXTVerified = false
	found.TXTNegative = 2
	if err := repo.UpdateDNSRecheck(ctx, *found); err != nil {
		t.Fatalf("update: %v", err)
	}
	var mxNeg, txtNeg int
	var txt bool
	var checked bool
	if err := pool.QueryRow(ctx,
		`SELECT mx_negative_checks, txt_negative_checks, txt_verified, dns_last_checked_at IS NOT NULL FROM domains WHERE id=$1`,
		domainID).Scan(&mxNeg, &txtNeg, &txt, &checked); err != nil {
		t.Fatal(err)
	}
	if mxNeg != 1 || txtNeg != 2 || txt || !checked {
		t.Fatalf("round-trip mismatch: mxNeg=%d txtNeg=%d txt=%v checked=%v", mxNeg, txtNeg, txt, checked)
	}
}
