package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/mailer"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// DNS resolution hooks for invite email-domain validation. They are package
// variables so tests can substitute deterministic resolvers; production uses
// the net package.
var (
	lookupMX   = net.LookupMX
	lookupHost = net.LookupHost
)

type OrgService struct {
	accessHook

	pool            TxBeginner
	orgRepo         *postgres.OrgRepo
	teamRepo        *postgres.TeamRepo
	userRepo        *postgres.UserRepo
	ssoProviderRepo *postgres.SSOProviderRepo
	mailer          *mailer.Mailer
	baseURL         string
	inviteExpiry    time.Duration

	// Member off-boarding dependencies (optional; see SetMemberAccessDeps).
	inboxRepo      *postgres.InboxRepo
	redisInboxRepo RedisInboxDeleter
	sessions       SessionRevoker
	accessRevoker  AccessRevoker

	// platformMaxTTL returns the platform ceiling for org max_inbox_ttl (nil or
	// 0 = no ceiling). A func so runtime platform-setting changes apply.
	platformMaxTTL func() time.Duration

	// grants decides whether the inviting user may hand out a team role
	// (see SetTeamRoleGrantChecker).
	grants TeamRoleGrantChecker
	// inviteMXCheck returns the invite email-domain DNS check mode.
	inviteMXCheck func() string
}

// TeamRoleGrantChecker decides whether the caller in ctx may give newRole in
// teamID. *rbac.Checker satisfies it: the caller's own team rank, unless
// their org role holds org.teams.manage; system admins are exempt.
type TeamRoleGrantChecker interface {
	RequireCanGrantTeamRoleCtx(ctx context.Context, orgID, teamID uuid.UUID, newRole string) error
}

// SetTeamRoleGrantChecker installs the rule invites are held to when they
// assign team roles: the same one as a direct team role grant. Without it,
// an invite that assigns any team is refused.
func (s *OrgService) SetTeamRoleGrantChecker(g TeamRoleGrantChecker) { s.grants = g }

// SetInviteMXCheck sets the source of the invite email-domain DNS check mode
// (defaults.invite_mx_check). A func so runtime changes apply.
func (s *OrgService) SetInviteMXCheck(f func() string) { s.inviteMXCheck = f }

func (s *OrgService) mxCheckMode() string {
	if s.inviteMXCheck == nil {
		return InviteMXCheckOn
	}
	return NormalizeInviteMXCheck(s.inviteMXCheck())
}

// requireCanGrantTeamRole applies the team-role grant rule for the caller in
// ctx, failing closed when no checker is configured.
func (s *OrgService) requireCanGrantTeamRole(ctx context.Context, orgID, teamID uuid.UUID, role string) error {
	if s.grants == nil {
		return fmt.Errorf("cannot grant team role %q: team role grants are not configured", role)
	}
	if err := s.grants.RequireCanGrantTeamRoleCtx(ctx, orgID, teamID, role); err != nil {
		return fmt.Errorf("cannot grant team role %q in team %s: %w", role, teamID, err)
	}
	return nil
}

// SessionRevoker revokes every session of a user.
type SessionRevoker interface {
	RevokeAllByUser(ctx context.Context, userID uuid.UUID) error
}

// AccessRevoker invalidates a user's already-issued access tokens.
type AccessRevoker interface {
	MarkRevoked(ctx context.Context, userID uuid.UUID)
}

// SetMemberAccessDeps wires what DeactivateUser needs to cut a removed
// member's access: their inboxes in the org are expired (and Redis address
// keys dropped) and, when they no longer belong to any org, their sessions are
// revoked.
func (s *OrgService) SetMemberAccessDeps(inboxRepo *postgres.InboxRepo, redis RedisInboxDeleter, sessions SessionRevoker, revoker AccessRevoker) {
	s.inboxRepo = inboxRepo
	s.redisInboxRepo = redis
	s.sessions = sessions
	s.accessRevoker = revoker
}

// SetPlatformMaxInboxTTL sets the source of the platform ceiling that
// org-level TTL settings must respect.
func (s *OrgService) SetPlatformMaxInboxTTL(f func() time.Duration) { s.platformMaxTTL = f }

func NewOrgService(pool TxBeginner, orgRepo *postgres.OrgRepo, teamRepo *postgres.TeamRepo, userRepo *postgres.UserRepo, ssoProviderRepo *postgres.SSOProviderRepo, mailer *mailer.Mailer, baseURL string, inviteExpiry time.Duration) *OrgService {
	if inviteExpiry <= 0 {
		inviteExpiry = 48 * time.Hour
	}
	return &OrgService{pool: pool, orgRepo: orgRepo, teamRepo: teamRepo, userRepo: userRepo, ssoProviderRepo: ssoProviderRepo, mailer: mailer, baseURL: baseURL, inviteExpiry: inviteExpiry}
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// emailDomainRe validates the domain part of an email: requires labels separated by dots,
// with a TLD of at least 2 characters. Rejects things like "hgfhgf.v" or "foo..bar.com".
var emailDomainRe = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)*\.[a-zA-Z]{2,}$`)

func generateSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = slugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "org"
	}
	return s
}

func (s *OrgService) CreateOrg(ctx context.Context, input domain.CreateOrgInput, creatorID uuid.UUID) (*domain.Organization, error) {
	// Single-org enforcement
	count, err := s.orgRepo.Count(ctx)
	if err != nil {
		return nil, fmt.Errorf("check existing orgs: %w", err)
	}
	if count > 0 {
		return nil, fmt.Errorf("organization already exists")
	}

	if input.Name == "" {
		return nil, fmt.Errorf("name is required")
	}

	slug := generateSlug(input.Name)

	// Check slug uniqueness, append random suffix if taken
	if _, err := s.orgRepo.GetBySlug(ctx, slug); err == nil {
		b := make([]byte, 3)
		rand.Read(b)
		slug = slug + "-" + hex.EncodeToString(b)
	}

	org := &domain.Organization{
		ID:   uuid.New(),
		Name: input.Name,
		Slug: slug,
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	orgRepoTx := s.orgRepo.WithTx(tx)

	if err := orgRepoTx.Create(ctx, org); err != nil {
		return nil, err
	}

	membership := &domain.OrgMembership{
		ID:     uuid.New(),
		UserID: creatorID,
		OrgID:  org.ID,
		Role:   rbac.OrgOwner,
	}
	if err := orgRepoTx.CreateMembership(ctx, membership); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return org, nil
}

func (s *OrgService) GetOrg(ctx context.Context, orgID uuid.UUID) (*domain.Organization, error) {
	return s.orgRepo.GetByID(ctx, orgID)
}

func (s *OrgService) ListUserOrgs(ctx context.Context, userID uuid.UUID, page, perPage int) ([]domain.Organization, int, error) {
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	return s.orgRepo.ListByUser(ctx, userID, page, perPage)
}

func (s *OrgService) UpdateOrg(ctx context.Context, orgID uuid.UUID, input domain.UpdateOrgInput) (*domain.Organization, error) {
	org, err := s.orgRepo.GetByID(ctx, orgID)
	if err != nil {
		return nil, err
	}

	if input.Name != nil {
		name, err := ValidateOrgName(*input.Name)
		if err != nil {
			return nil, err
		}
		org.Name = name
		org.Slug = generateSlug(name)
	}
	if input.LogoURL != nil {
		if *input.LogoURL != "" {
			if err := validateLogoURL(*input.LogoURL); err != nil {
				return nil, err
			}
		}
		org.LogoURL = input.LogoURL
	}

	if err := s.orgRepo.Update(ctx, org); err != nil {
		return nil, err
	}
	return org, nil
}

// DeleteOrg deletes the organization with everything it owns. Its inboxes go
// with its domains, and their SMTP routing keys are dropped afterwards, so
// smtpd stops accepting mail for them at once instead of accepting and then
// dropping it until each key's TTL ran out.
func (s *OrgService) DeleteOrg(ctx context.Context, orgID uuid.UUID) error {
	if s.inboxRepo == nil {
		if err := s.orgRepo.Delete(ctx, orgID); err != nil {
			return err
		}
		// Inbox streams on the org's domains lose their inbox.
		s.accessChanged(ctx, auth.AccessChange{OrgID: orgID})
		return nil
	}
	// One transaction under the global lock order (see scope_locking.go):
	// the owners guard lock, then the access lock of every user with rows in
	// the org, then the org's rows (org, teams, domains, assignments,
	// inboxes). Account deletion, member deactivation and removal, team
	// deletion and transfers take the same per-user locks before the rows
	// they share with the org's cascade, so none of them can hold a row the
	// org delete needs while waiting for one it holds.
	var addrs []string
	err := withScopeRetry(func() error {
		return withTx(ctx, s.pool, func(tx pgx.Tx) error {
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgOwners, orgID); err != nil {
				return err
			}
			if err := lockScope(ctx, tx, postgres.RowScope{OrgID: orgID}, nil); err != nil {
				if errors.Is(err, postgres.ErrNotFound) {
					return notFound("organization not found")
				}
				return err
			}
			var err error
			addrs, err = s.inboxRepo.WithTx(tx).LockOrgInboxAddresses(ctx, orgID)
			if err != nil {
				return err
			}
			return s.orgRepo.WithTx(tx).Delete(ctx, orgID)
		})
	})
	if err != nil {
		return err
	}
	if s.redisInboxRepo != nil {
		for _, a := range addrs {
			if err := s.redisInboxRepo.Delete(ctx, a); err != nil {
				slog.Error("redis: failed to delete inbox address key", "address", a, "error", err)
			}
		}
	}
	// Inbox streams on the org's domains lose their inbox.
	s.accessChanged(ctx, auth.AccessChange{OrgID: orgID})
	return nil
}

// ErrQuotaSettingRequiresSystemAdmin is returned when a non-system-admin tries
// to change one of the org's own resource quotas.
var ErrQuotaSettingRequiresSystemAdmin = errors.New("forbidden: max_domains, max_teams, max_inboxes_per_domain and max_attachment_size_mb can only be changed by a system administrator")

// parsePositiveTTL parses a TTL setting, requiring a positive duration.
func parsePositiveTTL(field, v string) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(v))
	if err != nil {
		return 0, fmt.Errorf("invalid %s: must be a duration such as \"1h\" or \"24h\"", field)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", field)
	}
	return d, nil
}

// intChanged reports whether a quota field in a settings patch would change
// the stored value. An absent field (nil) never changes anything.
func intChanged(patch, stored *int) bool {
	if patch == nil {
		return false
	}
	return stored == nil || *stored != *patch
}

// ttlPatch resolves one TTL field of a settings patch: absent (nil) leaves
// the stored value, an empty or "inherit" value clears the override (nil),
// anything else is kept as given and validated by the caller.
func ttlPatch(patch, stored *string) (result *string, cleared bool) {
	if patch == nil {
		return stored, false
	}
	if v := strings.TrimSpace(*patch); v == "" || v == "inherit" {
		return nil, true
	}
	return patch, false
}

// UpdateSettings merges the provided org settings.
//
// Quotas are platform limits: only system admins may change them
// (isSystemAdmin), otherwise an org admin could lift their own caps. The check
// compares against the stored value, so a client that echoes back the whole
// settings object, quotas included, is not refused for a value it did not
// change; only an actual change needs a system admin. The same applies to a
// max_inbox_ttl above the platform maximum that a system admin set.
//
// TTL fields must be positive durations; "" or "inherit" clears the org's
// override so the platform default applies again. default_inbox_ttl may not
// exceed the effective max, and max_inbox_ttl may not exceed the platform
// maximum.
func (s *OrgService) UpdateSettings(ctx context.Context, orgID uuid.UUID, settings domain.OrgSettings, isSystemAdmin bool) (*domain.Organization, error) {
	org, err := s.orgRepo.GetByID(ctx, orgID)
	if err != nil {
		return nil, err
	}
	cur := org.Settings

	quotaChange := intChanged(settings.MaxDomains, cur.MaxDomains) ||
		intChanged(settings.MaxTeams, cur.MaxTeams) ||
		intChanged(settings.MaxInboxesPerDomain, cur.MaxInboxesPerDomain) ||
		intChanged(settings.MaxAttachmentSizeMB, cur.MaxAttachmentSizeMB)
	if quotaChange && !isSystemAdmin {
		return nil, ErrQuotaSettingRequiresSystemAdmin
	}

	// Validate ranges of the values that change. An unchanged echo of a
	// stored value is accepted as is.
	if intChanged(settings.MaxAttachmentSizeMB, cur.MaxAttachmentSizeMB) && *settings.MaxAttachmentSizeMB < 1 {
		return nil, fmt.Errorf("max_attachment_size_mb must be >= 1")
	}
	if intChanged(settings.MaxDomains, cur.MaxDomains) && *settings.MaxDomains < 1 {
		return nil, fmt.Errorf("max_domains must be >= 1")
	}
	if intChanged(settings.MaxTeams, cur.MaxTeams) && *settings.MaxTeams < 1 {
		return nil, fmt.Errorf("max_teams must be >= 1")
	}
	if intChanged(settings.MaxInboxesPerDomain, cur.MaxInboxesPerDomain) && *settings.MaxInboxesPerDomain < 1 {
		return nil, fmt.Errorf("max_inboxes_per_domain must be >= 1")
	}

	// TTLs: validate the merged result so a partial update can't leave
	// default > max.
	maxTTLStr, _ := ttlPatch(settings.MaxInboxTTL, cur.MaxInboxTTL)
	defTTLStr, _ := ttlPatch(settings.DefaultInboxTTL, cur.DefaultInboxTTL)
	renewalTTLStr, _ := ttlPatch(settings.RenewalTTL, cur.RenewalTTL)

	var platformMax time.Duration
	if s.platformMaxTTL != nil {
		platformMax = s.platformMaxTTL()
	}
	effectiveMax := platformMax
	if maxTTLStr != nil && maxTTLStr != cur.MaxInboxTTL {
		d, err := parsePositiveTTL("max_inbox_ttl", *maxTTLStr)
		if err != nil {
			return nil, err
		}
		unchanged := cur.MaxInboxTTL != nil && strings.TrimSpace(*cur.MaxInboxTTL) == strings.TrimSpace(*maxTTLStr)
		if platformMax > 0 && d > platformMax && !isSystemAdmin && !unchanged {
			return nil, fmt.Errorf("max_inbox_ttl exceeds the platform maximum (%s)", platformMax)
		}
	}
	if maxTTLStr != nil {
		if d, err := time.ParseDuration(strings.TrimSpace(*maxTTLStr)); err == nil && d > 0 {
			effectiveMax = d
		}
	}
	if defTTLStr != nil && defTTLStr != cur.DefaultInboxTTL {
		if _, err := parsePositiveTTL("default_inbox_ttl", *defTTLStr); err != nil {
			return nil, err
		}
	}
	if defTTLStr != nil && effectiveMax > 0 {
		if d, err := time.ParseDuration(strings.TrimSpace(*defTTLStr)); err == nil && d > effectiveMax {
			return nil, fmt.Errorf("default_inbox_ttl exceeds max_inbox_ttl (%s)", effectiveMax)
		}
	}

	if settings.RenewalPolicy != nil {
		switch *settings.RenewalPolicy {
		case "original", "default", "fixed":
		default:
			return nil, fmt.Errorf("renewal_policy must be one of original, default, fixed")
		}
	}
	renewalPolicy := cur.RenewalPolicy
	if settings.RenewalPolicy != nil {
		renewalPolicy = settings.RenewalPolicy
	}
	if renewalTTLStr != nil && renewalTTLStr != cur.RenewalTTL {
		d, err := parsePositiveTTL("renewal_ttl", *renewalTTLStr)
		if err != nil {
			return nil, err
		}
		if effectiveMax > 0 && d > effectiveMax {
			return nil, fmt.Errorf("renewal_ttl exceeds max_inbox_ttl (%s)", effectiveMax)
		}
	}
	if renewalPolicy != nil && *renewalPolicy == "fixed" && renewalTTLStr == nil {
		return nil, fmt.Errorf("renewal_ttl is required when renewal_policy is fixed")
	}

	// Merge: only overwrite fields that are provided
	if settings.AttachmentsEnabled != nil {
		org.Settings.AttachmentsEnabled = settings.AttachmentsEnabled
	}
	org.Settings.DefaultInboxTTL = defTTLStr
	org.Settings.MaxInboxTTL = maxTTLStr
	org.Settings.RenewalTTL = renewalTTLStr
	if settings.MaxAttachmentSizeMB != nil {
		org.Settings.MaxAttachmentSizeMB = settings.MaxAttachmentSizeMB
	}
	if settings.MaxDomains != nil {
		org.Settings.MaxDomains = settings.MaxDomains
	}
	if settings.MaxTeams != nil {
		org.Settings.MaxTeams = settings.MaxTeams
	}
	if settings.MaxInboxesPerDomain != nil {
		org.Settings.MaxInboxesPerDomain = settings.MaxInboxesPerDomain
	}
	if settings.EnforceSSO != nil {
		org.Settings.EnforceSSO = settings.EnforceSSO
	}
	if settings.RenewalPolicy != nil {
		org.Settings.RenewalPolicy = settings.RenewalPolicy
	}

	if err := s.orgRepo.Update(ctx, org); err != nil {
		return nil, err
	}
	return org, nil
}

func (s *OrgService) GetSettings(ctx context.Context, orgID uuid.UUID) (*domain.OrgSettings, error) {
	org, err := s.orgRepo.GetByID(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return &org.Settings, nil
}

// ── Members ──

// ListMembers is a page of the organization's members; search narrows it on
// the server (part of the address or name, or the whole user id).
func (s *OrgService) ListMembers(ctx context.Context, orgID uuid.UUID, search string, page, perPage int) ([]domain.OrgMembership, int, error) {
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	return s.orgRepo.ListMembers(ctx, orgID, search, page, perPage)
}

// errDirectAddUnavailable is the single answer for a user who does not exist
// and for one who may not be added directly, so user ids cannot be probed.
var errDirectAddUnavailable = notFound("user not found or cannot be added directly; invite them by email instead")

// DirectAddMember adds an existing user directly to the org without the invite
// flow. A system admin may add any user. Anyone else may only add a user who
// already shares an org with them: enrolling an arbitrary account by UUID
// added people to orgs without their consent and exposed their email through
// the member list. Everyone else is invited by email, which they accept.
func (s *OrgService) DirectAddMember(ctx context.Context, orgID, actorID uuid.UUID, actorIsSystemAdmin bool, userID uuid.UUID, role string) error {
	if !rbac.ValidOrgRole(role) {
		return fmt.Errorf("invalid role: %s", role)
	}
	if s.userRepo != nil {
		if _, err := s.userRepo.GetByID(ctx, userID); err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				return errDirectAddUnavailable
			}
			return err
		}
	}
	if !actorIsSystemAdmin {
		shared, err := s.orgRepo.UsersShareOrg(ctx, actorID, userID)
		if err != nil {
			return err
		}
		if !shared {
			return errDirectAddUnavailable
		}
	}
	membership := &domain.OrgMembership{
		ID:     uuid.New(),
		UserID: userID,
		OrgID:  orgID,
		Role:   role,
	}
	if err := s.orgRepo.CreateMembership(ctx, membership); err != nil {
		if errors.Is(err, postgres.ErrConflict) {
			return fmt.Errorf("user is already a member of this organization")
		}
		return err
	}
	return nil
}

// ChangeRole changes a member's org role. The last-owner check and the update
// run in one transaction under a per-org lock, so two concurrent demotions
// cannot both see "2 owners" and leave the org with none.
func (s *OrgService) ChangeRole(ctx context.Context, orgID, targetUserID uuid.UUID, role string) error {
	if !rbac.ValidOrgRole(role) {
		return fmt.Errorf("invalid role: %s", role)
	}
	err := withTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgOwners, orgID); err != nil {
			return err
		}
		orgRepoTx := s.orgRepo.WithTx(tx)
		current, err := orgRepoTx.GetMembership(ctx, targetUserID, orgID)
		if err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				return notFound("member not found")
			}
			return err
		}
		if current.Role == rbac.OrgOwner && role != rbac.OrgOwner {
			count, err := orgRepoTx.CountOwners(ctx, orgID)
			if err != nil {
				return err
			}
			if count <= 1 {
				return fmt.Errorf("cannot remove the last owner")
			}
		}
		return orgRepoTx.UpdateMemberRole(ctx, targetUserID, orgID, role)
	})
	if err != nil {
		return err
	}
	// The org role is the fallback for team permissions: a demotion can end
	// the member's inbox streams.
	s.accessChanged(ctx, auth.AccessChange{UserID: targetUserID})
	return nil
}

// DeactivateResult reports what DeactivateUser did, for the audit trail.
type DeactivateResult struct {
	ExpiredInboxes  int  `json:"expired_inboxes"`
	SessionsRevoked bool `json:"sessions_revoked"`
	// SessionsStatus says what happened to the user's sign-in sessions:
	// SessionsRevoked, SessionsRetained (the user still belongs to another
	// organization, so their sessions stay; access to this org is already
	// gone) or SessionsRevokeFailed.
	SessionsStatus string `json:"sessions_status"`
}

// Values of DeactivateResult.SessionsStatus.
const (
	SessionsRevoked      = "revoked"
	SessionsRetained     = "retained"
	SessionsRevokeFailed = "failed"
)

// DeactivateUser removes a user from the org and all its teams and cuts their
// access to the org's data:
//
//   - membership removal and the last-owner check run in one transaction
//     under the org's owner lock;
//   - the user's active inboxes on the org's domains are expired in the same
//     transaction (and their Redis address keys dropped after commit), so the
//     cleanup worker removes them and SMTP stops accepting mail for them;
//   - sessions are global (not per org), so they are revoked only when the
//     user no longer belongs to any org. A user who remains in another org
//     keeps their sessions; their access to THIS org's teams, inboxes, emails
//     and attachments is already gone because every such check requires a
//     current team membership.
//
// The user account itself is preserved for the audit trail.
func (s *OrgService) DeactivateUser(ctx context.Context, orgID, targetUserID uuid.UUID) (*DeactivateResult, error) {
	res := &DeactivateResult{}
	var addresses []string
	var remainingOrgs int
	var err error
	for attempt := 1; ; attempt++ {
		addresses, remainingOrgs, err = s.deactivateUserTx(ctx, orgID, targetUserID)
		if !errors.Is(err, errDeactivateLocksStale) {
			break
		}
		if attempt == deletionLockAttempts {
			return nil, concurrentChanges("the member's team roles kept changing while they were being deactivated; try again")
		}
	}
	if err != nil {
		return nil, err
	}
	res.ExpiredInboxes = len(addresses)
	// Their inbox streams in this org end now, whatever happens to their
	// sessions below.
	defer s.accessChanged(ctx, auth.AccessChange{UserID: targetUserID})
	if s.redisInboxRepo != nil {
		for _, a := range addresses {
			if err := s.redisInboxRepo.Delete(ctx, a); err != nil {
				slog.Error("redis: failed to delete inbox address key", "address", a, "error", err)
			}
		}
	}
	switch {
	case remainingOrgs > 0:
		res.SessionsStatus = SessionsRetained
	case s.sessions == nil:
		slog.Error("deactivate: no session revoker configured", "user_id", targetUserID)
		res.SessionsStatus = SessionsRevokeFailed
	default:
		if err := s.sessions.RevokeAllByUser(ctx, targetUserID); err != nil {
			slog.Error("deactivate: failed to revoke sessions", "user_id", targetUserID, "error", err)
			res.SessionsStatus = SessionsRevokeFailed
		} else {
			res.SessionsRevoked = true
			res.SessionsStatus = SessionsRevoked
			if s.accessRevoker != nil {
				s.accessRevoker.MarkRevoked(ctx, targetUserID)
			}
		}
	}
	return res, nil
}

// errDeactivateLocksStale reports that the member became a lead of another
// team between choosing the team-leads locks and locking their rows.
var errDeactivateLocksStale = errors.New("member's team roles changed while taking the deactivation locks")

// deactivateUserTx is one attempt at DeactivateUser. Locks follow the global
// order (see scope_locking.go): the org-owners lock, then LockTeamLeads of
// every team in the org the member leads, by id, then the member's access
// lock, then their team membership rows. A team they were promoted to lead
// in between makes the attempt start over with that team's lock as well.
//
// It refuses, with 409, to leave the org without an owner or any of its
// teams without a lead, as ChangeRole, LeaveTeam and RemoveMember do.
func (s *OrgService) deactivateUserTx(ctx context.Context, orgID, targetUserID uuid.UUID) (addresses []string, remainingOrgs int, err error) {
	err = withTx(ctx, s.pool, func(tx pgx.Tx) error {
		addresses = nil
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgOwners, orgID); err != nil {
			return err
		}
		orgRepoTx := s.orgRepo.WithTx(tx)
		led, err := orgRepoTx.TeamsLedInOrg(ctx, targetUserID, orgID)
		if err != nil {
			return err
		}
		for _, teamID := range led {
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, teamID); err != nil {
				return err
			}
		}
		// Same per-user lock as account deletion, which touches these
		// membership and inbox rows in the opposite order.
		if err := lockUserAccess(ctx, tx, targetUserID); err != nil {
			return err
		}
		m, err := orgRepoTx.GetMembership(ctx, targetUserID, orgID)
		if err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				return notFound("user is not a member of this organization")
			}
			return err
		}
		if m.Role == rbac.OrgOwner {
			count, err := orgRepoTx.CountOwners(ctx, orgID)
			if err != nil {
				return err
			}
			if count <= 1 {
				return &conflictError{msg: "cannot deactivate the last owner"}
			}
		}

		roles, err := orgRepoTx.LockTeamRolesInOrg(ctx, targetUserID, orgID)
		if err != nil {
			return err
		}
		for teamID, role := range roles {
			if role == rbac.TeamLead && !slices.Contains(led, teamID) {
				return errDeactivateLocksStale
			}
		}
		soleLead, err := orgRepoTx.TeamsWhereSoleLeadInOrg(ctx, targetUserID, orgID)
		if err != nil {
			return err
		}
		if len(soleLead) > 0 {
			return &conflictError{msg: "cannot deactivate the last lead of " + strings.Join(soleLead, ", ") +
				": make another member lead of " + plural(len(soleLead), "that team", "those teams") + " first"}
		}

		// 1. Remove from all teams in this org
		if _, err := tx.Exec(ctx,
			`DELETE FROM team_memberships WHERE user_id = $1 AND team_id IN (SELECT id FROM teams WHERE org_id = $2)`,
			targetUserID, orgID); err != nil {
			return fmt.Errorf("remove team memberships: %w", err)
		}

		// 2. Remove org membership
		if err := orgRepoTx.DeleteMembership(ctx, targetUserID, orgID); err != nil {
			return fmt.Errorf("remove org membership: %w", err)
		}

		// 3. Expire their inboxes on this org's domains
		if s.inboxRepo != nil {
			addrs, err := s.inboxRepo.WithTx(tx).ExpireForUserInOrg(ctx, targetUserID, orgID)
			if err != nil {
				return fmt.Errorf("expire inboxes: %w", err)
			}
			addresses = addrs
		}

		remainingOrgs, err = orgRepoTx.CountMembershipsByUser(ctx, targetUserID)
		return err
	})
	return addresses, remainingOrgs, err
}

// ── Invites ──

func (s *OrgService) InviteMember(ctx context.Context, orgID uuid.UUID, input domain.InviteMemberInput, inviterID uuid.UUID) (*domain.Invite, error) {
	if input.Email == "" {
		return nil, fmt.Errorf("email is required")
	}
	// Validate email format: net/mail for RFC compliance + stricter domain check
	input.Email = domain.NormalizeEmail(input.Email)
	if _, err := mail.ParseAddress(input.Email); err != nil {
		return nil, fmt.Errorf("invalid email format")
	}
	// Require a real-looking domain: at least one dot, TLD >= 2 chars, no consecutive dots
	parts := strings.SplitN(input.Email, "@", 2)
	if len(parts) != 2 || !emailDomainRe.MatchString(parts[1]) {
		return nil, fmt.Errorf("invalid email domain")
	}
	// DNS check: the domain must be able to receive mail (MX, or an A/AAAA
	// fallback). Resolver failures are not treated as a missing domain.
	if err := checkEmailDomain(s.mxCheckMode(), parts[1]); err != nil {
		return nil, err
	}
	if !rbac.ValidOrgRole(input.OrgRole) {
		return nil, fmt.Errorf("invalid org_role: %s", input.OrgRole)
	}

	// Validate allowed_auth: default to ["any"] if empty/nil
	allowedAuth := input.AllowedAuth
	if len(allowedAuth) == 0 {
		allowedAuth = []string{"any"}
	}
	if err := s.validateAllowedAuth(ctx, allowedAuth); err != nil {
		return nil, err
	}

	// Validate team_assignments
	if err := s.validateTeamAssignments(ctx, orgID, input.TeamAssignments); err != nil {
		return nil, err
	}

	// Inviting someone who is already a member would let the invite's role
	// silently overwrite nothing (AcceptInvite keeps the existing membership)
	// while still mailing them; reject it up front.
	if member, err := s.isOrgMember(ctx, orgID, input.Email); err != nil {
		return nil, err
	} else if member {
		return nil, fmt.Errorf("user is already a member of this organization")
	}

	b := make([]byte, 32)
	rand.Read(b)
	token := hex.EncodeToString(b)

	var teamID *uuid.UUID
	if input.TeamID != nil {
		id, err := uuid.Parse(*input.TeamID)
		if err != nil {
			return nil, fmt.Errorf("invalid team_id")
		}
		teamID = &id

		// Validate team belongs to this org
		team, err := s.teamRepo.GetByID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("team not found")
		}
		if team.OrgID != orgID {
			return nil, fmt.Errorf("team does not belong to this organization")
		}

		if team.IsArchived {
			return nil, fmt.Errorf("team %s is archived", id)
		}

		// Default team_role to "member" when team_id is provided but team_role is nil
		if input.TeamRole == nil {
			defaultRole := "member"
			input.TeamRole = &defaultRole
		} else if !rbac.ValidTeamRole(*input.TeamRole) {
			return nil, fmt.Errorf("invalid team_role: %s", *input.TeamRole)
		}
		// The invite hands out this team role on acceptance, so the inviter
		// must be allowed to grant it directly.
		if err := s.requireCanGrantTeamRole(ctx, orgID, id, *input.TeamRole); err != nil {
			return nil, err
		}
	}

	invite := &domain.Invite{
		ID:          uuid.New(),
		OrgID:       orgID,
		TeamID:      teamID,
		Email:       input.Email,
		OrgRole:     input.OrgRole,
		AllowedAuth: allowedAuth,
		TeamRole:    input.TeamRole,
		Token:       token,
		InvitedBy:   &inviterID,
		ExpiresAt:   time.Now().Add(s.inviteExpiry),
	}

	// One transaction persists the invite and its team assignments. A
	// pending invite to this org is never replaced: re-creating it dropped
	// its team assignments and allowed sign-in methods without a word.
	// Resending re-issues it with everything on it; revoking clears the way
	// for a new one. An expired invite is dead and is removed.
	//
	// Locks follow the global order (see lockScope): the per-address invite
	// lock, then LockUserAccess of whoever sent the expired invites about to
	// be removed, since deleting that account clears invited_by on the same
	// rows, then the rows. A deadlock or serialization failure runs the
	// whole transaction again.
	err := withTxRetry(ctx, s.pool, func(tx pgx.Tx) error {
		invite.TeamAssignments = nil
		orgRepoTx := s.orgRepo.WithTx(tx)
		if err := orgRepoTx.LockInviteAddress(ctx, orgID, input.Email); err != nil {
			return err
		}
		pending, err := orgRepoTx.HasPendingInvite(ctx, orgID, input.Email)
		if err != nil {
			return err
		}
		if pending {
			return ErrInviteAlreadyPending
		}
		senders, err := orgRepoTx.ExpiredInviteSenders(ctx, orgID, []string{input.Email})
		if err != nil {
			return err
		}
		if err := lockUserAccess(ctx, tx, senders...); err != nil {
			return err
		}
		if err := orgRepoTx.DeleteExpiredInvitesByEmail(ctx, orgID, input.Email, senders); err != nil {
			return err
		}
		if err := orgRepoTx.CreateInvite(ctx, invite); err != nil {
			return inviterGone(err)
		}
		if len(input.TeamAssignments) > 0 {
			if err := orgRepoTx.CreateInviteTeamAssignments(ctx, invite.ID, input.TeamAssignments); err != nil {
				return fmt.Errorf("create team assignments: %w", err)
			}
			invite.TeamAssignments = input.TeamAssignments
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	s.sendInviteEmail(orgID, input.Email, token)

	return invite, nil
}

// inviterGone maps the foreign-key failure of an invite whose sender's
// account was deleted meanwhile to ErrInviterGone.
func inviterGone(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "invites_invited_by_fkey" {
		return ErrInviterGone
	}
	return err
}

// sendInviteEmail mails the accept link for token. The request context is
// cancelled as soon as the response is written, so the task works on its own
// context with its own bound; using the request context made the org lookup
// fail (empty org name in the invite) whenever the response won the race.
// bgtask lets shutdown wait for the send instead of closing the database
// under it.
func (s *OrgService) sendInviteEmail(orgID uuid.UUID, email, token string) {
	bgtask.Go("invite-email", func(taskCtx context.Context) {
		bg, cancel := context.WithTimeout(taskCtx, mailer.DefaultSendTimeout+10*time.Second)
		defer cancel()
		orgName := ""
		if org, err := s.orgRepo.GetByID(bg, orgID); err == nil {
			orgName = org.Name
		}
		acceptURL := fmt.Sprintf("%s/invite?token=%s", s.baseURL, token)
		if err := s.mailer.SendContext(bg, email, "You've been invited", "invite.html", map[string]string{
			"OrgName":     orgName,
			"InviterName": "A team member",
			"AcceptURL":   acceptURL,
			"ExpiresIn":   mailer.HumanDuration(s.inviteExpiry),
		}); err != nil {
			slog.Error("failed to send invite email", "error", err)
		}
	})
}

// GetPendingInvite returns a pending invite of orgID, or not found.
func (s *OrgService) GetPendingInvite(ctx context.Context, orgID, inviteID uuid.UUID) (*domain.Invite, error) {
	inv, err := s.orgRepo.GetInviteInOrg(ctx, orgID, inviteID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("invite not found")
		}
		return nil, err
	}
	if inv.AcceptedAt != nil {
		return nil, notFound("invite not found")
	}
	return inv, nil
}

// ResendInvite re-issues a pending invite with a fresh token and expiry and
// mails it again. Unlike re-creating it, every field is kept: org role, team
// assignments (and the legacy single team) and allowed_auth. The invite is
// re-validated as if it were being created now: its teams must still be in
// the org and not archived, the caller in ctx must be allowed to grant each
// team role, and the invitee must not have joined meanwhile. The caller's
// right to grant the org role is checked by the handler.
func (s *OrgService) ResendInvite(ctx context.Context, orgID, inviteID, actorID uuid.UUID) (*domain.Invite, error) {
	inv, err := s.GetPendingInvite(ctx, orgID, inviteID)
	if err != nil {
		return nil, err
	}
	if member, err := s.isOrgMember(ctx, orgID, inv.Email); err != nil {
		return nil, err
	} else if member {
		return nil, fmt.Errorf("user is already a member of this organization")
	}
	if err := s.validateAllowedAuth(ctx, inv.AllowedAuth); err != nil {
		return nil, err
	}
	assignments, err := s.orgRepo.GetInviteTeamAssignments(ctx, inv.ID)
	if err != nil {
		return nil, err
	}
	if err := s.validateTeamAssignments(ctx, orgID, assignments); err != nil {
		return nil, err
	}
	if inv.TeamID != nil {
		team, err := s.teamRepo.GetByID(ctx, *inv.TeamID)
		if err != nil || team.OrgID != orgID {
			return nil, fmt.Errorf("team %s does not belong to this organization", *inv.TeamID)
		}
		if team.IsArchived {
			return nil, fmt.Errorf("team %s is archived", *inv.TeamID)
		}
		role := "member"
		if inv.TeamRole != nil {
			role = *inv.TeamRole
		}
		if err := s.requireCanGrantTeamRole(ctx, orgID, *inv.TeamID, role); err != nil {
			return nil, err
		}
	}

	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("generate invite token: %w", err)
	}
	token := hex.EncodeToString(b)
	expiresAt := time.Now().Add(s.inviteExpiry)
	if err := s.orgRepo.RefreshInvite(ctx, orgID, inv.ID, token, expiresAt, actorID); err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("invite not found")
		}
		return nil, err
	}
	inv.ExpiresAt = expiresAt
	inv.InvitedBy = &actorID
	inv.TeamAssignments = assignments
	if inv.TeamAssignments == nil {
		inv.TeamAssignments = []domain.InviteTeamAssign{}
	}

	s.sendInviteEmail(orgID, inv.Email, token)
	return inv, nil
}

// AcceptInviteResult holds the result of accepting an invite, including optional team info.
type AcceptInviteResult struct {
	OrgID           uuid.UUID                 `json:"org_id"`
	OrgName         string                    `json:"org_name"`
	TeamID          *uuid.UUID                `json:"team_id,omitempty"`
	TeamName        string                    `json:"team_name,omitempty"`
	TeamRole        string                    `json:"team_role,omitempty"`
	TeamAssignments []domain.InviteTeamAssign `json:"team_assignments,omitempty"`
}

func (s *OrgService) AcceptInvite(ctx context.Context, token string, userID uuid.UUID, userEmail string) (*AcceptInviteResult, error) {
	invite, err := s.orgRepo.GetInviteByToken(ctx, token)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, fmt.Errorf("invite not found")
		}
		return nil, err
	}

	// Idempotent: already accepted
	if invite.AcceptedAt != nil {
		orgName := ""
		if org, err := s.orgRepo.GetByID(ctx, invite.OrgID); err == nil {
			orgName = org.Name
		}
		return &AcceptInviteResult{OrgID: invite.OrgID, OrgName: orgName}, nil
	}

	if time.Now().After(invite.ExpiresAt) {
		return nil, fmt.Errorf("invite expired")
	}

	// Security: verify the accepting user's email matches the invite
	if !strings.EqualFold(invite.Email, userEmail) {
		slog.Warn("invite email mismatch",
			"invite_email", invite.Email,
			"user_email", userEmail,
			"user_id", userID,
			"invite_id", invite.ID,
		)
		return nil, fmt.Errorf("email mismatch: this invite was sent to a different email address")
	}

	// Each invite carries its own org's allowed sign-in methods. They used to
	// be checked only when an account was created, so an account made
	// through one org's invite (or before any invite) could accept another
	// org's invite that excludes the way it signs in.
	if err := s.checkInviteSignInMethods(ctx, invite, userID); err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	orgRepoTx := s.orgRepo.WithTx(tx)
	teamRepoTx := s.teamRepo.WithTx(tx)

	membership := &domain.OrgMembership{
		ID:     uuid.New(),
		UserID: userID,
		OrgID:  invite.OrgID,
		Role:   invite.OrgRole,
	}

	// ON CONFLICT DO NOTHING: an existing member just has the invite marked
	// accepted. (Ignoring a unique-violation error here used to abort the
	// whole transaction, so the commit below failed.)
	if _, err := orgRepoTx.CreateMembershipIfAbsent(ctx, membership); err != nil {
		return nil, err
	}

	// Multi-team assignment processing
	var resultTeamID *uuid.UUID
	var resultTeamName string
	var resultTeamRole string
	var resultAssignments []domain.InviteTeamAssign

	// Fetch invite_team_assignments
	assignments, assignErr := orgRepoTx.GetInviteTeamAssignments(ctx, invite.ID)
	if assignErr == nil && len(assignments) > 0 {
		// Prefer team_assignments over legacy fields
		for _, a := range assignments {
			team, err := teamRepoTx.GetByID(ctx, a.TeamID)
			if err != nil {
				if errors.Is(err, postgres.ErrNotFound) {
					slog.Warn("team not found during invite acceptance, skipping team assignment",
						"team_id", a.TeamID, "invite_id", invite.ID, "user_id", userID)
				} else {
					return nil, fmt.Errorf("look up team: %w", err)
				}
				continue
			}
			if team.OrgID != invite.OrgID {
				// The team moved to another org after the invite was made:
				// joining it would make the invitee a member of a team in an
				// org they do not belong to.
				slog.Warn("team no longer belongs to the invite's org, skipping team assignment",
					"team_id", a.TeamID, "invite_id", invite.ID, "user_id", userID)
				continue
			}
			if team.IsArchived {
				slog.Warn("team is archived during invite acceptance, skipping team assignment",
					"team_id", a.TeamID, "team_name", team.Name, "invite_id", invite.ID, "user_id", userID)
				continue
			}
			tm := &domain.TeamMembership{
				ID:     uuid.New(),
				UserID: userID,
				TeamID: a.TeamID,
				Role:   a.TeamRole,
			}
			if _, err := teamRepoTx.CreateMembershipIfAbsent(ctx, tm); err != nil {
				return nil, fmt.Errorf("create team membership: %w", err)
			}
			resultAssignments = append(resultAssignments, domain.InviteTeamAssign{
				TeamID:   a.TeamID,
				TeamRole: a.TeamRole,
				TeamName: team.Name,
			})
		}
	} else if invite.TeamID != nil {
		// Backward compat: use legacy single-team field
		team, err := teamRepoTx.GetByID(ctx, *invite.TeamID)
		if err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				slog.Warn("team not found during invite acceptance, skipping team assignment",
					"team_id", invite.TeamID, "invite_id", invite.ID, "user_id", userID)
			} else {
				return nil, fmt.Errorf("look up team: %w", err)
			}
		} else if team.OrgID != invite.OrgID {
			slog.Warn("team no longer belongs to the invite's org, skipping team assignment",
				"team_id", invite.TeamID, "invite_id", invite.ID, "user_id", userID)
		} else if team.IsArchived {
			slog.Warn("team is archived during invite acceptance, skipping team assignment",
				"team_id", invite.TeamID, "team_name", team.Name, "invite_id", invite.ID, "user_id", userID)
		} else {
			role := "member"
			if invite.TeamRole != nil {
				role = *invite.TeamRole
			}
			tm := &domain.TeamMembership{
				ID:     uuid.New(),
				UserID: userID,
				TeamID: *invite.TeamID,
				Role:   role,
			}
			if _, err := teamRepoTx.CreateMembershipIfAbsent(ctx, tm); err != nil {
				return nil, fmt.Errorf("create team membership: %w", err)
			}
			resultTeamID = invite.TeamID
			resultTeamName = team.Name
			resultTeamRole = role
		}
	}

	// Auto-verify email: the user proved ownership by clicking the invite link
	if s.userRepo != nil {
		userRepoTx := s.userRepo.WithTx(tx)
		invitedUser, err := userRepoTx.GetByID(ctx, userID)
		if err == nil && !invitedUser.EmailVerified {
			invitedUser.EmailVerified = true
			if err := userRepoTx.Update(ctx, invitedUser); err != nil {
				slog.Error("failed to auto-verify email on invite acceptance", "user_id", userID, "error", err)
			} else {
				slog.Info("auto-verified email on invite acceptance", "user_id", userID, "email", userEmail)
			}
		}
	}

	if err := orgRepoTx.MarkInviteAccepted(ctx, invite.ID); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	orgName := ""
	if org, err := s.orgRepo.GetByID(ctx, invite.OrgID); err == nil {
		orgName = org.Name
	}
	return &AcceptInviteResult{
		OrgID:           invite.OrgID,
		OrgName:         orgName,
		TeamID:          resultTeamID,
		TeamName:        resultTeamName,
		TeamRole:        resultTeamRole,
		TeamAssignments: resultAssignments,
	}, nil
}

// RevokeInvite deletes an invite of orgID and returns it. An invite of another
// org is reported as not found: it is neither deleted nor disclosed.
func (s *OrgService) RevokeInvite(ctx context.Context, orgID, inviteID uuid.UUID) (*domain.Invite, error) {
	inv, err := s.orgRepo.GetInviteInOrg(ctx, orgID, inviteID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("invite not found")
		}
		return nil, err
	}
	if err := s.orgRepo.DeleteInvite(ctx, orgID, inviteID); err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("invite not found")
		}
		return nil, err
	}
	return inv, nil
}

func (s *OrgService) PreviewInvite(ctx context.Context, token string) (map[string]any, error) {
	invite, err := s.orgRepo.GetInviteByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if invite.AcceptedAt != nil {
		return nil, fmt.Errorf("invite already accepted")
	}
	if time.Now().After(invite.ExpiresAt) {
		return nil, fmt.Errorf("invite expired")
	}
	orgName := ""
	if org, err := s.orgRepo.GetByID(ctx, invite.OrgID); err == nil {
		orgName = org.Name
	}
	result := map[string]any{
		"email":    invite.Email,
		"org_name": orgName,
		"org_role": invite.OrgRole,
	}

	// Include allowed_auth in preview
	allowedAuth := invite.AllowedAuth
	if len(allowedAuth) == 0 {
		allowedAuth = []string{"any"}
	}
	result["allowed_auth"] = allowedAuth

	// Include team assignment details
	assignments, err := s.orgRepo.GetInviteTeamAssignments(ctx, invite.ID)
	if err == nil && len(assignments) > 0 {
		result["team_assignments"] = assignments
	} else if invite.TeamID != nil {
		// Legacy single-team fallback
		team, err := s.teamRepo.GetByID(ctx, *invite.TeamID)
		if err == nil {
			result["team_name"] = team.Name
			if invite.TeamRole != nil {
				result["team_role"] = *invite.TeamRole
			}
		}
	}
	return result, nil
}

func (s *OrgService) GetMembership(ctx context.Context, userID, orgID uuid.UUID) (*domain.OrgMembership, error) {
	return s.orgRepo.GetMembership(ctx, userID, orgID)
}

func (s *OrgService) SearchMembers(ctx context.Context, orgID uuid.UUID, query string, excludeTeamID *uuid.UUID) ([]domain.OrgMemberSuggestion, error) {
	if query == "" {
		return []domain.OrgMemberSuggestion{}, nil
	}
	return s.orgRepo.SearchMembers(ctx, orgID, query, excludeTeamID, 10)
}

func (s *OrgService) ListAll(ctx context.Context, page, perPage int) ([]domain.Organization, int, error) {
	return s.orgRepo.ListAll(ctx, page, perPage)
}

func (s *OrgService) ListPendingInvites(ctx context.Context, orgID uuid.UUID) ([]domain.Invite, error) {
	invites, err := s.orgRepo.ListPendingInvites(ctx, orgID)
	if err != nil {
		return nil, err
	}

	// Enrich invites with team names
	teamNames := make(map[uuid.UUID]string)
	for i := range invites {
		if invites[i].TeamID != nil {
			tid := *invites[i].TeamID
			if _, ok := teamNames[tid]; !ok {
				team, err := s.teamRepo.GetByID(ctx, tid)
				if err == nil {
					teamNames[tid] = team.Name
				}
			}
			if name, ok := teamNames[tid]; ok {
				invites[i].TeamName = name
			}
		}
	}

	return invites, nil
}

// ── Bulk Invites ──

// BulkInviteMembers creates multiple invites in a single operation with shared configuration.
func (s *OrgService) BulkInviteMembers(ctx context.Context, orgID uuid.UUID, input domain.BulkInviteMemberInput, inviterID uuid.UUID) (*domain.BulkInviteResult, error) {
	if len(input.Emails) > 100 {
		return nil, fmt.Errorf("bulk invite request cannot exceed 100 emails")
	}

	if !rbac.ValidOrgRole(input.OrgRole) {
		return nil, fmt.Errorf("invalid org_role: %s", input.OrgRole)
	}

	// Default allowed_auth
	allowedAuth := input.AllowedAuth
	if len(allowedAuth) == 0 {
		allowedAuth = []string{"any"}
	}

	// Validate shared config once
	if err := s.validateAllowedAuth(ctx, allowedAuth); err != nil {
		return nil, err
	}
	if err := s.validateTeamAssignments(ctx, orgID, input.TeamAssignments); err != nil {
		return nil, err
	}

	result := &domain.BulkInviteResult{
		Skipped: []domain.BulkInviteSkipped{},
		Failed:  []domain.BulkInviteFailed{},
	}

	// Phase 1: Validate ALL emails upfront
	mxMode := s.mxCheckMode()
	seen := make(map[string]bool)
	var validEmails []string
	for _, rawEmail := range input.Emails {
		email := domain.NormalizeEmail(rawEmail)
		if email == "" {
			continue // skip blank lines
		}

		// Deduplicate within the request
		if seen[email] {
			result.Skipped = append(result.Skipped, domain.BulkInviteSkipped{Email: email, Reason: "duplicate_in_request"})
			continue
		}
		seen[email] = true

		// RFC email validation
		if _, err := mail.ParseAddress(email); err != nil {
			result.Failed = append(result.Failed, domain.BulkInviteFailed{Email: email, Reason: "invalid email format"})
			continue
		}

		// Domain validation
		parts := strings.SplitN(email, "@", 2)
		if len(parts) != 2 || !emailDomainRe.MatchString(parts[1]) {
			result.Failed = append(result.Failed, domain.BulkInviteFailed{Email: email, Reason: "invalid email domain"})
			continue
		}

		// DNS check (resolver failures are not a missing domain; see
		// checkEmailDomain)
		if err := checkEmailDomain(mxMode, parts[1]); err != nil {
			result.Failed = append(result.Failed, domain.BulkInviteFailed{Email: email, Reason: err.Error()})
			continue
		}

		// Check if already a member
		member, err := s.isOrgMember(ctx, orgID, email)
		if err != nil {
			return nil, err
		}
		if member {
			result.Skipped = append(result.Skipped, domain.BulkInviteSkipped{Email: email, Reason: "already_member"})
			continue
		}

		// An existing pending invite to this org is kept, with its team
		// assignments; resend it to re-issue the link.
		if s.hasPendingInvite(ctx, orgID, email) {
			result.Skipped = append(result.Skipped, domain.BulkInviteSkipped{Email: email, Reason: BulkReasonAlreadyInvited})
			continue
		}

		validEmails = append(validEmails, email)
	}

	// Phase 2: Create all valid invites in a single transaction. Locks
	// follow the global order (see InviteMember): every address lock, in
	// address order so two bulk invites cannot deadlock on them, then
	// LockUserAccess of the senders of the expired invites to be removed,
	// then the rows. A deadlock or serialization failure in any row runs
	// the whole transaction again, its outcomes recorded afresh.
	slices.Sort(validEmails)
	skippedBefore, failedBefore := len(result.Skipped), len(result.Failed)
	var createdTokens []struct {
		email string
		token string
	}
	err := withTxRetry(ctx, s.pool, func(tx pgx.Tx) error {
		result.Skipped, result.Failed = result.Skipped[:skippedBefore], result.Failed[:failedBefore]
		result.Created = 0
		createdTokens = nil

		repo := s.orgRepo.WithTx(tx)
		for _, email := range validEmails {
			if err := repo.LockInviteAddress(ctx, orgID, email); err != nil {
				return err
			}
		}
		senders, err := repo.ExpiredInviteSenders(ctx, orgID, validEmails)
		if err != nil {
			return err
		}
		if err := lockUserAccess(ctx, tx, senders...); err != nil {
			return err
		}

		for _, email := range validEmails {
			outcome, token, err := s.createBulkInvite(ctx, tx, orgID, email, input, allowedAuth, inviterID, senders)
			switch {
			case postgres.IsRetryableConflict(err):
				return err
			case err != nil:
				slog.Error("bulk invite: failed to create invite", "org_id", orgID, "email", email, "error", err)
				result.Failed = append(result.Failed, domain.BulkInviteFailed{Email: email, Reason: outcome})
				continue
			case outcome != "":
				result.Skipped = append(result.Skipped, domain.BulkInviteSkipped{Email: email, Reason: outcome})
				continue
			}
			createdTokens = append(createdTokens, struct {
				email string
				token string
			}{email: email, token: token})
			result.Created++
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("create bulk invites: %w", err)
	}

	// Phase 3: Send invite emails asynchronously
	bgtask.Go("bulk-invite-email", func(bg context.Context) {
		// Detached from the request (see InviteMember); each send below is
		// bounded individually by the mailer's own timeouts.
		orgName := ""
		lookupCtx, cancel := context.WithTimeout(bg, 10*time.Second)
		if org, err := s.orgRepo.GetByID(lookupCtx, orgID); err == nil {
			orgName = org.Name
		}
		cancel()
		for _, ct := range createdTokens {
			acceptURL := fmt.Sprintf("%s/invite?token=%s", s.baseURL, ct.token)
			if err := s.mailer.SendContext(bg, ct.email, "You've been invited", "invite.html", map[string]string{
				"OrgName":     orgName,
				"InviterName": "A team member",
				"AcceptURL":   acceptURL,
				"ExpiresIn":   mailer.HumanDuration(s.inviteExpiry),
			}); err != nil {
				slog.Error("failed to send bulk invite email", "email", ct.email, "error", err)
			}
		}
	})

	return result, nil
}

// ── Invite Revocation Cascade ──

// CascadeTeamInviteRevocation handles invite cleanup when a team is archived or deleted.
// It auto-revokes invites that only reference the given team, and removes the team assignment
// from invites that reference multiple teams.
func (s *OrgService) CascadeTeamInviteRevocation(ctx context.Context, teamID uuid.UUID) error {
	// Find all pending invites with team assignments referencing this team
	affectedInvites, err := s.orgRepo.FindPendingInvitesWithTeamAssignment(ctx, teamID)
	if err != nil {
		return fmt.Errorf("find affected invites: %w", err)
	}

	for _, invite := range affectedInvites {
		assignmentCount, err := s.orgRepo.CountInviteTeamAssignments(ctx, invite.ID)
		if err != nil {
			slog.Error("failed to count invite assignments", "invite_id", invite.ID, "error", err)
			continue
		}

		if assignmentCount <= 1 {
			// This invite ONLY references the archived/deleted team — auto-revoke the entire invite
			if err := s.orgRepo.DeleteInvite(ctx, invite.OrgID, invite.ID); err != nil {
				slog.Error("failed to auto-revoke invite", "invite_id", invite.ID, "error", err)
				continue
			}
			slog.Info("auto-revoked invite due to team archive/delete",
				"invite_id", invite.ID, "email", invite.Email, "team_id", teamID)
		} else {
			// Invite has multiple team assignments — remove only the assignment for this team
			if err := s.orgRepo.DeleteInviteTeamAssignment(ctx, invite.ID, teamID); err != nil {
				slog.Error("failed to remove team assignment from invite",
					"invite_id", invite.ID, "team_id", teamID, "error", err)
				continue
			}
			slog.Info("removed team assignment from invite due to team archive/delete",
				"invite_id", invite.ID, "email", invite.Email, "team_id", teamID,
				"remaining_assignments", assignmentCount-1)
		}
	}

	// Also handle legacy invites that use the old team_id column directly
	if err := s.orgRepo.RevokePendingInvitesByLegacyTeamID(ctx, teamID); err != nil {
		slog.Error("failed to revoke legacy team invites", "team_id", teamID, "error", err)
	}

	return nil
}

// ── Validation Helpers ──

// validateAllowedAuth validates the allowed_auth array values.
func (s *OrgService) validateAllowedAuth(ctx context.Context, allowedAuth []string) error {
	if len(allowedAuth) == 0 {
		return nil
	}

	hasAny := false
	for _, a := range allowedAuth {
		if a == "any" {
			hasAny = true
		}
	}

	// If "any" is present, it must be the sole element
	if hasAny && len(allowedAuth) > 1 {
		return fmt.Errorf("allowed_auth: \"any\" must be the only element when present")
	}

	if hasAny {
		return nil
	}

	var invalidValues []string
	for _, a := range allowedAuth {
		if a == "password" {
			continue
		}
		if strings.HasPrefix(a, "sso:") {
			providerName := strings.TrimPrefix(a, "sso:")
			if providerName == "" {
				invalidValues = append(invalidValues, a)
				continue
			}
			if s.ssoProviderRepo != nil {
				provider, err := s.ssoProviderRepo.GetByName(ctx, providerName)
				if err != nil {
					invalidValues = append(invalidValues, a)
					continue
				}
				if !provider.Enabled {
					invalidValues = append(invalidValues, a+" (disabled)")
					continue
				}
			}
			continue
		}
		invalidValues = append(invalidValues, a)
	}

	if len(invalidValues) > 0 {
		return fmt.Errorf("invalid allowed_auth values: %s", strings.Join(invalidValues, ", "))
	}
	return nil
}

// validateTeamAssignments validates team assignments for an invite: each team
// exists in orgID and is not archived, each role exists, and the caller in ctx
// may grant each role in its team.
func (s *OrgService) validateTeamAssignments(ctx context.Context, orgID uuid.UUID, assignments []domain.InviteTeamAssign) error {
	if len(assignments) == 0 {
		return nil
	}

	seen := make(map[uuid.UUID]bool)
	for _, a := range assignments {
		// Check for duplicate team_id
		if seen[a.TeamID] {
			return fmt.Errorf("duplicate team_id in team_assignments: %s", a.TeamID)
		}
		seen[a.TeamID] = true

		// Validate team exists and belongs to org
		team, err := s.teamRepo.GetByID(ctx, a.TeamID)
		if err != nil {
			return fmt.Errorf("team not found: %s", a.TeamID)
		}
		if team.OrgID != orgID {
			return fmt.Errorf("team %s does not belong to this organization", a.TeamID)
		}
		if team.IsArchived {
			return fmt.Errorf("team %s is archived", a.TeamID)
		}

		// Validate team_role
		role := a.TeamRole
		if role == "" {
			role = "member"
		}
		if !rbac.ValidTeamRole(role) {
			return fmt.Errorf("invalid team_role: %s", role)
		}
		// The invite hands this role out on acceptance without any further
		// check, so the inviter must be allowed to grant it directly: their
		// own team rank, unless their org role holds org.teams.manage.
		if err := s.requireCanGrantTeamRole(ctx, orgID, a.TeamID, role); err != nil {
			return err
		}
	}
	return nil
}

// isOrgMember checks if an email belongs to an existing org member. A
// lookup that failed is returned as an error, not read as "not a member".
func (s *OrgService) isOrgMember(ctx context.Context, orgID uuid.UUID, email string) (bool, error) {
	if s.userRepo == nil {
		return false, nil
	}
	user, err := s.userRepo.GetByEmail(ctx, email)
	if errors.Is(err, postgres.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up invitee: %w", err)
	}
	_, err = s.orgRepo.GetMembership(ctx, user.ID, orgID)
	if errors.Is(err, postgres.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("look up invitee membership: %w", err)
	}
	return true, nil
}

// checkInviteSignInMethods refuses an invite whose allowed_auth names
// specific sign-in methods when the accepting account can use none of them.
func (s *OrgService) checkInviteSignInMethods(ctx context.Context, invite *domain.Invite, userID uuid.UUID) error {
	if inviteAllowsAnyMethod(invite.AllowedAuth) || s.userRepo == nil {
		return nil
	}
	methods, err := s.userRepo.SignInMethods(ctx, userID)
	if err != nil {
		return err
	}
	if inviteAllowsOneOf(invite.AllowedAuth, methods) {
		return nil
	}
	return fmt.Errorf("this invite requires signing in with %s; add one of these sign-in methods to your account (link the SSO provider from your profile, or set a password) and accept the invite again",
		strings.Join(invite.AllowedAuth, " or "))
}

// inviteAllowsAnyMethod reports whether allowed_auth places no restriction.
func inviteAllowsAnyMethod(allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if a == "any" {
			return true
		}
	}
	return false
}

// inviteAllowsOneOf reports whether any of the user's methods is allowed.
func inviteAllowsOneOf(allowed, methods []string) bool {
	for _, a := range allowed {
		for _, m := range methods {
			if a == m {
				return true
			}
		}
	}
	return false
}

// hasPendingInvite reports whether the address has a pending invite to this
// org. It looks at the org's own invites: a newer invite to another org must
// not hide this one (which then got silently replaced by a bulk invite).
// A lookup error counts as pending, so the caller skips rather than risk
// replacing an invite.
func (s *OrgService) hasPendingInvite(ctx context.Context, orgID uuid.UUID, email string) bool {
	pending, err := s.orgRepo.HasPendingInvite(ctx, orgID, email)
	if err != nil {
		slog.Error("pending invite lookup failed", "org_id", orgID, "error", err)
		return true
	}
	return pending
}

// Bulk-invite row outcomes (BulkInviteSkipped.Reason / BulkInviteFailed.Reason).
const (
	BulkReasonAlreadyInvited = "already_invited"
	bulkReasonCreateFailed   = "failed to create invite"
	bulkReasonTeamsFailed    = "failed to create team assignments"
)

// createBulkInvite creates one bulk-invite row inside its own savepoint, so a
// failure rolls back only this row instead of aborting the whole
// transaction (after which every later row failed too). It returns a skip
// reason (and no error) when the address already has a pending invite to the
// org, re-checked under the per-address lock because one may have been
// created since the up-front check; the existing invite and its team
// assignments are kept. On error the returned string is the failure reason.
//
// lockedSenders are the senders of the expired invites whose LockUserAccess
// the caller holds; only their expired invites are removed.
func (s *OrgService) createBulkInvite(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, email string, input domain.BulkInviteMemberInput, allowedAuth []string, inviterID uuid.UUID, lockedSenders []uuid.UUID) (outcome, token string, err error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return bulkReasonCreateFailed, "", err
	}
	defer sp.Rollback(ctx) //nolint:errcheck // no-op after Commit
	repo := s.orgRepo.WithTx(sp)

	if err := repo.LockInviteAddress(ctx, orgID, email); err != nil {
		return bulkReasonCreateFailed, "", err
	}
	pending, err := repo.HasPendingInvite(ctx, orgID, email)
	if err != nil {
		return bulkReasonCreateFailed, "", err
	}
	if pending {
		return BulkReasonAlreadyInvited, "", nil
	}
	if err := repo.DeleteExpiredInvitesByEmail(ctx, orgID, email, lockedSenders); err != nil {
		return bulkReasonCreateFailed, "", err
	}

	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return bulkReasonCreateFailed, "", err
	}
	token = hex.EncodeToString(b)
	invite := &domain.Invite{
		ID:          uuid.New(),
		OrgID:       orgID,
		Email:       email,
		OrgRole:     input.OrgRole,
		AllowedAuth: allowedAuth,
		Token:       token,
		InvitedBy:   &inviterID,
		ExpiresAt:   time.Now().Add(s.inviteExpiry),
	}
	if err := repo.CreateInvite(ctx, invite); err != nil {
		return bulkReasonCreateFailed, "", inviterGone(err)
	}
	if len(input.TeamAssignments) > 0 {
		if err := repo.CreateInviteTeamAssignments(ctx, invite.ID, input.TeamAssignments); err != nil {
			return bulkReasonTeamsFailed, "", err
		}
	}
	if err := sp.Commit(ctx); err != nil {
		return bulkReasonCreateFailed, "", err
	}
	return "", token, nil
}

// validateLogoURL constrains org branding to an https image URL.
//
// This was previously unvalidated, and the field is rendered as the src of an
// <img> in the sidebar for every member of the org. https only, because the
// logo loads on an authenticated page and a plain-http subresource would both
// warn and leak the request over the wire. Credentials in the URL are
// rejected: they would be handed to the remote host and shown in the settings
// form to every admin who opens it.
func validateLogoURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid logo URL")
	}
	if u.Scheme != "https" {
		return fmt.Errorf("logo URL must use https")
	}
	if u.Host == "" {
		return fmt.Errorf("logo URL must have a host")
	}
	if u.User != nil {
		return fmt.Errorf("logo URL must not contain credentials")
	}
	return nil
}
