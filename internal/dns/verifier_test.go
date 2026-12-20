package dns

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// fakeResolver answers MX/TXT lookups from functions supplied by the test.
type fakeResolver struct {
	mx  func(string) ([]*net.MX, error)
	txt func(string) ([]string, error)
}

func (f fakeResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	if f.mx == nil {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return f.mx(name)
}

func (f fakeResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	if f.txt == nil {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return f.txt(name)
}

// withLookupTXT swaps the package resolver's TXT answers for the duration of a test.
func withLookupTXT(t *testing.T, fn func(string) ([]string, error)) {
	t.Helper()
	orig := defaultResolver
	defaultResolver = fakeResolver{txt: fn}
	t.Cleanup(func() { defaultResolver = orig })
}

// Feature: enhanced-domains, task 3.2 — unit tests for VerifySPF.

func TestVerifySPF_ValidRecordContainingHost(t *testing.T) {
	withLookupTXT(t, func(string) ([]string, error) {
		return []string{
			"some-other-txt=value",
			"v=spf1 include:mail.burnerbyte.com ~all",
		}, nil
	})

	ok, err := VerifySPF("example.com", "mail.burnerbyte.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected SPF to verify when an spf1 record includes the expected host")
	}
}

func TestVerifySPF_RecordWithoutExpectedHost(t *testing.T) {
	withLookupTXT(t, func(string) ([]string, error) {
		return []string{"v=spf1 include:_spf.google.com ~all"}, nil
	})

	ok, err := VerifySPF("example.com", "mail.burnerbyte.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Fatal("expected SPF not to verify when the spf1 record omits the expected host")
	}
}

func TestVerifySPF_NoSPFRecord(t *testing.T) {
	withLookupTXT(t, func(string) ([]string, error) {
		// TXT records exist, but none is an SPF record.
		return []string{"google-site-verification=abc", "mail.burnerbyte.com"}, nil
	})

	ok, err := VerifySPF("example.com", "mail.burnerbyte.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Fatal("expected SPF not to verify when no record begins with v=spf1")
	}
}

// ResolveStatus must adopt a successful lookup result but preserve the previous
// value when the lookup errored, so a transient DNS failure never downgrades a
// verified domain (the recheck worker and manual/bulk verify all rely on this).
func TestResolveStatus(t *testing.T) {
	boom := errors.New("dns: server misbehaving")
	cases := []struct {
		name         string
		prev, result bool
		err          error
		want         bool
	}{
		{"success adopts true", false, true, nil, true},
		{"success adopts false", true, false, nil, false},
		{"error preserves a verified record", true, false, boom, true},
		{"error preserves an unverified record", false, false, boom, false},
		{"error preserves even a would-be-true result", false, true, boom, false},
	}
	for _, c := range cases {
		if got := ResolveStatus(c.prev, c.result, c.err); got != c.want {
			t.Errorf("%s: ResolveStatus(prev=%v, result=%v, err=%v) = %v, want %v",
				c.name, c.prev, c.result, c.err, got, c.want)
		}
	}
}

func TestVerifySPF_LookupError(t *testing.T) {
	withLookupTXT(t, func(string) ([]string, error) {
		return nil, errors.New("dns timeout")
	})

	if _, err := VerifySPF("example.com", "mail.burnerbyte.com"); err == nil {
		t.Fatal("expected an error to propagate from the TXT lookup")
	}
}

var (
	errNXDOMAIN = &net.DNSError{Err: "no such host", Name: "gone.example", IsNotFound: true}
	errTimeout  = &net.DNSError{Err: "i/o timeout", Name: "slow.example", IsTimeout: true}
	errSERVFAIL = &net.DNSError{Err: "server misbehaving", Name: "broken.example", IsTemporary: true}
)

func TestIsDefinitiveNegative(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"nxdomain", errNXDOMAIN, true},
		{"wrapped nxdomain", errors.Join(errors.New("txt lookup"), errNXDOMAIN), true},
		{"timeout", errTimeout, false},
		{"servfail", errSERVFAIL, false},
		{"plain error", errors.New("boom"), false},
	}
	for _, c := range cases {
		if got := IsDefinitiveNegative(c.err); got != c.want {
			t.Errorf("%s: IsDefinitiveNegative = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestResolveStatusDowngradesOnNXDOMAIN(t *testing.T) {
	if ResolveStatus(true, false, errNXDOMAIN) {
		t.Fatal("NXDOMAIN is an authoritative negative and must downgrade a verified record")
	}
	if !ResolveStatus(true, false, errTimeout) {
		t.Fatal("a timeout must preserve a verified record")
	}
	if !ResolveStatus(true, false, errSERVFAIL) {
		t.Fatal("SERVFAIL must preserve a verified record")
	}
}

func TestNextStatusHysteresis(t *testing.T) {
	type step struct {
		result     bool
		err        error
		wantStatus bool
		wantStreak int
	}
	cases := []struct {
		name      string
		prev      bool
		streak    int
		threshold int
		steps     []step
	}{
		{"verified record needs two negatives", true, 0, 2, []step{
			{false, nil, true, 1},
			{false, nil, false, 2},
		}},
		{"nxdomain counts as a negative", true, 0, 2, []step{
			{false, errNXDOMAIN, true, 1},
			{false, errNXDOMAIN, false, 2},
		}},
		{"transient errors neither downgrade nor reset", true, 0, 2, []step{
			{false, nil, true, 1},
			{false, errTimeout, true, 1},
			{false, errSERVFAIL, true, 1},
			{false, nil, false, 2},
		}},
		{"a positive in between resets the streak", true, 0, 2, []step{
			{false, nil, true, 1},
			{true, nil, true, 0},
			{false, nil, true, 1},
		}},
		{"threshold of one downgrades immediately", true, 0, 1, []step{
			{false, nil, false, 1},
		}},
		{"zero threshold behaves like one", true, 0, 0, []step{
			{false, errNXDOMAIN, false, 1},
		}},
		{"unverified record upgrades on first positive", false, 3, 2, []step{
			{true, nil, true, 0},
		}},
		{"unverified record stays unverified on negatives", false, 0, 2, []step{
			{false, nil, false, 1},
			{false, errTimeout, false, 1},
		}},
	}
	for _, c := range cases {
		status, streak := c.prev, c.streak
		for i, s := range c.steps {
			status, streak = NextStatus(status, streak, s.result, s.err, c.threshold)
			if status != s.wantStatus || streak != s.wantStreak {
				t.Fatalf("%s step %d: got (%v,%d), want (%v,%d)", c.name, i, status, streak, s.wantStatus, s.wantStreak)
			}
		}
	}
}

func TestCheckerVerifyMX(t *testing.T) {
	c := Checker{Resolver: fakeResolver{mx: func(string) ([]*net.MX, error) {
		return []*net.MX{{Host: "other.example.", Pref: 5}, {Host: "MAIL.BurnerByte.com.", Pref: 10}}, nil
	}}}
	ok, err := c.VerifyMX(context.Background(), "example.com", "mail.burnerbyte.com")
	if err != nil || !ok {
		t.Fatalf("VerifyMX = %v, %v; want true, nil", ok, err)
	}
	ok, err = c.VerifyMX(context.Background(), "example.com", "mx.elsewhere.test")
	if err != nil || ok {
		t.Fatalf("VerifyMX for a non-matching host = %v, %v; want false, nil", ok, err)
	}
	_, err = Checker{Resolver: fakeResolver{}}.VerifyMX(context.Background(), "gone.example", "mail.burnerbyte.com")
	if !IsDefinitiveNegative(err) {
		t.Fatalf("an NXDOMAIN from the resolver must stay classifiable through the wrapper, got %v", err)
	}
}

// blockingResolver never answers until the context is done, so the checker's
// own timeout is the only thing that ends the lookup.
type blockingResolver struct{}

func (blockingResolver) LookupMX(ctx context.Context, _ string) ([]*net.MX, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (blockingResolver) LookupTXT(ctx context.Context, _ string) ([]string, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestCheckerTimeoutBoundsLookup(t *testing.T) {
	c := Checker{Resolver: blockingResolver{}, Timeout: 20 * time.Millisecond}
	_, err := c.VerifyTXT(context.Background(), "slow.example", "x")
	if err == nil {
		t.Fatal("expected the lookup to time out")
	}
	if IsDefinitiveNegative(err) {
		t.Fatal("a timeout must be classified as transient")
	}
}
