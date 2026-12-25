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
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/pkg/randaddr"
)

// RedisInboxStore is the SMTP routing-key store for inbox addresses.
type RedisInboxStore interface {
	Set(ctx context.Context, fullAddress, inboxID string, ttl time.Duration) error
	Delete(ctx context.Context, fullAddress string) error
}

// inboxKeyWriteTimeout bounds the routing-key write CreateInbox makes while
// it holds the domain's inbox-creation lock; inboxKeyRollbackTimeout bounds
// taking the key back after a create that did not commit. A healthy Redis
// answers in well under a millisecond.
var (
	inboxKeyWriteTimeout    = 250 * time.Millisecond
	inboxKeyRollbackTimeout = 2 * time.Second
)

// inboxCreateBeforeCommit, when set (tests only), runs inside CreateInbox's
// transaction after the inbox row and its routing key are written and before
// the commit, so tests can interleave a concurrent deletion there.
var inboxCreateBeforeCommit func(ctx context.Context, inbox *domain.Inbox)

// maxActiveInboxesPerUser caps the active inboxes of one ordinary user.
const maxActiveInboxesPerUser = 50

// defaultDemoMaxInboxes bounds the shared demo user's active inboxes when
// demo.max_inboxes is unset.
const defaultDemoMaxInboxes = 200

type InboxService struct {
	accessHook

	db             TxBeginner
	inboxRepo      *postgres.InboxRepo
	redisInboxRepo RedisInboxStore
	assignmentRepo *postgres.DomainAssignmentRepo
	domainRepo     *postgres.DomainRepo
	orgRepo        *postgres.OrgRepo
	teamRepo       *postgres.TeamRepo
	counterRepo    *postgres.CounterRepo
	cfg            *config.Config
	perms          TeamPermissionChecker
}

// SetTeamPermissionChecker installs the RBAC check the flat /inboxes routes
// run against the caller's team role. Without one, every operation that
// needs a team permission is refused.
func (s *InboxService) SetTeamPermissionChecker(p TeamPermissionChecker) { s.perms = p }

func NewInboxService(
	db TxBeginner,
	inboxRepo *postgres.InboxRepo,
	redisInboxRepo RedisInboxStore,
	assignmentRepo *postgres.DomainAssignmentRepo,
	domainRepo *postgres.DomainRepo,
	orgRepo *postgres.OrgRepo,
	teamRepo *postgres.TeamRepo,
	counterRepo *postgres.CounterRepo,
	cfg *config.Config,
) *InboxService {
	return &InboxService{
		db: db, inboxRepo: inboxRepo, redisInboxRepo: redisInboxRepo,
		assignmentRepo: assignmentRepo, domainRepo: domainRepo,
		orgRepo: orgRepo, teamRepo: teamRepo, counterRepo: counterRepo, cfg: cfg,
	}
}

var aliasRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}[a-z0-9]$`)

// randomLocalPartAttempts bounds how many random local parts are drawn before
// giving up because every one was reserved. With 36^8 possible values and a
// handful of reserved words a second draw is already vanishingly rare.
const randomLocalPartAttempts = 8

// generateLocalPart draws a random local part. A variable so tests can make
// it collide with a reserved one.
var generateLocalPart = func() (string, error) { return randaddr.Generate(8) }

// isReservedAlias reports whether local is one of the reserved local parts.
// Addresses are case-insensitive (smtpd lowercases every recipient) and the
// product does not fold plus-addressing or dots, so an exact case-insensitive
// match covers every spelling that reaches the same mailbox.
func isReservedAlias(local string, reserved []string) bool {
	local = strings.ToLower(strings.TrimSpace(local))
	for _, r := range reserved {
		if r = strings.ToLower(strings.TrimSpace(r)); r != "" && r == local {
			return true
		}
	}
	return false
}

// errReservedAlias names the refused alias and why. It is a 400.
func errReservedAlias(alias string) error {
	return fmt.Errorf("alias %q is reserved: administrative addresses such as postmaster, hostmaster, webmaster, admin and abuse cannot be used for inboxes", alias)
}

// inboxLocalPart returns the local part for a new inbox: the requested alias,
// normalised to lower case and validated, or a random one. Neither may be a
// reserved local part (defaults.reserved_inbox_aliases). There is no
// override, for system admins either: whoever reads admin@ or postmaster@ of
// a domain can get certificates issued for it, so handing those out is an
// operator decision made in the configuration.
func inboxLocalPart(customAlias *string, reserved []string) (string, error) {
	if customAlias != nil && strings.TrimSpace(*customAlias) != "" {
		alias := strings.ToLower(strings.TrimSpace(*customAlias))
		if !aliasRe.MatchString(alias) {
			return "", fmt.Errorf("invalid alias: must be 2-64 alphanumeric lowercase chars")
		}
		if isReservedAlias(alias, reserved) {
			return "", errReservedAlias(alias)
		}
		return alias, nil
	}
	for range randomLocalPartAttempts {
		address, err := generateLocalPart()
		if err != nil {
			return "", err
		}
		if !isReservedAlias(address, reserved) {
			return address, nil
		}
	}
	return "", errors.New("could not generate an inbox address: every generated address was reserved")
}

// demoUser reports whether userID is the configured public-demo user, and the
// demo inbox cap. The demo user is shared by every anonymous visitor, so it is
// exempt from the per-user cap and instead bounded by evicting its oldest
// inboxes.
func (s *InboxService) demoUser(userID uuid.UUID) (bool, int) {
	if s.cfg == nil || s.cfg.Demo.UserID == "" {
		return false, 0
	}
	id, err := uuid.Parse(s.cfg.Demo.UserID)
	if err != nil || id != userID {
		return false, 0
	}
	limit := s.cfg.Demo.MaxInboxes
	if limit <= 0 {
		limit = defaultDemoMaxInboxes
	}
	return true, limit
}

func (s *InboxService) CreateInbox(ctx context.Context, teamID, domainID, userID uuid.UUID, input domain.CreateInboxInput) (*domain.Inbox, error) {
	// Check assignment exists and access level
	assignment, err := s.assignmentRepo.GetByTeamAndDomain(ctx, teamID, domainID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("domain not assigned to this team")
		}
		return nil, err
	}
	if assignment.AccessLevel == "read_only" {
		return nil, fmt.Errorf("read-only access — cannot create inboxes")
	}

	dom, err := s.domainRepo.GetByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if !dom.MXVerified {
		return nil, fmt.Errorf("domain MX record not verified — mail cannot be received")
	}
	org, err := s.orgRepo.GetByID(ctx, dom.OrgID)
	if err != nil {
		return nil, err
	}
	team, err := s.teamRepo.GetByID(ctx, teamID)
	if err != nil {
		return nil, err
	}
	if team.OrgID != dom.OrgID {
		return nil, notFound("domain not assigned to this team")
	}
	if team.IsArchived {
		return nil, fmt.Errorf("cannot create inboxes for an archived team")
	}
	teamSettings := &team.Settings

	// Generate or validate address. Both kinds are checked against the
	// reserved local parts.
	defaults := s.cfg.RuntimeDefaults()
	address, err := inboxLocalPart(input.CustomAlias, defaults.ReservedInboxAliases)
	if err != nil {
		return nil, err
	}
	fullAddress := address + "@" + dom.DomainName

	// Resolve TTL via settings cascade (including team-level override). The
	// default can never exceed the effective max, whatever the settings say.
	resolver := NewSettingsResolver(s.assignmentRepo, s.domainRepo, s.orgRepo, s.teamRepo, defaults)
	defaultTTL, maxTTL := resolver.ResolveInboxTTLs(ctx, assignment.ID, teamSettings)
	ttl := defaultTTL
	ttlStr := defaultTTL.String() // store the resolved duration for renewal
	if input.TTL != nil {
		parsed, err := time.ParseDuration(*input.TTL)
		if err != nil {
			return nil, fmt.Errorf("invalid TTL format")
		}
		if parsed < time.Minute {
			return nil, fmt.Errorf("TTL must be at least 1 minute")
		}
		if maxTTL > 0 && parsed > maxTTL {
			return nil, fmt.Errorf("TTL exceeds maximum (%s)", maxTTL)
		}
		ttl = parsed
		ttlStr = *input.TTL
	}

	domainMax := resolver.maxInboxesForDomain(ctx, dom)
	isDemo, demoMax := s.demoUser(userID)

	inbox := &domain.Inbox{
		ID:                 uuid.New(),
		DomainAssignmentID: assignment.ID,
		DomainID:           domainID,
		CreatedBy:          userID,
		Address:            address,
		FullAddress:        fullAddress,
		IsActive:           true,
		ExpiresAt:          time.Now().Add(ttl),
		OriginalTTL:        &ttlStr,
	}

	// Quota checks and the insert run in one transaction under advisory
	// locks on the domain and the user, so concurrent creates can't all pass
	// a "count < limit" check and overshoot it. A count that can't be read
	// fails the request rather than skipping the limit.
	//
	// The SMTP routing key is written inside the transaction, while it still
	// holds those locks and the row locks LockForInboxCreate takes, and is
	// removed again if the transaction does not commit. Every path that
	// removes inboxes and drops their keys (org, domain, team, member and
	// account removal, unassigning or moving a domain) takes one of those
	// locks first, so it either sees this inbox, key already written, and
	// drops the key after its own commit, or commits first and this create
	// fails. Writing the key after commit, as before, let a deletion collect
	// the addresses and drop the keys in between, leaving a key smtpd
	// accepted mail on for an inbox that no longer existed.
	var evicted []string
	keyWritten := false
	err = withTx(ctx, s.db, func(tx pgx.Tx) error {
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockInboxQuotaDomain, domainID); err != nil {
			return err
		}
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockInboxQuotaUser, userID); err != nil {
			return err
		}
		inboxTx := s.inboxRepo.WithTx(tx)
		if err := inboxTx.LockForInboxCreate(ctx, domainID, assignment.ID, teamID, userID); err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				// The domain, the assignment or the caller's membership was
				// removed since the checks above.
				return notFound("domain not assigned to this team")
			}
			return fmt.Errorf("lock inbox create: %w", err)
		}

		if isDemo {
			// Make room by expiring the demo user's oldest inboxes.
			addrs, err := inboxTx.ExpireOldestForUser(ctx, userID, demoMax-1)
			if err != nil {
				return fmt.Errorf("evict demo inboxes: %w", err)
			}
			evicted = addrs
		}

		domainCount, err := inboxTx.CountActiveByDomain(ctx, domainID)
		if err != nil {
			return fmt.Errorf("count domain inboxes: %w", err)
		}
		if domainCount >= domainMax {
			return fmt.Errorf("inbox limit reached for this domain (%d)", domainMax)
		}

		if teamSettings.MaxInboxesPerDomain != nil && *teamSettings.MaxInboxesPerDomain > 0 {
			teamMax := *teamSettings.MaxInboxesPerDomain
			teamCount, err := inboxTx.CountActiveByAssignment(ctx, assignment.ID)
			if err != nil {
				return fmt.Errorf("count team inboxes: %w", err)
			}
			if teamCount >= teamMax {
				return fmt.Errorf("team inbox limit reached for this domain (%d)", teamMax)
			}
		}

		if !isDemo {
			userCount, err := inboxTx.CountActiveByUser(ctx, userID)
			if err != nil {
				return fmt.Errorf("count user inboxes: %w", err)
			}
			if userCount >= maxActiveInboxesPerUser {
				return fmt.Errorf("maximum active inboxes per user reached (%d)", maxActiveInboxesPerUser)
			}
		}

		if err := inboxTx.Create(ctx, inbox); err != nil {
			if errors.Is(err, postgres.ErrConflict) {
				return fmt.Errorf("address already taken")
			}
			return err
		}

		// Store in Redis for SMTP lookups. This runs under the domain-wide
		// creation lock, which every other create on the domain (and smtpd
		// delivering to a not-yet-visible address there) waits for, so the
		// call gets a short budget of its own: a slow or unreachable Redis
		// must not hold the lock for the client's dial, read and write
		// timeouts times its retries. A failure is logged, not fatal: smtpd
		// falls back to the database when the key is missing. A write that
		// timed out may still have reached Redis, so it is taken back like
		// a successful one if the transaction does not commit.
		keyWritten = true
		setCtx, cancel := context.WithTimeout(ctx, inboxKeyWriteTimeout)
		setErr := s.redisInboxRepo.Set(setCtx, fullAddress, inbox.ID.String(), ttl)
		cancel()
		if setErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr // the request itself ended
			}
			slog.Error("redis: failed to cache new inbox; smtpd will look it up in the database",
				"address", fullAddress, "error", setErr, "timeout", inboxKeyWriteTimeout)
		}
		if inboxCreateBeforeCommit != nil {
			inboxCreateBeforeCommit(ctx, inbox)
		}
		return nil
	})
	if err != nil {
		if keyWritten {
			// The inbox was not created: take its key back. Use a context
			// that outlives a cancelled request, but bounded: the locks are
			// released by now, so this only delays the caller's answer.
			delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inboxKeyRollbackTimeout)
			derr := s.redisInboxRepo.Delete(delCtx, fullAddress)
			cancel()
			if derr != nil {
				slog.Error("redis: failed to remove the key of an inbox that was not created", "address", fullAddress, "error", derr)
			}
		}
		return nil, err
	}
	for _, a := range evicted {
		if err := s.redisInboxRepo.Delete(ctx, a); err != nil {
			slog.Error("redis: failed to delete evicted demo inbox", "address", a, "error", err)
		}
	}

	// Increment all-time inbox counter on domain
	if err := s.domainRepo.IncrementInboxCount(ctx, domainID); err != nil {
		slog.Error("failed to increment domain inbox counter", "domain_id", domainID, "error", err)
	}

	// Increment org-level analytics counter
	if s.counterRepo != nil {
		if err := s.counterRepo.IncrementInbox(ctx, org.ID); err != nil {
			slog.Error("failed to increment org inbox counter", "org_id", org.ID, "error", err)
		}
		if err := s.counterRepo.UpsertDailyStat(ctx, org.ID, 0, 1, 0); err != nil {
			slog.Error("failed to upsert daily inbox stat", "org_id", org.ID, "error", err)
		}
		// Team-level analytics counters
		if err := s.counterRepo.IncrementTeamInbox(ctx, teamID); err != nil {
			slog.Error("failed to increment team inbox counter", "team_id", teamID, "error", err)
		}
		if err := s.counterRepo.UpsertDailyTeamStat(ctx, teamID, 0, 1, 0); err != nil {
			slog.Error("failed to upsert daily team inbox stat", "team_id", teamID, "error", err)
		}
		if err := s.counterRepo.AddActivity(ctx, time.Now(), org.ID, teamID, 0, 1, 0); err != nil {
			slog.Error("failed to add inbox activity bucket", "org_id", org.ID, "team_id", teamID, "error", err)
		}
	}

	inbox.DomainName = dom.DomainName
	inbox.OrgID = org.ID
	inbox.TeamID = teamID
	return inbox, nil
}

// errInboxNotFound is returned for unknown inboxes and for inboxes the caller
// may not access alike, so ids can't be probed.
func errInboxNotFound() error { return notFound("inbox not found") }

// accessibleInbox loads the inbox if userID created it and is still a member
// of the team holding its domain assignment, and the caller's team role (or
// org-role fallback) holds perm in that team. Unknown and unreachable inboxes
// are 404; a reachable inbox the role may not act on is 403.
func (s *InboxService) accessibleInbox(ctx context.Context, id, userID uuid.UUID, perm string) (*domain.Inbox, error) {
	inbox, err := s.inboxRepo.GetAccessibleByID(ctx, id, userID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, errInboxNotFound()
		}
		return nil, err
	}
	// An API key may only reach inboxes on its own team's domains; anything
	// else looks the same as an inbox that does not exist.
	if err := enforceAPIKeyInboxTeam(ctx, s.inboxRepo, inbox.ID); err != nil {
		if errors.Is(err, errInboxOutsideKeyTeam) {
			return nil, errInboxNotFound()
		}
		return nil, err
	}
	if err := requireTeamPermission(ctx, s.perms, userID, inbox.OrgID, inbox.TeamID, perm); err != nil {
		return nil, err
	}
	return inbox, nil
}

// AuthorizeInboxStream returns the inbox when the caller may subscribe to its
// live email stream. The stream carries new-mail events for the inbox, so the
// caller's team role must hold both team.inboxes.view and team.emails.view;
// an API key is held to its team and scopes by the same check.
func (s *InboxService) AuthorizeInboxStream(ctx context.Context, id, userID uuid.UUID) (*domain.Inbox, error) {
	inbox, err := s.accessibleInbox(ctx, id, userID, permInboxesView)
	if err == nil {
		err = requireTeamPermission(ctx, s.perms, userID, inbox.OrgID, inbox.TeamID, permEmailsView)
	}
	if err != nil {
		// The inbox read and the permission check are separate reads, so a
		// check that straddles a membership removal can find the inbox
		// still reachable and the permission already gone. Read the inbox
		// again so the verdict reflects the latest state: an inbox now out
		// of reach is reported as not found rather than forbidden.
		if !errors.Is(err, postgres.ErrNotFound) {
			if _, again := s.inboxRepo.GetAccessibleByID(ctx, id, userID); errors.Is(again, postgres.ErrNotFound) {
				return nil, errInboxNotFound()
			}
		}
		return nil, err
	}
	return inbox, nil
}

// GetInbox returns the inbox for a caller holding team.inboxes.view.
func (s *InboxService) GetInbox(ctx context.Context, id, userID uuid.UUID) (*domain.Inbox, error) {
	return s.accessibleInbox(ctx, id, userID, permInboxesView)
}

func (s *InboxService) ListByTeamWithStatus(ctx context.Context, teamID, userID uuid.UUID, status string, page, perPage int) ([]domain.Inbox, int, error) {
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	return s.inboxRepo.ListByTeamWithStatus(ctx, teamID, userID, status, page, perPage)
}

func (s *InboxService) ExtendTTL(ctx context.Context, id, userID uuid.UUID, extension string) (*domain.Inbox, error) {
	inbox, err := s.accessibleInbox(ctx, id, userID, permInboxesManage)
	if err != nil {
		return nil, err
	}
	// An expired or deactivated inbox stays expired. Extending it would set a
	// future expiry on a row smtpd refuses to deliver to, and the Redis key
	// written below would make smtpd accept mail it then drops.
	if !inbox.IsActive {
		return nil, ErrInboxExpired
	}

	resolver := NewSettingsResolver(s.assignmentRepo, s.domainRepo, s.orgRepo, s.teamRepo, s.cfg.RuntimeDefaults())

	var ext time.Duration
	if extension == "" {
		// Resolve renewal duration based on org's renewal_policy.
		// Policy cascade: org setting → default "original".
		ext = s.resolveRenewalDuration(ctx, inbox, resolver)
	} else {
		ext, err = time.ParseDuration(extension)
		if err != nil {
			return nil, fmt.Errorf("invalid extension format")
		}
	}
	if ext <= 0 {
		return nil, fmt.Errorf("extension must be a positive duration")
	}

	// The cap is the one creation applies: the assignment cascade narrowed by
	// the team's own max_inbox_ttl, counted from the inbox's creation.
	team, err := s.teamRepo.GetByID(ctx, inbox.TeamID)
	if err != nil {
		return nil, err
	}
	newExpiry := time.Now().Add(ext)
	maxTTL := resolver.ResolveMaxInboxTTLWithTeam(ctx, inbox.DomainAssignmentID, &team.Settings)
	maxExpiry := inbox.CreatedAt.Add(maxTTL)
	if maxTTL > 0 && newExpiry.After(maxExpiry) {
		return nil, fmt.Errorf("extension would exceed max TTL (%s)", maxTTL)
	}

	// The inbox and its stored emails move together, or the emails would
	// still be purged at the old deadline. The update only matches a live
	// inbox, so one that expired or was deactivated since it was read above
	// (by the cleanup worker, a member removal or a domain unassign) is
	// refused instead of revived.
	err = withTx(ctx, s.db, func(tx pgx.Tx) error {
		inboxTx := s.inboxRepo.WithTx(tx)
		if err := inboxTx.ExtendTTL(ctx, id, newExpiry); err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				return ErrInboxExpired
			}
			return err
		}
		return inboxTx.ExtendEmailsTTL(ctx, id, newExpiry)
	})
	if err != nil {
		return nil, err
	}

	// Update Redis TTL
	remaining := time.Until(newExpiry)
	if err := s.redisInboxRepo.Set(ctx, inbox.FullAddress, inbox.ID.String(), remaining); err != nil {
		slog.Error("redis: failed to update inbox TTL", "address", inbox.FullAddress, "error", err)
	}

	inbox.ExpiresAt = newExpiry
	return inbox, nil
}

// resolveRenewalDuration determines how long to extend based on the org's renewal policy.
// Policy: "original" (default) uses the inbox's stored original_ttl; "default" uses the
// settings cascade (team → domain → org → system); "fixed" uses the org's renewal_ttl.
func (s *InboxService) resolveRenewalDuration(ctx context.Context, inbox *domain.Inbox, resolver *SettingsResolver) time.Duration {
	// Look up org settings for renewal policy
	policy := "original" // default
	var fixedTTL string

	if inbox.OrgID != uuid.Nil {
		org, err := s.orgRepo.GetByID(ctx, inbox.OrgID)
		if err == nil && org != nil {
			if org.Settings.RenewalPolicy != nil && *org.Settings.RenewalPolicy != "" {
				policy = *org.Settings.RenewalPolicy
			}
			if org.Settings.RenewalTTL != nil {
				fixedTTL = *org.Settings.RenewalTTL
			}
		}
	}

	switch policy {
	case "original":
		// Use the TTL the user chose at creation time
		if inbox.OriginalTTL != nil && *inbox.OriginalTTL != "" {
			if d, err := time.ParseDuration(*inbox.OriginalTTL); err == nil && d > 0 {
				return d
			}
		}
		// Fallback: inbox has no stored original_ttl (pre-migration inbox), use default cascade
		return resolver.ResolveDefaultInboxTTL(ctx, inbox.DomainAssignmentID)

	case "fixed":
		// Use the admin-defined fixed renewal duration
		if fixedTTL != "" {
			if d, err := time.ParseDuration(fixedTTL); err == nil && d > 0 {
				return d
			}
		}
		// Fallback if fixed TTL is invalid: use default cascade
		return resolver.ResolveDefaultInboxTTL(ctx, inbox.DomainAssignmentID)

	default: // "default"
		// Use the settings cascade (current pre-existing behavior)
		return resolver.ResolveDefaultInboxTTL(ctx, inbox.DomainAssignmentID)
	}
}

// DeleteInbox deletes the inbox for a caller holding team.inboxes.manage and
// returns what was deleted, so the caller can audit it without a separate
// read (which would also demand team.inboxes.view).
func (s *InboxService) DeleteInbox(ctx context.Context, id, userID uuid.UUID) (*domain.Inbox, error) {
	inbox, err := s.accessibleInbox(ctx, id, userID, permInboxesManage)
	if err != nil {
		return nil, err
	}
	if n, err := s.inboxRepo.CountEmails(ctx, id); err == nil {
		inbox.EmailCount = n
	}

	if err := s.inboxRepo.Delete(ctx, id); err != nil {
		return nil, err
	}
	s.accessChanged(ctx, auth.AccessChange{InboxID: id})

	if err := s.redisInboxRepo.Delete(ctx, inbox.FullAddress); err != nil {
		slog.Error("redis: failed to delete inbox cache", "address", inbox.FullAddress, "error", err)
	}
	return inbox, nil
}

func (s *InboxService) ListByUserWithStatus(ctx context.Context, userID uuid.UUID, status, search string, page, perPage int) ([]domain.Inbox, int, error) {
	return s.ListMine(ctx, userID, domain.InboxFilter{Status: status, Search: search}, page, perPage)
}

// ListMine lists the caller's inboxes narrowed by f. Only the teams whose
// inboxes the caller could open count: the user is still a member and their
// team role (or org-role fallback) holds team.inboxes.view. An API key
// additionally sees only its own team, which RequireTeamPermissionCtx
// enforces through the team binding. A team filter naming any other team
// matches nothing.
func (s *InboxService) ListMine(ctx context.Context, userID uuid.UUID, f domain.InboxFilter, page, perPage int) ([]domain.Inbox, int, error) {
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	switch f.Status {
	case "":
		f.Status = domain.InboxStatusActive
	case domain.InboxStatusActive, domain.InboxStatusExpiring, domain.InboxStatusExpired, domain.InboxStatusAll:
	default:
		return nil, 0, fmt.Errorf("invalid status %q: use active, expiring, expired or all", f.Status)
	}
	if f.Sort == "" {
		f.Sort = domain.InboxSortCreatedDesc
	} else if !domain.ValidInboxSort(f.Sort) {
		return nil, 0, fmt.Errorf("invalid sort %q", f.Sort)
	}
	f.Search = strings.TrimSpace(f.Search)
	if len([]rune(f.Search)) > domain.MaxEmailQueryRunes {
		return nil, 0, fmt.Errorf("search too long (max %d characters)", domain.MaxEmailQueryRunes)
	}
	teams, err := s.inboxRepo.ListInboxTeamsForUser(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	allowed := make([]uuid.UUID, 0, len(teams))
	for _, t := range teams {
		ok, err := teamPermitted(ctx, s.perms, userID, t.OrgID, t.TeamID, permInboxesView)
		if err != nil {
			// Not a denial: listing fewer inboxes would look valid.
			return nil, 0, err
		}
		if ok {
			allowed = append(allowed, t.TeamID)
		}
	}
	return s.inboxRepo.ListForUser(ctx, userID, allowed, f, page, perPage)
}

func (s *InboxService) CreateInboxByAssignment(ctx context.Context, assignmentID, userID uuid.UUID, input domain.CreateInboxInput) (*domain.Inbox, error) {
	assignment, err := s.assignmentRepo.GetByID(ctx, assignmentID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("domain assignment not found")
		}
		return nil, err
	}
	if _, err := s.teamRepo.GetMembership(ctx, userID, assignment.TeamID); err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("domain assignment not found")
		}
		return nil, err
	}
	// An API key may only create inboxes on its own team's assignments. The
	// creator's membership of another team does not extend to the key.
	if teamID, isKey := auth.APIKeyTeam(ctx); isKey && teamID != assignment.TeamID {
		return nil, notFound("domain assignment not found")
	}
	orgID, err := s.teamRepo.GetTeamOrgID(ctx, assignment.TeamID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("domain assignment not found")
		}
		return nil, err
	}
	if err := requireTeamPermission(ctx, s.perms, userID, orgID, assignment.TeamID, permInboxesCreate); err != nil {
		return nil, err
	}
	return s.CreateInbox(ctx, assignment.TeamID, assignment.DomainID, userID, input)
}
