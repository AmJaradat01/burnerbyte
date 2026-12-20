package netguard

import (
	"net"
	"testing"
)

// Moved here from internal/webhook when the blocklist was factored out, and
// extended with the ranges the webhook-only copy had missed.
func TestIsBlocked(t *testing.T) {
	blocked := []string{
		"10.0.0.1", "10.255.255.255",
		"172.16.0.1", "172.31.255.255",
		"192.168.0.1", "192.168.255.255",
		"127.0.0.1", "169.254.1.1",
		"169.254.169.254", // cloud metadata
		"::1", "fc00::1", "fe80::1",
		"0.0.0.0", "::", // unspecified — connect() reaches localhost on Linux
		"100.64.0.1", "100.127.255.255", // RFC6598 carrier-grade NAT
		"192.0.0.1",                    // IETF protocol assignments
		"198.18.0.1", "198.19.255.255", // RFC2544 benchmarking
		"::ffff:10.0.0.1",        // IPv4-mapped IPv6 must be judged as IPv4
		"::ffff:169.254.169.254", // the metadata address, mapped
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("bad test IP %q", s)
		}
		if !IsBlocked(ip) {
			t.Errorf("expected %s to be blocked", s)
		}
	}

	allowed := []string{
		"8.8.8.8", "1.1.1.1",
		"172.15.255.255", // just below 172.16.0.0/12
		"172.32.0.1",     // just above 172.16.0.0/12
		"100.63.255.255", // just below 100.64.0.0/10
		"100.128.0.1",    // just above 100.64.0.0/10
		"198.17.255.255", // just below 198.18.0.0/15
		"198.20.0.1",     // just above 198.18.0.0/15
		"2606:4700:4700::1111",
	}
	for _, s := range allowed {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("bad test IP %q", s)
		}
		if IsBlocked(ip) {
			t.Errorf("expected %s to be allowed", s)
		}
	}

	if !IsBlocked(nil) {
		t.Error("a nil address must not be treated as reachable")
	}
}

func TestResolveSafeRejectsInternalLiterals(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "169.254.169.254", "10.1.2.3"} {
		if _, err := ResolveSafe(t.Context(), s); err == nil {
			t.Errorf("ResolveSafe(%q) allowed an internal address", s)
		}
	}
}

func TestResolveSafeAcceptsPublicLiteral(t *testing.T) {
	ips, err := ResolveSafe(t.Context(), "8.8.8.8")
	if err != nil {
		t.Fatalf("public literal rejected: %v", err)
	}
	if len(ips) != 1 || ips[0].String() != "8.8.8.8" {
		t.Errorf("got %v, want [8.8.8.8]", ips)
	}
}

// A literal is returned without a DNS lookup, so the address that gets dialed
// is always the one that was checked.
func TestResolveSafeDoesNotReResolveLiterals(t *testing.T) {
	ips, err := ResolveSafe(t.Context(), "203.0.113.5")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(ips) != 1 || !ips[0].Equal(net.ParseIP("203.0.113.5")) {
		t.Errorf("got %v, want the literal back unchanged", ips)
	}
}

// TestIsBlockedTable covers every reserved range the guard knows about, the
// boundaries on either side of the ranges most likely to be got wrong, and
// IPv6 transition forms that carry an internal IPv4 address.
func TestIsBlockedTable(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
		why     string
	}{
		// "this network" 0.0.0.0/8
		{"0.0.0.0", true, "unspecified"},
		{"0.1.2.3", true, "this-network /8"},
		{"0.255.255.255", true, "this-network /8 top"},
		{"1.0.0.1", false, "just above 0/8"},
		// CGNAT
		{"100.64.0.0", true, "CGNAT bottom"},
		{"100.127.255.255", true, "CGNAT top"},
		{"100.63.255.255", false, "below CGNAT"},
		{"100.128.0.0", false, "above CGNAT"},
		// IETF protocol assignments
		{"192.0.0.8", true, "192.0.0.0/24"},
		{"192.0.1.1", false, "just above 192.0.0.0/24"},
		// benchmarking
		{"198.18.0.0", true, "198.18/15 bottom"},
		{"198.19.255.255", true, "198.18/15 top"},
		// multicast / reserved / broadcast
		{"224.0.0.1", true, "multicast"},
		{"239.255.255.250", true, "SSDP multicast"},
		{"240.0.0.1", true, "reserved 240/4"},
		{"255.255.255.255", true, "limited broadcast"},
		{"223.255.255.255", false, "last unicast before multicast"},
		// IPv6 basics
		{"::", true, "v6 unspecified"},
		{"::1", true, "v6 loopback"},
		{"fc00::1", true, "ULA fc"},
		{"fd12:3456::1", true, "ULA fd"},
		{"fe80::1", true, "link-local"},
		{"febf::1", true, "link-local top"},
		{"fec0::1", true, "site-local"},
		{"ff02::1", true, "multicast all-nodes"},
		{"ff0e::1", true, "global multicast"},
		{"100::1", true, "discard-only"},
		// NAT64
		{"64:ff9b::a00:1", true, "NAT64 wkp -> 10.0.0.1"},
		{"64:ff9b::808:808", true, "NAT64 wkp is translator infrastructure"},
		{"64:ff9b:1::1", true, "NAT64 local-use"},
		// IPv4-mapped / compatible
		{"::ffff:127.0.0.1", true, "mapped loopback"},
		{"::ffff:100.64.0.1", true, "mapped CGNAT"},
		{"::ffff:8.8.8.8", false, "mapped public"},
		{"::7f00:1", true, "v4-compatible loopback"},
		{"::808:808", false, "v4-compatible public"},
		// 6to4 (2002:AABB:CCDD::)
		{"2002:7f00:1::1", true, "6to4 -> 127.0.0.1"},
		{"2002:a9fe:a9fe::", true, "6to4 -> 169.254.169.254"},
		{"2002:c0a8:101::1", true, "6to4 -> 192.168.1.1"},
		{"2002:808:808::1", false, "6to4 -> 8.8.8.8"},
		// Teredo: client address is the bitwise inverse of the last 32 bits.
		{"2001:0:4136:e378:8000:63bf:f5ff:fffe", true, "Teredo client 10.0.0.1"},
		{"2001:0:4136:e378:8000:63bf:80ff:fefe", true, "Teredo client 127.0.1.1"},
		{"2001:0:4136:e378:8000:63bf:f7f7:f7f7", false, "Teredo client 8.8.8.8"},
		{"2001:0:a00:1:8000:63bf:f7f7:f7f7", true, "Teredo server 10.0.0.1"},
		// public
		{"8.8.8.8", false, "public v4"},
		{"2606:4700:4700::1111", false, "public v6"},
		{"2a00:1450:4001::1", false, "public v6 (google)"},
	}
	for _, c := range cases {
		ip := net.ParseIP(c.ip)
		if ip == nil {
			t.Fatalf("bad test IP %q", c.ip)
		}
		if got := IsBlocked(ip); got != c.blocked {
			t.Errorf("IsBlocked(%s) = %v, want %v (%s)", c.ip, got, c.blocked, c.why)
		}
	}
}

func TestIsBlockedRejectsMalformedLength(t *testing.T) {
	if !IsBlocked(net.IP{1, 2, 3}) {
		t.Fatal("an address of impossible length must not be treated as reachable")
	}
}
