package worker

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/dns"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

const dnsBatchSize = 100

// DefaultDNSDowngradeThreshold is the number of consecutive negative checks
// required before the background recheck downgrades a verified record.
const DefaultDNSDowngradeThreshold = 2

// dnsRecheckStore is the persistence the recheck needs; *postgres.DomainRepo
// implements it. An interface so the job can be tested without a database.
type dnsRecheckStore interface {
	ListDNSRecheckBatch(ctx context.Context, afterID uuid.UUID, limit int) ([]postgres.DNSRecheckState, error)
	UpdateDNSRecheck(ctx context.Context, s postgres.DNSRecheckState) error
}

// verificationHistoryRecorder appends a row to the verification history.
type verificationHistoryRecorder interface {
	Create(ctx context.Context, v *domain.VerificationHistory) error
}

// dnsVerifier is the lookup surface; dns.Checker implements it.
type dnsVerifier interface {
	VerifyMX(ctx context.Context, domainName, expectedHost string) (bool, error)
	VerifyTXT(ctx context.Context, domainName, expectedValue string) (bool, error)
	VerifySPF(ctx context.Context, domainName, expectedHost string) (bool, error)
}

type dnsRecheckOptions struct {
	threshold int
	verifier  dnsVerifier
}

// DNSRecheckOption customises DNSRecheckJob.
type DNSRecheckOption func(*dnsRecheckOptions)

// WithDNSDowngradeThreshold sets how many consecutive negative checks are
// needed before a verified record is downgraded (default 2).
func WithDNSDowngradeThreshold(n int) DNSRecheckOption {
	return func(o *dnsRecheckOptions) {
		if n > 0 {
			o.threshold = n
		}
	}
}

// WithDNSLookupTimeout bounds each MX/TXT lookup (default dns.DefaultLookupTimeout).
func WithDNSLookupTimeout(d time.Duration) DNSRecheckOption {
	return func(o *dnsRecheckOptions) {
		if c, ok := o.verifier.(dns.Checker); ok && d > 0 {
			c.Timeout = d
			o.verifier = c
		}
	}
}

// withDNSVerifier substitutes the lookup implementation (tests).
func withDNSVerifier(v dnsVerifier) DNSRecheckOption {
	return func(o *dnsRecheckOptions) { o.verifier = v }
}

// DNSRecheckJob periodically re-verifies every domain's MX, TXT and SPF
// records.
//
// Outcomes are classified, not just success/failure:
//   - a positive answer verifies the record and resets its negative streak;
//   - a negative answer (record absent or not matching, or NXDOMAIN/NODATA)
//     increments the streak, and a verified record is downgraded once the
//     streak reaches the threshold — so a removed record is eventually
//     noticed, but one inconsistent answer does not flap the domain;
//   - a transient failure (timeout, SERVFAIL, network error) changes
//     nothing, because it says nothing about the record.
func DNSRecheckJob(domainRepo *postgres.DomainRepo, verHistoryRepo *postgres.VerificationHistoryRepo, expectedMXHost string, opts ...DNSRecheckOption) func(ctx context.Context) error {
	var history verificationHistoryRecorder
	if verHistoryRepo != nil {
		history = verHistoryRepo
	}
	return dnsRecheck(domainRepo, history, expectedMXHost, opts...)
}

func dnsRecheck(store dnsRecheckStore, history verificationHistoryRecorder, expectedMXHost string, opts ...DNSRecheckOption) func(ctx context.Context) error {
	o := dnsRecheckOptions{threshold: DefaultDNSDowngradeThreshold, verifier: dns.Checker{}}
	for _, opt := range opts {
		opt(&o)
	}
	return func(ctx context.Context) error {
		checked := 0
		after := uuid.Nil
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			batch, err := store.ListDNSRecheckBatch(ctx, after, dnsBatchSize)
			if err != nil {
				return err
			}
			for _, d := range batch {
				recheckDomain(ctx, store, history, o, expectedMXHost, d)
				checked++
			}
			if len(batch) < dnsBatchSize {
				break
			}
			after = batch[len(batch)-1].ID
		}
		if checked > 0 {
			slog.Debug("dns recheck completed", "checked", checked)
		}
		return nil
	}
}

func recheckDomain(ctx context.Context, store dnsRecheckStore, history verificationHistoryRecorder, o dnsRecheckOptions, expectedMXHost string, d postgres.DNSRecheckState) {
	mx, mxErr := o.verifier.VerifyMX(ctx, d.DomainName, expectedMXHost)
	txt, txtErr := o.verifier.VerifyTXT(ctx, d.DomainName, dns.GenerateVerificationRecord(d.ID.String()))
	spf, spfErr := o.verifier.VerifySPF(ctx, d.DomainName, expectedMXHost)

	next := d
	next.MXVerified, next.MXNegative = dns.NextStatus(d.MXVerified, d.MXNegative, mx, mxErr, o.threshold)
	next.TXTVerified, next.TXTNegative = dns.NextStatus(d.TXTVerified, d.TXTNegative, txt, txtErr, o.threshold)
	next.SPFVerified, next.SPFNegative = dns.NextStatus(d.SPFVerified, d.SPFNegative, spf, spfErr, o.threshold)

	for _, e := range []struct {
		kind string
		err  error
	}{{"mx", mxErr}, {"txt", txtErr}, {"spf", spfErr}} {
		if e.err != nil && !dns.IsDefinitiveNegative(e.err) {
			slog.Debug("dns recheck: transient lookup failure, keeping status", "domain", d.DomainName, "record", e.kind, "error", e.err)
		}
	}

	if next == d {
		return
	}
	if err := store.UpdateDNSRecheck(ctx, next); err != nil {
		slog.Error("dns recheck update failed", "domain", d.DomainName, "error", err)
		return
	}

	statusChanged := next.MXVerified != d.MXVerified || next.TXTVerified != d.TXTVerified || next.SPFVerified != d.SPFVerified
	if !statusChanged {
		return
	}
	slog.Info("dns status changed", "domain", d.DomainName, "mx", next.MXVerified, "txt", next.TXTVerified, "spf", next.SPFVerified)

	if history == nil {
		return
	}
	var errParts []string
	if mxErr != nil {
		errParts = append(errParts, "mx: "+mxErr.Error())
	}
	if txtErr != nil {
		errParts = append(errParts, "txt: "+txtErr.Error())
	}
	if spfErr != nil {
		errParts = append(errParts, "spf: "+spfErr.Error())
	}
	var errDetails *string
	if len(errParts) > 0 {
		combined := strings.Join(errParts, "; ")
		errDetails = &combined
	}
	record := &domain.VerificationHistory{
		ID:            uuid.New(),
		DomainID:      d.ID,
		CheckedAt:     time.Now(),
		MXResult:      next.MXVerified,
		TXTResult:     next.TXTVerified,
		SPFResult:     next.SPFVerified,
		TriggerSource: "background",
		ErrorDetails:  errDetails,
	}
	if err := history.Create(ctx, record); err != nil {
		slog.Error("dns recheck history insert failed", "domain", d.DomainName, "error", err)
	}
}
