// Package netguard blocks outbound connections to internal address space.
//
// Validating a hostname and then handing that same hostname to a dialer
// resolves it twice, and an attacker who controls the DNS record can answer
// differently the second time — the classic time-of-check/time-of-use gap.
// The setup connectivity tests had exactly that shape; webhook.Dispatcher had
// already solved it by pinning the dial to a validated address. This package
// is that solution, factored out so every outbound path shares one blocklist
// and one dialer.
package netguard

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// blockedRanges are address ranges no user-supplied target may reach. Every
// entry is either internal by definition (private, loopback, link-local,
// unique-local), not routable on the public internet at all (reserved,
// benchmarking, multicast, broadcast), or a translation prefix whose target
// is decided by infrastructure we do not control (NAT64).
var blockedRanges = func() []*net.IPNet {
	cidrs := []string{
		// IPv4
		"0.0.0.0/8",          // "this network"; 0.0.0.0 reaches localhost on Linux
		"10.0.0.0/8",         // RFC1918
		"100.64.0.0/10",      // RFC6598 carrier-grade NAT
		"127.0.0.0/8",        // loopback
		"169.254.0.0/16",     // link-local, including the 169.254.169.254 metadata service
		"172.16.0.0/12",      // RFC1918
		"192.0.0.0/24",       // IETF protocol assignments
		"192.168.0.0/16",     // RFC1918
		"198.18.0.0/15",      // RFC2544 benchmarking
		"224.0.0.0/4",        // multicast
		"240.0.0.0/4",        // reserved, including 255.255.255.255 broadcast
		"255.255.255.255/32", // limited broadcast (also inside 240/4; listed for clarity)
		// IPv6
		"::/128",         // unspecified
		"::1/128",        // loopback
		"64:ff9b::/96",   // RFC6052 NAT64 well-known prefix
		"64:ff9b:1::/48", // RFC8215 local-use NAT64 prefix
		"100::/64",       // RFC6666 discard-only
		"fc00::/7",       // unique-local
		"fe80::/10",      // link-local
		"fec0::/10",      // deprecated site-local, still routed internally by some networks
		"ff00::/8",       // multicast
	}
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic("netguard: bad CIDR " + c)
		}
		nets = append(nets, n)
	}
	return nets
}()

var (
	sixToFour = mustCIDR("2002::/16") // RFC3056 6to4: IPv4 in bytes 2..5
	teredo    = mustCIDR("2001::/32") // RFC4380 Teredo: server in 4..7, client (inverted) in 12..15
	v4compat  = mustCIDR("::/96")     // deprecated IPv4-compatible IPv6 (::a.b.c.d)
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic("netguard: bad CIDR " + s)
	}
	return n
}

// IsBlocked reports whether an address is inside internal or otherwise
// non-public space. IPv6 forms that carry an IPv4 address (IPv4-mapped,
// IPv4-compatible, 6to4 and Teredo) are also judged by the address they
// embed, so "2002:7f00:1::" (6to4 for 127.0.0.1) cannot be used to smuggle a
// loopback target past a v4-only blocklist.
func IsBlocked(ip net.IP) bool {
	return isBlocked(ip, 0)
}

func isBlocked(ip net.IP, depth int) bool {
	if ip == nil || (len(ip) != net.IPv4len && len(ip) != net.IPv6len) {
		return true
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() || ip.IsPrivate() {
		return true
	}
	// Compare in the address's natural family so an IPv4-mapped IPv6 address
	// is measured against the IPv4 ranges.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, n := range blockedRanges {
		if n.Contains(ip) {
			return true
		}
	}
	if len(ip) == net.IPv6len && depth == 0 {
		for _, embedded := range embeddedIPv4(ip) {
			if isBlocked(embedded, depth+1) {
				return true
			}
		}
	}
	return false
}

// embeddedIPv4 extracts the IPv4 addresses an IPv6 transition address routes
// to. A 6to4 or Teredo address is delivered by a relay to the IPv4 host it
// encodes, so that host is what the connection actually reaches.
func embeddedIPv4(ip net.IP) []net.IP {
	switch {
	case sixToFour.Contains(ip):
		return []net.IP{net.IPv4(ip[2], ip[3], ip[4], ip[5])}
	case teredo.Contains(ip):
		return []net.IP{
			net.IPv4(ip[4], ip[5], ip[6], ip[7]),                         // Teredo server
			net.IPv4(ip[12]^0xff, ip[13]^0xff, ip[14]^0xff, ip[15]^0xff), // client, obfuscated
		}
	case v4compat.Contains(ip):
		return []net.IP{net.IPv4(ip[12], ip[13], ip[14], ip[15])}
	}
	return nil
}

// ErrBlocked is returned when a target resolves into internal address space.
type ErrBlocked struct {
	Host string
	IP   string
}

func (e *ErrBlocked) Error() string {
	if e.IP == "" {
		return fmt.Sprintf("%s resolves to a private or internal address", e.Host)
	}
	return fmt.Sprintf("%s resolves to %s, a private or internal address", e.Host, e.IP)
}

// ResolveSafe resolves a hostname and returns the addresses only if every one
// of them is outside internal space. Requiring all of them, not just the one
// we dial, means a record that mixes a public and a private answer is
// rejected rather than raced.
//
// An input that is already an IP literal is checked and returned as-is.
func ResolveSafe(ctx context.Context, host string) ([]net.IP, error) {
	return (*Guard)(nil).ResolveSafe(ctx, host)
}

// DialContext returns a dial function that resolves the target, rejects it if
// any answer is internal, and then connects to the validated address literal.
// Because the literal is what reaches the kernel, a second DNS answer cannot
// redirect the connection.
func DialContext(timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return (*Guard)(nil).DialContext(timeout)
}

// Dial connects to host:port through the same validation, for callers that
// are not driving an http.Transport.
func Dial(ctx context.Context, host string, port int, timeout time.Duration) (net.Conn, error) {
	ips, err := ResolveSafe(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: timeout}
	return dialer.DialContext(ctx, "tcp", net.JoinHostPort(ips[0].String(), fmt.Sprint(port)))
}

// Guard is the blocklist with an operator's exceptions: address ranges inside
// internal space that a deployment deliberately lets a target reach, such as
// a webhook receiver on the same private network. A nil Guard, or one built
// from no ranges, blocks exactly what IsBlocked blocks.
//
// Some space is never allowed, whatever the operator lists: loopback, the
// unspecified and "this network" addresses, link-local (which holds the
// cloud metadata service at 169.254.169.254), multicast and broadcast, and
// the IPv6 transition prefixes that tunnel to an embedded IPv4 address.
// NewGuard refuses a range that overlaps any of it.
type Guard struct {
	allowed []*net.IPNet
}

// neverAllowed is the space no exception may open.
var neverAllowed = func() []*net.IPNet {
	cidrs := []string{
		"0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "224.0.0.0/4", "240.0.0.0/4",
		"::/96", "::1/128", "64:ff9b::/96", "64:ff9b:1::/48",
		"2001::/32", "2002::/16", "fe80::/10", "ff00::/8",
	}
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		nets = append(nets, mustCIDR(c))
	}
	return nets
}()

// NewGuard builds a Guard that lets targets reach the given CIDR ranges.
// Each entry must be a CIDR ("10.20.0.0/16", "fd00:1::/64") or a single
// address, which is taken as a /32 or /128. A range outside internal space
// is pointless and refused, as is one that overlaps space that is never
// allowed.
func NewGuard(cidrs []string) (*Guard, error) {
	g := &Guard{}
	for _, raw := range cidrs {
		c := strings.TrimSpace(raw)
		if c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			ip := net.ParseIP(c)
			if ip == nil {
				return nil, fmt.Errorf("%q is not an IP address or CIDR range", c)
			}
			if ip.To4() != nil {
				c += "/32"
			} else {
				c += "/128"
			}
		}
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return nil, fmt.Errorf("%q is not an IP address or CIDR range", raw)
		}
		if v4 := n.IP.To4(); v4 != nil {
			n = &net.IPNet{IP: v4, Mask: n.Mask[len(n.Mask)-net.IPv4len:]}
		}
		for _, never := range neverAllowed {
			if overlaps(n, never) {
				return nil, fmt.Errorf("%s overlaps %s, which can never be allowed", n, never)
			}
		}
		if !IsBlocked(n.IP) {
			return nil, fmt.Errorf("%s is not internal address space, so it needs no exception", n)
		}
		g.allowed = append(g.allowed, n)
	}
	return g, nil
}

func overlaps(a, b *net.IPNet) bool {
	return a.Contains(b.IP) || b.Contains(a.IP)
}

// Allowed reports the ranges the Guard opens, for logging.
func (g *Guard) Allowed() []string {
	if g == nil {
		return nil
	}
	out := make([]string, len(g.allowed))
	for i, n := range g.allowed {
		out[i] = n.String()
	}
	return out
}

// Blocked reports whether a target may not reach ip.
func (g *Guard) Blocked(ip net.IP) bool {
	if !IsBlocked(ip) {
		return false
	}
	if g == nil || len(g.allowed) == 0 || ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, never := range neverAllowed {
		if never.Contains(ip) {
			return true
		}
	}
	for _, n := range g.allowed {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

// ResolveSafe is the package-level ResolveSafe with the Guard's exceptions.
func (g *Guard) ResolveSafe(ctx context.Context, host string) ([]net.IP, error) {
	if literal := net.ParseIP(host); literal != nil {
		if g.Blocked(literal) {
			return nil, &ErrBlocked{Host: host, IP: literal.String()}
		}
		return []net.IP{literal}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("cannot resolve %s", host)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no addresses for %s", host)
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if g.Blocked(a.IP) {
			return nil, &ErrBlocked{Host: host, IP: a.IP.String()}
		}
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// DialContext is the package-level DialContext with the Guard's exceptions.
func (g *Guard) DialContext(timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := g.ResolveSafe(ctx, host)
		if err != nil {
			return nil, err
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
	}
}
