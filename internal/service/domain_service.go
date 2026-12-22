package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/config"
	dnspkg "github.com/amjaradat01/burnerbyte/internal/dns"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

var domainNameRe = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}$`)

type DomainService struct {
	accessHook

	db             TxBeginner
	domainRepo     *postgres.DomainRepo
	orgRepo        *postgres.OrgRepo
	inboxRepo      *postgres.InboxRepo
	redisInboxRepo RedisInboxDeleter
	verHistoryRepo *postgres.VerificationHistoryRepo
	cfg            *config.Config
}

// RedisInboxDeleter is the minimal interface for cleaning up Redis inbox keys.
type RedisInboxDeleter interface {
	Delete(ctx context.Context, fullAddress string) error
}

func NewDomainService(
	db TxBeginner,
	domainRepo *postgres.DomainRepo,
	orgRepo *postgres.OrgRepo,
	inboxRepo *postgres.InboxRepo,
	redisInboxRepo RedisInboxDeleter,
	verHistoryRepo *postgres.VerificationHistoryRepo,
	cfg *config.Config,
) *DomainService {
	return &DomainService{
		db:             db,
		domainRepo:     domainRepo,
		orgRepo:        orgRepo,
		inboxRepo:      inboxRepo,
		redisInboxRepo: redisInboxRepo,
		verHistoryRepo: verHistoryRepo,
		cfg:            cfg,
	}
}

// ComputeStatus returns the computed status string for a domain based on its verification state.
// SPF is informational only and does not affect the status.
func ComputeStatus(d *domain.Domain) string {
	if d.MXVerified && d.TXTVerified {
		return "verified"
	}
	if !d.MXVerified && !d.TXTVerified {
		if d.DNSLastCheckedAt == nil {
			return "pending_verification"
		}
		return "failed"
	}
	return "partially_verified"
}

// NormalizeDomainName trims and lowercases a domain name and checks that it
// is a well-formed public hostname: the rule every path that creates a domain
// (the domains endpoint and the setup wizard) applies.
func NormalizeDomainName(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", fmt.Errorf("domain_name is required")
	}
	if !domainNameRe.MatchString(name) {
		return "", fmt.Errorf("invalid domain name format")
	}
	// Block localhost and private hostnames
	if name == "localhost" || strings.HasSuffix(name, ".local") || strings.HasSuffix(name, ".internal") {
		return "", fmt.Errorf("cannot add private/internal domain")
	}
	return name, nil
}

func (s *DomainService) AddDomain(ctx context.Context, orgID uuid.UUID, input domain.CreateDomainInput) (*domain.Domain, error) {
	name, err := NormalizeDomainName(input.DomainName)
	if err != nil {
		return nil, err
	}
	input.DomainName = name

	// Validate description length
	if len(input.Description) > 1000 {
		return nil, fmt.Errorf("description must not exceed 1000 characters")
	}

	// Check org quota
	org, err := s.orgRepo.GetByID(ctx, orgID)
	if err != nil {
		return nil, err
	}

	maxDomains := s.cfg.RuntimeDefaults().MaxDomains
	if org.Settings.MaxDomains != nil {
		maxDomains = *org.Settings.MaxDomains
	}

	d := &domain.Domain{
		ID:          uuid.New(),
		OrgID:       orgID,
		DomainName:  input.DomainName,
		Description: input.Description,
	}

	var released *domain.Domain
	err = withTx(ctx, s.db, func(tx pgx.Tx) error {
		// Serialize per org (quota) and per name (claim), so the checks
		// below can't be raced.
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgDomains, orgID); err != nil {
			return err
		}
		if err := postgres.AdvisoryXactLockKey(ctx, tx, postgres.LockDomainName, name); err != nil {
			return err
		}
		domainRepoTx := s.domainRepo.WithTx(tx)
		count, err := domainRepoTx.CountByOrg(ctx, orgID)
		if err != nil {
			return err
		}
		if count >= maxDomains {
			return fmt.Errorf("domain limit reached (%d)", maxDomains)
		}

		// A name another org added but never proved ownership of (and never
		// used) only blocks the name for the squatting window; after that
		// it is released to whoever adds it. Verified names stay unique.
		existing, err := domainRepoTx.GetByName(ctx, name)
		if err != nil && !errors.Is(err, postgres.ErrNotFound) {
			return err
		}
		if existing != nil {
			if existing.OrgID == orgID || !s.releaseStaleClaim(ctx, domainRepoTx, existing) {
				return fmt.Errorf("domain already registered")
			}
			released = existing
		}

		if err := domainRepoTx.Create(ctx, d); err != nil {
			if errors.Is(err, postgres.ErrConflict) {
				return fmt.Errorf("domain already registered")
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if released != nil {
		slog.Info("released stale unverified domain claim",
			"domain", name, "previous_org_id", released.OrgID, "new_org_id", orgID)
	}

	d.Status = ComputeStatus(d)

	// Async auto-verify
	domainID, name := d.ID, d.DomainName
	bgtask.Go("domain-auto-verify", func(ctx context.Context) { s.autoVerify(ctx, domainID, name) })

	return d, nil
}

// unverifiedDomainTTL is how long an unproven domain claim blocks the name
// (0 = forever).
func (s *DomainService) unverifiedDomainTTL() time.Duration {
	if s.cfg == nil {
		return 0
	}
	return s.cfg.Workers.UnverifiedDomainTTL
}

// releaseStaleClaim deletes existing if it is a stale, unused, unverified
// claim and reports whether it did.
func (s *DomainService) releaseStaleClaim(ctx context.Context, repo *postgres.DomainRepo, existing *domain.Domain) bool {
	ttl := s.unverifiedDomainTTL()
	if ttl <= 0 || existing.TXTVerified {
		return false
	}
	ok, err := repo.ReleaseIfStaleUnverified(ctx, existing.ID, time.Now().Add(-ttl))
	if err != nil {
		slog.Error("release stale domain claim", "domain_id", existing.ID, "error", err)
		return false
	}
	return ok
}

func (s *DomainService) autoVerify(ctx context.Context, domainID uuid.UUID, domainName string) {
	expectedTXT := dnspkg.GenerateVerificationRecord(domainID.String())
	mx, mxErr := dnspkg.VerifyMX(domainName, s.cfg.SMTP.Hostname)
	txt, txtErr := dnspkg.VerifyTXT(domainName, expectedTXT)
	spf, spfErr := dnspkg.VerifySPF(domainName, s.cfg.SMTP.Hostname)

	if err := s.domainRepo.UpdateDNSStatus(ctx, domainID, mx, txt, spf); err != nil {
		slog.Error("auto-verify: failed to update DNS status", "domain_id", domainID, "error", err)
	}

	// Record verification history
	if s.verHistoryRepo != nil {
		var errDetails *string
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
		if len(errParts) > 0 {
			combined := strings.Join(errParts, "; ")
			errDetails = &combined
		}
		record := &domain.VerificationHistory{
			ID:            uuid.New(),
			DomainID:      domainID,
			CheckedAt:     time.Now(),
			MXResult:      mx,
			TXTResult:     txt,
			SPFResult:     spf,
			TriggerSource: "auto_create",
			ErrorDetails:  errDetails,
		}
		if err := s.verHistoryRepo.Create(ctx, record); err != nil {
			slog.Error("auto-verify: failed to record history", "domain_id", domainID, "error", err)
		}
	}
}

func (s *DomainService) GetDomain(ctx context.Context, orgID, id uuid.UUID) (*domain.Domain, error) {
	d, err := s.domainRepo.GetByIDEnriched(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.OrgID != orgID {
		return nil, notFound("domain not found")
	}
	d.VerificationRecord = dnspkg.GenerateVerificationRecord(d.ID.String())
	d.Status = ComputeStatus(d)
	return d, nil
}

func (s *DomainService) ListByOrg(ctx context.Context, orgID uuid.UUID, filter domain.DomainListFilter, page, perPage int) ([]domain.Domain, int, error) {
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)

	domains, total, err := s.domainRepo.ListByOrgFiltered(ctx, orgID, filter, page, perPage)
	if err != nil {
		return nil, 0, err
	}
	for i := range domains {
		domains[i].VerificationRecord = dnspkg.GenerateVerificationRecord(domains[i].ID.String())
		domains[i].Status = ComputeStatus(&domains[i])
	}
	return domains, total, nil
}

func (s *DomainService) UpdateDomain(ctx context.Context, orgID, id uuid.UUID, input domain.UpdateDomainInput) (*domain.Domain, error) {
	d, err := s.domainRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.OrgID != orgID {
		return nil, notFound("domain not found")
	}

	// Update description
	if input.Description != nil {
		if len(*input.Description) > 1000 {
			return nil, fmt.Errorf("description must not exceed 1000 characters")
		}
		d.Description = *input.Description
	}

	if input.Settings != nil {
		if input.Settings.AttachmentsEnabled != nil {
			v := *input.Settings.AttachmentsEnabled
			if v != "inherit" && v != "enabled" && v != "disabled" {
				return nil, fmt.Errorf("attachments_enabled must be inherit, enabled, or disabled")
			}
			d.Settings.AttachmentsEnabled = input.Settings.AttachmentsEnabled
		}

		if input.Settings.DefaultInboxTTL != nil {
			if _, err := time.ParseDuration(*input.Settings.DefaultInboxTTL); err != nil {
				return nil, fmt.Errorf("invalid default_inbox_ttl duration")
			}
			d.Settings.DefaultInboxTTL = input.Settings.DefaultInboxTTL
		}

		if input.Settings.MaxInboxTTL != nil {
			if _, err := time.ParseDuration(*input.Settings.MaxInboxTTL); err != nil {
				return nil, fmt.Errorf("invalid max_inbox_ttl duration")
			}
			d.Settings.MaxInboxTTL = input.Settings.MaxInboxTTL
		}

		if input.Settings.MaxInboxesPerDomain != nil {
			if *input.Settings.MaxInboxesPerDomain <= 0 {
				return nil, fmt.Errorf("max_inboxes_per_domain must be a positive integer")
			}
			d.Settings.MaxInboxesPerDomain = input.Settings.MaxInboxesPerDomain
		}

		// Validate default TTL does not exceed max TTL
		if d.Settings.DefaultInboxTTL != nil && d.Settings.MaxInboxTTL != nil {
			defaultTTL, _ := time.ParseDuration(*d.Settings.DefaultInboxTTL)
			maxTTL, _ := time.ParseDuration(*d.Settings.MaxInboxTTL)
			if defaultTTL > maxTTL {
				return nil, fmt.Errorf("default_inbox_ttl exceeds max_inbox_ttl")
			}
		}
	}

	if err := s.domainRepo.Update(ctx, d); err != nil {
		return nil, err
	}
	d.Status = ComputeStatus(d)
	return d, nil
}

func (s *DomainService) DeleteDomain(ctx context.Context, orgID, id uuid.UUID) error {
	d, err := s.domainRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if d.OrgID != orgID {
		return notFound("domain not found")
	}

	if err := s.deleteDomainAndKeys(ctx, id); err != nil {
		return err
	}
	// Inbox streams on the domain lose their inbox.
	s.accessChanged(ctx, auth.AccessChange{OrgID: orgID})
	return nil
}

// deleteDomainAndKeys deletes the domain, and with it every inbox on it, and
// then drops those inboxes' SMTP routing keys.
//
// The domain row is locked and the addresses collected in the deleting
// transaction, and the keys dropped only after it commits. An inbox create
// on the domain holds a lock on that row until it commits, routing key
// written (InboxRepo.LockForInboxCreate), so it either finishes first and
// its address is collected here, or fails once the domain is gone. Before,
// the keys were dropped first, outside any transaction: an inbox created in
// between kept its key after the domain was deleted, and a failed delete
// left live inboxes without keys.
func (s *DomainService) deleteDomainAndKeys(ctx context.Context, id uuid.UUID) error {
	if s.db == nil || s.inboxRepo == nil {
		return s.domainRepo.Delete(ctx, id)
	}
	// Under the global lock order (see scope_locking.go): the access lock
	// of every user with rows on the domain (inbox creators, who assigned
	// it, ...), then the domain, its assignments and inboxes.
	var addresses []string
	err := withScopeRetry(func() error {
		return withTx(ctx, s.db, func(tx pgx.Tx) error {
			if err := lockScope(ctx, tx, postgres.RowScope{DomainIDs: []uuid.UUID{id}}, nil); err != nil {
				if errors.Is(err, postgres.ErrNotFound) {
					return notFound("domain not found")
				}
				return err
			}
			var err error
			if addresses, err = s.inboxRepo.WithTx(tx).LockDomainInboxAddresses(ctx, id); err != nil {
				return err
			}
			return s.domainRepo.WithTx(tx).Delete(ctx, id)
		})
	})
	if err != nil {
		return err
	}
	if s.redisInboxRepo != nil {
		for _, addr := range addresses {
			if err := s.redisInboxRepo.Delete(ctx, addr); err != nil {
				slog.Error("redis: failed to delete inbox address key", "address", addr, "error", err)
			}
		}
	}
	return nil
}

func (s *DomainService) TriggerVerify(ctx context.Context, orgID, id uuid.UUID) (*domain.Domain, error) {
	d, err := s.domainRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.OrgID != orgID {
		return nil, notFound("domain not found")
	}

	expectedTXT := dnspkg.GenerateVerificationRecord(d.ID.String())
	mx, mxErr := dnspkg.VerifyMX(d.DomainName, s.cfg.SMTP.Hostname)
	txt, txtErr := dnspkg.VerifyTXT(d.DomainName, expectedTXT)
	spf, spfErr := dnspkg.VerifySPF(d.DomainName, s.cfg.SMTP.Hostname)
	// A failed lookup (transient DNS/network error) must not downgrade a
	// previously-verified record; preserve the last known status on error.
	mx = dnspkg.ResolveStatus(d.MXVerified, mx, mxErr)
	txt = dnspkg.ResolveStatus(d.TXTVerified, txt, txtErr)
	spf = dnspkg.ResolveStatus(d.SPFVerified, spf, spfErr)

	if err := s.domainRepo.UpdateDNSStatus(ctx, id, mx, txt, spf); err != nil {
		return nil, err
	}

	d.MXVerified = mx
	d.TXTVerified = txt
	d.SPFVerified = spf
	now := time.Now()
	d.DNSLastCheckedAt = &now
	d.Status = ComputeStatus(d)

	// Record verification history
	if s.verHistoryRepo != nil {
		var errDetails *string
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
		if len(errParts) > 0 {
			combined := strings.Join(errParts, "; ")
			errDetails = &combined
		}
		record := &domain.VerificationHistory{
			ID:            uuid.New(),
			DomainID:      id,
			CheckedAt:     now,
			MXResult:      mx,
			TXTResult:     txt,
			SPFResult:     spf,
			TriggerSource: "manual",
			ErrorDetails:  errDetails,
		}
		if err := s.verHistoryRepo.Create(ctx, record); err != nil {
			slog.Error("trigger-verify: failed to record history", "domain_id", id, "error", err)
		}
	}

	return d, nil
}

func (s *DomainService) BulkVerify(ctx context.Context, orgID uuid.UUID, domainIDs []uuid.UUID) (*domain.BulkVerifyResult, error) {
	if len(domainIDs) > 50 {
		return nil, fmt.Errorf("bulk operation limited to 50 domain IDs")
	}

	result := &domain.BulkVerifyResult{}

	for _, did := range domainIDs {
		d, err := s.domainRepo.GetByID(ctx, did)
		if err != nil {
			result.Failed = append(result.Failed, domain.BulkFailItem{DomainID: did, Reason: "domain not found"})
			continue
		}
		if d.OrgID != orgID {
			result.Failed = append(result.Failed, domain.BulkFailItem{DomainID: did, Reason: "domain not found"})
			continue
		}

		expectedTXT := dnspkg.GenerateVerificationRecord(d.ID.String())
		mx, mxErr := dnspkg.VerifyMX(d.DomainName, s.cfg.SMTP.Hostname)
		txt, txtErr := dnspkg.VerifyTXT(d.DomainName, expectedTXT)
		spf, spfErr := dnspkg.VerifySPF(d.DomainName, s.cfg.SMTP.Hostname)
		// Preserve last-known status on a lookup error (transient failures must
		// not downgrade a verified domain).
		mx = dnspkg.ResolveStatus(d.MXVerified, mx, mxErr)
		txt = dnspkg.ResolveStatus(d.TXTVerified, txt, txtErr)
		spf = dnspkg.ResolveStatus(d.SPFVerified, spf, spfErr)

		if err := s.domainRepo.UpdateDNSStatus(ctx, did, mx, txt, spf); err != nil {
			result.Failed = append(result.Failed, domain.BulkFailItem{DomainID: did, Reason: "failed to update DNS status"})
			continue
		}

		d.MXVerified = mx
		d.TXTVerified = txt
		d.SPFVerified = spf
		now := time.Now()
		d.DNSLastCheckedAt = &now
		status := ComputeStatus(d)

		// Record verification history
		if s.verHistoryRepo != nil {
			var errDetails *string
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
			if len(errParts) > 0 {
				combined := strings.Join(errParts, "; ")
				errDetails = &combined
			}
			record := &domain.VerificationHistory{
				ID:            uuid.New(),
				DomainID:      did,
				CheckedAt:     now,
				MXResult:      mx,
				TXTResult:     txt,
				SPFResult:     spf,
				TriggerSource: "manual",
				ErrorDetails:  errDetails,
			}
			_ = s.verHistoryRepo.Create(ctx, record)
		}

		result.Results = append(result.Results, domain.BulkVerifyItem{
			DomainID:    did,
			DomainName:  d.DomainName,
			MXVerified:  mx,
			TXTVerified: txt,
			SPFVerified: spf,
			Status:      status,
		})
	}

	return result, nil
}

func (s *DomainService) BulkDelete(ctx context.Context, orgID uuid.UUID, domainIDs []uuid.UUID, force bool) (*domain.BulkDeleteResult, error) {
	if len(domainIDs) > 50 {
		return nil, fmt.Errorf("bulk operation limited to 50 domain IDs")
	}

	result := &domain.BulkDeleteResult{}

	for _, did := range domainIDs {
		d, err := s.domainRepo.GetByID(ctx, did)
		if err != nil {
			result.Failed = append(result.Failed, domain.BulkFailItem{DomainID: did, Reason: "domain not found"})
			continue
		}
		if d.OrgID != orgID {
			result.Failed = append(result.Failed, domain.BulkFailItem{DomainID: did, Reason: "domain not found"})
			continue
		}

		// Check active inboxes
		if !force {
			activeCount, err := s.inboxRepo.CountActiveByDomain(ctx, did)
			if err == nil && activeCount > 0 {
				result.Skipped = append(result.Skipped, domain.BulkFailItem{DomainID: did, Reason: fmt.Sprintf("domain has %d active inboxes", activeCount)})
				continue
			}
		}

		if err := s.deleteDomainAndKeys(ctx, did); err != nil {
			result.Failed = append(result.Failed, domain.BulkFailItem{DomainID: did, Reason: "failed to delete"})
			continue
		}
		result.DeletedCount++
	}
	if result.DeletedCount > 0 {
		s.accessChanged(ctx, auth.AccessChange{OrgID: orgID})
	}

	return result, nil
}

func (s *DomainService) TransferDomain(ctx context.Context, orgID, domainID, targetOrgID uuid.UUID) (*domain.TransferResult, error) {
	// Verify domain exists and belongs to source org
	d, err := s.domainRepo.GetByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if d.OrgID != orgID {
		return nil, notFound("domain not found")
	}

	if targetOrgID == orgID {
		return nil, fmt.Errorf("domain already belongs to this organization")
	}

	// Verify target org exists
	targetOrg, err := s.orgRepo.GetByID(ctx, targetOrgID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("target organization not found")
		}
		return nil, err
	}
	maxDomains := s.cfg.RuntimeDefaults().MaxDomains
	if targetOrg.Settings.MaxDomains != nil {
		maxDomains = *targetOrg.Settings.MaxDomains
	}

	// Expire the domain's inboxes before their assignments go away (the
	// assignment FK cascades), then move the domain — all in one
	// transaction. Redis keys are dropped once it commits.
	//
	// Note: inboxes.domain_assignment_id is ON DELETE CASCADE, so removing
	// the assignments also removes the (already expired) inbox rows.
	var addresses []string
	var removedAssignments int
	// Lock order (see scope_locking.go): the target's domain-limit guard,
	// the access lock of every user with rows on the domain, the domain's
	// inbox-quota lock, then the domain, its assignments and inboxes.
	err = withScopeRetry(func() error {
		addresses, removedAssignments = nil, 0
		return withTx(ctx, s.db, func(tx pgx.Tx) error {
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgDomains, targetOrgID); err != nil {
				return err
			}
			if err := lockScope(ctx, tx, postgres.RowScope{DomainIDs: []uuid.UUID{domainID}}, func() error {
				return postgres.AdvisoryXactLock(ctx, tx, postgres.LockInboxQuotaDomain, domainID)
			}); err != nil {
				if errors.Is(err, postgres.ErrNotFound) {
					return notFound("domain not found")
				}
				return err
			}
			domainRepoTx := s.domainRepo.WithTx(tx)
			targetCount, err := domainRepoTx.CountByOrg(ctx, targetOrgID)
			if err != nil {
				return err
			}
			if targetCount >= maxDomains {
				return fmt.Errorf("target organization domain limit reached (%d)", maxDomains)
			}
			if s.inboxRepo != nil {
				addresses, err = s.inboxRepo.WithTx(tx).ExpireByDomain(ctx, domainID)
				if err != nil {
					return fmt.Errorf("expire inboxes: %w", err)
				}
			}
			removedAssignments, err = domainRepoTx.DeleteAssignmentsByDomain(ctx, domainID)
			if err != nil {
				return fmt.Errorf("remove assignments: %w", err)
			}
			if err := domainRepoTx.UpdateOrgID(ctx, domainID, targetOrgID); err != nil {
				return fmt.Errorf("transfer domain: %w", err)
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	// The domain's inboxes were expired in the source org.
	s.accessChanged(ctx, auth.AccessChange{OrgID: d.OrgID})
	if s.redisInboxRepo != nil {
		for _, addr := range addresses {
			if err := s.redisInboxRepo.Delete(ctx, addr); err != nil {
				slog.Error("redis: failed to delete inbox address key", "address", addr, "error", err)
			}
		}
	}

	d.OrgID = targetOrgID
	d.Status = ComputeStatus(d)
	d.VerificationRecord = dnspkg.GenerateVerificationRecord(d.ID.String())

	return &domain.TransferResult{
		Domain:                  d,
		RemovedAssignmentsCount: removedAssignments,
		DeactivatedInboxesCount: len(addresses),
	}, nil
}

func (s *DomainService) GetVerificationHistory(ctx context.Context, orgID, domainID uuid.UUID, page, perPage int) ([]domain.VerificationHistory, int, error) {
	// Verify domain belongs to org
	d, err := s.domainRepo.GetByID(ctx, domainID)
	if err != nil {
		return nil, 0, err
	}
	if d.OrgID != orgID {
		return nil, 0, notFound("domain not found")
	}

	return s.verHistoryRepo.ListByDomain(ctx, domainID, page, perPage)
}
