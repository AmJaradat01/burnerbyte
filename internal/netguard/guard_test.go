package netguard

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestNewGuardRejectsBadRanges(t *testing.T) {
	for _, tc := range []struct {
		cidr, want string
	}{
		{"not-a-range", "not an IP address"},
		{"10.0.0.0/33", "not an IP address"},
		{"127.0.0.0/8", "can never be allowed"},
		{"127.0.0.1", "can never be allowed"},
		{"0.0.0.0/0", "can never be allowed"}, // contains loopback
		{"169.254.169.254", "can never be allowed"},
		{"::1", "can never be allowed"},
		{"fe80::/64", "can never be allowed"},
		{"::/0", "can never be allowed"},
		{"2002::/16", "can never be allowed"}, // 6to4 tunnels to embedded IPv4
		{"224.0.0.0/8", "can never be allowed"},
		{"8.8.8.0/24", "not internal address space"},
	} {
		if _, err := NewGuard([]string{tc.cidr}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("NewGuard(%q) = %v, want an error containing %q", tc.cidr, err, tc.want)
		}
	}
}

func TestGuardBlocked(t *testing.T) {
	g, err := NewGuard([]string{" 10.20.0.0/16 ", "192.168.7.9", "fd00:1::/64", ""})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(g.Allowed(), ","); got != "10.20.0.0/16,192.168.7.9/32,fd00:1::/64" {
		t.Errorf("Allowed() = %s", got)
	}
	open := []string{"10.20.0.1", "10.20.255.254", "::ffff:10.20.3.4", "192.168.7.9", "fd00:1::5", "8.8.8.8"}
	for _, s := range open {
		if g.Blocked(net.ParseIP(s)) {
			t.Errorf("%s should be reachable", s)
		}
	}
	closed := []string{
		"10.21.0.1", "192.168.7.10", "fd00:2::1", "172.16.0.1",
		"127.0.0.1", "::1", "169.254.169.254", "0.0.0.0", "::",
		"2002:0a14:0001::", // 6to4 for 10.20.0.1: the relay decides where it goes
	}
	for _, s := range closed {
		if !g.Blocked(net.ParseIP(s)) {
			t.Errorf("%s should stay blocked", s)
		}
	}
	if !g.Blocked(nil) {
		t.Error("a nil address should be blocked")
	}

	// The nil and the empty Guard are the plain blocklist.
	var none *Guard
	empty, err := NewGuard(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"10.20.0.1", "127.0.0.1"} {
		if !none.Blocked(net.ParseIP(s)) || !empty.Blocked(net.ParseIP(s)) {
			t.Errorf("%s should be blocked without exceptions", s)
		}
	}
	if none.Blocked(net.ParseIP("8.8.8.8")) {
		t.Error("a public address should be reachable")
	}
}

func TestGuardResolveAndDial(t *testing.T) {
	g, err := NewGuard([]string{"10.20.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ips, err := g.ResolveSafe(ctx, "10.20.0.7"); err != nil || len(ips) != 1 || !ips[0].Equal(net.ParseIP("10.20.0.7")) {
		t.Errorf("ResolveSafe(10.20.0.7) = %v, %v", ips, err)
	}
	var blocked *ErrBlocked
	if _, err := g.ResolveSafe(ctx, "10.21.0.7"); !errors.As(err, &blocked) {
		t.Errorf("ResolveSafe(10.21.0.7) = %v, want ErrBlocked", err)
	}
	// "localhost" resolves to loopback, which no exception opens.
	if _, err := g.ResolveSafe(ctx, "localhost"); !errors.As(err, &blocked) {
		t.Errorf("ResolveSafe(localhost) = %v, want ErrBlocked", err)
	}

	// The dialer applies the same policy: a listener on loopback stays out
	// of reach even with an exception in place.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if _, err := g.DialContext(time.Second)(ctx, "tcp", ln.Addr().String()); !errors.As(err, &blocked) {
		t.Errorf("dial %s = %v, want ErrBlocked", ln.Addr(), err)
	}
}
