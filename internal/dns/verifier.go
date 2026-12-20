package dns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Resolver is the subset of *net.Resolver the verifier uses. It is an
// interface so tests (and the recheck worker's tests) can substitute a fake
// that returns canned answers or specific *net.DNSError values.
type Resolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// DefaultLookupTimeout bounds each individual lookup made through the
// package-level helpers. Without it a single unresponsive authoritative
// server could hold a request handler or the recheck worker for as long as
// the system resolver cares to wait.
const DefaultLookupTimeout = 5 * time.Second

// defaultResolver is used by the package-level Verify* helpers. It is a
// variable so tests can substitute a fake.
var defaultResolver Resolver = net.DefaultResolver

// Checker runs DNS verification lookups against a Resolver with a per-lookup
// timeout. The zero value uses net.DefaultResolver and DefaultLookupTimeout.
type Checker struct {
	Resolver Resolver
	Timeout  time.Duration
}

func (c Checker) resolver() Resolver {
	if c.Resolver != nil {
		return c.Resolver
	}
	return defaultResolver
}

func (c Checker) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	t := c.Timeout
	if t <= 0 {
		t = DefaultLookupTimeout
	}
	return context.WithTimeout(ctx, t)
}

// VerifyMX checks if the domain has an MX record pointing to the expected hostname.
func (c Checker) VerifyMX(ctx context.Context, domainName, expectedHost string) (bool, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	records, err := c.resolver().LookupMX(ctx, domainName)
	if err != nil {
		return false, fmt.Errorf("mx lookup: %w", err)
	}
	expectedHost = strings.TrimSuffix(expectedHost, ".")
	for _, mx := range records {
		host := strings.TrimSuffix(mx.Host, ".")
		if strings.EqualFold(host, expectedHost) {
			return true, nil
		}
	}
	return false, nil
}

// VerifyTXT checks if the domain has a TXT record containing the expected value.
func (c Checker) VerifyTXT(ctx context.Context, domainName, expectedValue string) (bool, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	records, err := c.resolver().LookupTXT(ctx, domainName)
	if err != nil {
		return false, fmt.Errorf("txt lookup: %w", err)
	}
	for _, txt := range records {
		if strings.Contains(txt, expectedValue) {
			return true, nil
		}
	}
	return false, nil
}

// VerifySPF checks if the domain has a TXT record starting with "v=spf1"
// that includes the expected hostname.
func (c Checker) VerifySPF(ctx context.Context, domainName, expectedHost string) (bool, error) {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	records, err := c.resolver().LookupTXT(ctx, domainName)
	if err != nil {
		return false, fmt.Errorf("spf lookup: %w", err)
	}
	for _, txt := range records {
		if strings.HasPrefix(txt, "v=spf1") && strings.Contains(txt, expectedHost) {
			return true, nil
		}
	}
	return false, nil
}

// VerifyMX checks MX through the default resolver with DefaultLookupTimeout.
func VerifyMX(domainName, expectedHost string) (bool, error) {
	return Checker{}.VerifyMX(context.Background(), domainName, expectedHost)
}

// VerifyTXT checks TXT through the default resolver with DefaultLookupTimeout.
func VerifyTXT(domainName, expectedValue string) (bool, error) {
	return Checker{}.VerifyTXT(context.Background(), domainName, expectedValue)
}

// VerifySPF checks SPF through the default resolver with DefaultLookupTimeout.
func VerifySPF(domainName, expectedHost string) (bool, error) {
	return Checker{}.VerifySPF(context.Background(), domainName, expectedHost)
}

// IsDefinitiveNegative reports whether a lookup error is an authoritative
// "this record does not exist" answer (NXDOMAIN, or NODATA, which Go reports
// the same way) rather than a failure to get an answer at all. The former
// means the domain's owner removed the record or the domain; the latter
// (timeout, SERVFAIL, network unreachable) says nothing about the record.
func IsDefinitiveNegative(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsNotFound && !dnsErr.IsTimeout && !dnsErr.IsTemporary
	}
	return false
}

// ResolveStatus returns the freshly looked-up result. A lookup error that is
// a definitive negative (NXDOMAIN / NODATA) means the record is gone and
// yields false. Any other error is transient — a timeout or SERVFAIL says
// nothing about the record — so the previous value is preserved, and a flaky
// resolver can never flip a verified record to unverified.
func ResolveStatus(prev, result bool, err error) bool {
	if err == nil {
		return result
	}
	if IsDefinitiveNegative(err) {
		return false
	}
	return prev
}

// NextStatus applies downgrade hysteresis on top of ResolveStatus for the
// background recheck. streak is the number of consecutive negative checks
// already recorded for this record; threshold is how many consecutive
// negatives are needed before a verified record is downgraded (values < 1
// are treated as 1, i.e. no hysteresis).
//
//   - transient error: status and streak are both left untouched;
//   - positive result: the record is verified and the streak resets;
//   - negative result (record missing / not matching / NXDOMAIN): the streak
//     grows, and a verified record is downgraded only once the streak reaches
//     the threshold. An unverified record simply stays unverified.
//
// Requiring more than one negative absorbs a single inconsistent answer from
// a secondary nameserver mid-propagation, which otherwise makes a domain
// flap between verified and unverified on consecutive runs.
func NextStatus(prev bool, streak int, result bool, err error, threshold int) (bool, int) {
	if threshold < 1 {
		threshold = 1
	}
	if err != nil && !IsDefinitiveNegative(err) {
		return prev, streak
	}
	if err == nil && result {
		return true, 0
	}
	streak++
	if !prev {
		return false, streak
	}
	if streak >= threshold {
		return false, streak
	}
	return true, streak
}

// GenerateVerificationRecord returns the TXT record value the user should add.
func GenerateVerificationRecord(domainID string) string {
	return fmt.Sprintf("burnerbyte-verify=%s", domainID)
}
