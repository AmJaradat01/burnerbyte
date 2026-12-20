package worker

import (
	"context"
	"net"
	"sort"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/dns"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// fakeDNSStore is an in-memory dnsRecheckStore.
type fakeDNSStore struct {
	mu      sync.Mutex
	rows    map[uuid.UUID]postgres.DNSRecheckState
	updates int
}

func (s *fakeDNSStore) ListDNSRecheckBatch(_ context.Context, after uuid.UUID, limit int) ([]postgres.DNSRecheckState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []postgres.DNSRecheckState
	for _, r := range s.rows {
		all = append(all, r)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID.String() < all[j].ID.String() })
	var out []postgres.DNSRecheckState
	for _, r := range all {
		if r.ID.String() > after.String() && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *fakeDNSStore) UpdateDNSRecheck(_ context.Context, st postgres.DNSRecheckState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[st.ID] = st
	s.updates++
	return nil
}

type fakeHistory struct{ records []*domain.VerificationHistory }

func (h *fakeHistory) Create(_ context.Context, v *domain.VerificationHistory) error {
	h.records = append(h.records, v)
	return nil
}

// scriptedResolver answers every lookup with the current mode.
type scriptedResolver struct {
	mu   sync.Mutex
	mode string // "ok", "nxdomain", "timeout", "servfail", "wrong"
	id   uuid.UUID
}

func (r *scriptedResolver) set(mode string) { r.mu.Lock(); r.mode = mode; r.mu.Unlock() }

func (r *scriptedResolver) err(name string) error {
	switch r.mode {
	case "nxdomain":
		return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	case "timeout":
		return &net.DNSError{Err: "i/o timeout", Name: name, IsTimeout: true}
	case "servfail":
		return &net.DNSError{Err: "server misbehaving", Name: name, IsTemporary: true}
	}
	return nil
}

func (r *scriptedResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.err(name); err != nil {
		return nil, err
	}
	if r.mode == "wrong" {
		return []*net.MX{{Host: "mx.other.test."}}, nil
	}
	return []*net.MX{{Host: "mail.burnerbyte.test."}}, nil
}

func (r *scriptedResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.err(name); err != nil {
		return nil, err
	}
	if r.mode == "wrong" {
		return []string{"unrelated"}, nil
	}
	return []string{dns.GenerateVerificationRecord(r.id.String()), "v=spf1 include:mail.burnerbyte.test -all"}, nil
}

func TestDNSRecheckHysteresisAndClassification(t *testing.T) {
	id := uuid.New()
	store := &fakeDNSStore{rows: map[uuid.UUID]postgres.DNSRecheckState{
		id: {ID: id, DomainName: "example.test", MXVerified: true, TXTVerified: true, SPFVerified: true},
	}}
	hist := &fakeHistory{}
	res := &scriptedResolver{mode: "ok", id: id}
	job := dnsRecheck(store, hist, "mail.burnerbyte.test",
		withDNSVerifier(dns.Checker{Resolver: res}), WithDNSDowngradeThreshold(2))
	ctx := context.Background()

	run := func(mode string) postgres.DNSRecheckState {
		t.Helper()
		res.set(mode)
		if err := job(ctx); err != nil {
			t.Fatalf("job: %v", err)
		}
		return store.rows[id]
	}

	// Healthy domain: nothing to write.
	if s := run("ok"); !s.MXVerified || store.updates != 0 {
		t.Fatalf("healthy domain should not be rewritten: %+v updates=%d", s, store.updates)
	}

	// Transient failures never change anything.
	for _, m := range []string{"timeout", "servfail"} {
		if s := run(m); !s.MXVerified || !s.TXTVerified || !s.SPFVerified || s.MXNegative != 0 {
			t.Fatalf("%s must keep status and streak: %+v", m, s)
		}
	}
	if store.updates != 0 {
		t.Fatalf("transient failures wrote %d updates", store.updates)
	}

	// First NXDOMAIN: counted, not yet downgraded.
	s := run("nxdomain")
	if !s.MXVerified || s.MXNegative != 1 {
		t.Fatalf("first negative must only count: %+v", s)
	}
	if len(hist.records) != 0 {
		t.Fatal("no history entry until the status actually changes")
	}

	// A transient failure in between neither resets nor advances the streak.
	if s = run("timeout"); s.MXNegative != 1 || !s.MXVerified {
		t.Fatalf("timeout between negatives must be ignored: %+v", s)
	}

	// Second consecutive negative: downgrade, with a history entry.
	s = run("nxdomain")
	if s.MXVerified || s.TXTVerified || s.SPFVerified {
		t.Fatalf("second consecutive NXDOMAIN must downgrade: %+v", s)
	}
	if len(hist.records) != 1 || hist.records[0].MXResult {
		t.Fatalf("expected one downgrade history record, got %+v", hist.records)
	}

	// Recovery is immediate and resets the streak.
	s = run("ok")
	if !s.MXVerified || !s.TXTVerified || !s.SPFVerified || s.MXNegative != 0 {
		t.Fatalf("a positive answer must re-verify and reset: %+v", s)
	}

	// Records present but not matching are also definitive negatives.
	run("wrong")
	s = run("wrong")
	if s.MXVerified || s.TXTVerified || s.SPFVerified {
		t.Fatalf("non-matching records must downgrade after the threshold: %+v", s)
	}
}

func TestDNSRecheckPaginatesAllDomains(t *testing.T) {
	store := &fakeDNSStore{rows: map[uuid.UUID]postgres.DNSRecheckState{}}
	for i := 0; i < dnsBatchSize*2+7; i++ {
		id := uuid.New()
		store.rows[id] = postgres.DNSRecheckState{ID: id, DomainName: "d.test"}
	}
	res := &scriptedResolver{mode: "ok"}
	job := dnsRecheck(store, nil, "mail.burnerbyte.test", withDNSVerifier(dns.Checker{Resolver: res}))
	if err := job(context.Background()); err != nil {
		t.Fatal(err)
	}
	// MX and SPF become verified for every domain (TXT does not match the
	// resolver's fixed id), so every row must have been visited and written.
	if store.updates != len(store.rows) {
		t.Fatalf("visited %d of %d domains", store.updates, len(store.rows))
	}
	for _, r := range store.rows {
		if !r.MXVerified {
			t.Fatalf("domain %s was skipped", r.ID)
		}
	}
}
