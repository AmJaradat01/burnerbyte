package smtp

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type countingResolver struct {
	calls atomic.Int32
	fn    func(ctx context.Context, name string) ([]string, error)
}

func (c *countingResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	c.calls.Add(1)
	return c.fn(ctx, name)
}

func TestSPFCheckerCachesAndTimesOut(t *testing.T) {
	r := &countingResolver{fn: func(_ context.Context, name string) ([]string, error) {
		switch name {
		case "spf.test":
			return []string{"other", "v=spf1 ip4:1.2.3.4 -all"}, nil
		case "nospf.test":
			return []string{"google-site-verification=x"}, nil
		case "gone.test":
			return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
		}
		return nil, &net.DNSError{Err: "server misbehaving", IsTemporary: true}
	}}
	c := NewSPFChecker(r, time.Second, 100, time.Minute)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if rec, ok := c.Record(ctx, "SPF.test."); !ok || !strings.HasPrefix(rec, "v=spf1") {
			t.Fatalf("record = %q, %v", rec, ok)
		}
		if _, ok := c.Record(ctx, "nospf.test"); ok {
			t.Fatal("no SPF record expected")
		}
		if _, ok := c.Record(ctx, "gone.test"); ok {
			t.Fatal("NXDOMAIN has no record")
		}
		_, _ = c.Record(ctx, "flaky.test")
	}
	// spf/nospf/gone cached after the first call; the transient failure is not.
	if got := r.calls.Load(); got != 3+3 {
		t.Fatalf("resolver called %d times, want 6", got)
	}

	if _, ok := c.Record(ctx, "bad domain/with spaces"); ok || r.calls.Load() != 6 {
		t.Fatal("malformed domains must not be looked up")
	}

	slow := NewSPFChecker(&countingResolver{fn: func(ctx context.Context, _ string) ([]string, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}, 30*time.Millisecond, 10, time.Minute)
	start := time.Now()
	if _, ok := slow.Record(ctx, "slow.test"); ok {
		t.Fatal("timed-out lookup has no record")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatal("SPF lookup was not bounded by its timeout")
	}
}

func TestTTLLRUEvictionAndExpiry(t *testing.T) {
	c := newTTLLRU(2, time.Minute)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.put("a", "1")
	c.put("b", "2")
	_, _ = c.get("a") // a is now most recent
	c.put("c", "3")   // evicts b
	if _, ok := c.get("b"); ok {
		t.Fatal("least recently used entry should be evicted")
	}
	if v, ok := c.get("a"); !ok || v != "1" {
		t.Fatal("recently used entry should survive")
	}
	if c.len() != 2 {
		t.Fatalf("len = %d", c.len())
	}
	now = now.Add(2 * time.Minute)
	if _, ok := c.get("a"); ok {
		t.Fatal("expired entry must not be returned")
	}
}
