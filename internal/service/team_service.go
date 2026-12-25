package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

type TeamService struct {
	accessHook

	pool        TxBeginner
	teamRepo    *postgres.TeamRepo
	orgRepo     *postgres.OrgRepo
	userRepo    *postgres.UserRepo
	counterRepo *postgres.CounterRepo
	cfg         *config.Config
	orgSvc      *OrgService

	// Optional: when set, members who leave or are removed from a team (and
	// teams that are transferred away) have their inboxes on the team's
	// assignments expired, and the SMTP routing keys dropped.
	inboxRepo      *postgres.InboxRepo
	redisInboxRepo RedisInboxDeleter
}

func NewTeamService(pool TxBeginner, teamRepo *postgres.TeamRepo, orgRepo *postgres.OrgRepo, userRepo *postgres.UserRepo, counterRepo *postgres.CounterRepo, cfg *config.Config) *TeamService {
	return &TeamService{pool: pool, teamRepo: teamRepo, orgRepo: orgRepo, userRepo: userRepo, counterRepo: counterRepo, cfg: cfg}
}

// SetOrgService sets the OrgService reference for invite revocation cascade.
// This is called after both services are created to break the circular dependency.
func (s *TeamService) SetOrgService(orgSvc *OrgService) {
	s.orgSvc = orgSvc
}

// SetInboxDeps wires the repositories used to expire inboxes when a member
// loses access to a team.
func (s *TeamService) SetInboxDeps(inboxRepo *postgres.InboxRepo, redis RedisInboxDeleter) {
	s.inboxRepo = inboxRepo
	s.redisInboxRepo = redis
}

var teamSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func teamSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = teamSlugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "team"
	}
	return s
}

func (s *TeamService) validateDefaultInboxTTL(ttl string, maxTTL string) error {
	d, err := time.ParseDuration(ttl)
	if err != nil {
		return fmt.Errorf("invalid default_inbox_ttl: must be a valid Go duration (e.g. \"1h\", \"24h\")")
	}
	if maxTTL != "" {
		maxD, err := time.ParseDuration(maxTTL)
		if err == nil && d > maxD {
			return fmt.Errorf("default_inbox_ttl exceeds max_inbox_ttl (%s)", maxTTL)
		}
	}
	return nil
}

func (s *TeamService) validateMaxInboxesPerDomain(n int) error {
	if n <= 0 {
		return fmt.Errorf("max_inboxes_per_domain must be a positive integer")
	}
	return nil
}

// orgMaxInboxTTL is the ceiling team TTL settings must respect: the org's
// max_inbox_ttl when set and valid, else the platform default (0 = none).
func (s *TeamService) orgMaxInboxTTL(org *domain.Organization) time.Duration {
	var platform time.Duration
	if s.cfg != nil {
		platform = s.cfg.RuntimeDefaults().MaxInboxTTL
	}
	if org != nil && org.Settings.MaxInboxTTL != nil {
		if d, err := time.ParseDuration(*org.Settings.MaxInboxTTL); err == nil && d > 0 {
			if platform > 0 && d > platform {
				return platform
			}
			return d
		}
	}
	return platform
}

// dropInboxKeys removes SMTP routing keys for expired inboxes. Failures are
// logged: the rows are already inactive, so SMTP rejects them regardless once
// the key's own TTL lapses.
func (s *TeamService) dropInboxKeys(ctx context.Context, addresses []string) {
	if s.redisInboxRepo == nil {
		return
	}
	for _, a := range addresses {
		if err := s.redisInboxRepo.Delete(ctx, a); err != nil {
			slog.Error("redis: failed to delete inbox address key", "address", a, "error", err)
		}
	}
}

// expireMemberInboxes expires the user's inboxes on the team's assignments
// inside tx and returns their addresses.
func (s *TeamService) expireMemberInboxes(ctx context.Context, tx pgx.Tx, userID, teamID uuid.UUID) ([]string, error) {
	if s.inboxRepo == nil {
		return nil, nil
	}
	addrs, err := s.inboxRepo.WithTx(tx).ExpireForUserInTeam(ctx, userID, teamID)
	if err != nil {
		return nil, fmt.Errorf("expire member inboxes: %w", err)
	}
	return addrs, nil
}

func (s *TeamService) CreateTeam(ctx context.Context, orgID uuid.UUID, input domain.CreateTeamInput, creatorID uuid.UUID) (*domain.CreateTeamResult, error) {
	if input.Name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if len(input.Name) > 100 {
		return nil, fmt.Errorf("name must be 100 characters or less")
	}

	org, err := s.orgRepo.GetByID(ctx, orgID)
	if err != nil {
		return nil, err
	}
	maxTeams := s.cfg.RuntimeDefaults().MaxTeams
	if org.Settings.MaxTeams != nil {
		maxTeams = *org.Settings.MaxTeams
	}

	slug := teamSlug(input.Name)
	team := &domain.Team{
		ID:          uuid.New(),
		OrgID:       orgID,
		Name:        input.Name,
		Slug:        slug,
		Description: input.Description,
	}

	var failedMembers []domain.BulkMemberFailed
	var failedDomains []domain.BulkDomainFailed
	assignedCount := 0
	err = withTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize team creation per org so the count-then-insert below
		// can't be raced past the limit.
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgTeams, orgID); err != nil {
			return err
		}
		teamRepoTx := s.teamRepo.WithTx(tx)
		count, err := teamRepoTx.CountByOrg(ctx, orgID)
		if err != nil {
			return err
		}
		if count >= maxTeams {
			return fmt.Errorf("team limit reached (%d)", maxTeams)
		}
		exists, err := teamRepoTx.ExistsByNameInOrg(ctx, orgID, input.Name)
		if err != nil {
			return fmt.Errorf("check team name: %w", err)
		}
		if exists {
			return fmt.Errorf("a team named \"%s\" already exists", input.Name)
		}

		// The slug is globally unique; on collision retry once with a random
		// suffix inside a savepoint so the outer transaction survives.
		if err := createInSavepoint(ctx, tx, func(sp pgx.Tx) error { return s.teamRepo.WithTx(sp).Create(ctx, team) }); err != nil {
			if !errors.Is(err, postgres.ErrConflict) {
				return err
			}
			b := make([]byte, 3)
			if _, err := rand.Read(b); err != nil {
				return fmt.Errorf("generate slug: %w", err)
			}
			team.Slug = slug + "-" + hex.EncodeToString(b)
			if err := teamRepoTx.Create(ctx, team); err != nil {
				return fmt.Errorf("team slug conflict: %w", err)
			}
		}

		membership := &domain.TeamMembership{ID: uuid.New(), UserID: creatorID, TeamID: team.ID, Role: rbac.TeamLead}
		if err := teamRepoTx.CreateMembership(ctx, membership); err != nil {
			return err
		}
		failedMembers = s.addInitialMembers(ctx, tx, orgID, team.ID, creatorID, input.Members)
		failedDomains, assignedCount = s.assignInitialDomains(ctx, tx, team.ID, orgID, input.Domains)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &domain.CreateTeamResult{Team: team, FailedMembers: failedMembers, FailedDomains: failedDomains, AssignedDomains: assignedCount}, nil
}

// createInSavepoint runs fn inside a savepoint of tx: a failure rolls back
// only fn's work and leaves tx usable, so per-item failures in a batch don't
// abort the whole transaction.
func createInSavepoint(ctx context.Context, tx pgx.Tx, fn func(sp pgx.Tx) error) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(sp); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	return sp.Commit(ctx)
}

func memberIdentifier(m domain.AddTeamMemberInput) string {
	if m.Email != "" {
		return m.Email
	}
	return m.UserID
}

func (s *TeamService) addInitialMembers(ctx context.Context, tx pgx.Tx, orgID, teamID, creatorID uuid.UUID, members []domain.AddTeamMemberInput) []domain.BulkMemberFailed {
	var failed []domain.BulkMemberFailed
	for _, m := range members {
		identifier := memberIdentifier(m)
		if !rbac.ValidTeamRole(m.Role) {
			failed = append(failed, domain.BulkMemberFailed{Identifier: identifier, Reason: fmt.Sprintf("invalid role: %s", m.Role)})
			continue
		}
		userID, identifier, err := s.resolveOrgMember(ctx, s.orgRepo.WithTx(tx), s.userRepo.WithTx(tx), orgID, m)
		if err != nil {
			failed = append(failed, domain.BulkMemberFailed{Identifier: identifier, Reason: err.Error()})
			continue
		}
		// The creator is already the lead.
		if userID == creatorID {
			continue
		}
		mem := &domain.TeamMembership{ID: uuid.New(), UserID: userID, TeamID: teamID, Role: m.Role}
		err = createInSavepoint(ctx, tx, func(sp pgx.Tx) error {
			_, err := s.teamRepo.WithTx(sp).CreateMembershipIfAbsent(ctx, mem)
			return err
		})
		if err != nil {
			slog.Error("create team: add initial member", "team_id", teamID, "user_id", userID, "error", err)
			failed = append(failed, domain.BulkMemberFailed{Identifier: identifier, Reason: "failed to add member"})
		}
	}
	return failed
}

func (s *TeamService) assignInitialDomains(ctx context.Context, tx pgx.Tx, teamID, orgID uuid.UUID, domains []domain.CreateTeamDomainInput) ([]domain.BulkDomainFailed, int) {
	var failed []domain.BulkDomainFailed
	assigned := 0
	for _, d := range domains {
		domainID, err := uuid.Parse(d.DomainID)
		if err != nil {
			failed = append(failed, domain.BulkDomainFailed{DomainID: d.DomainID, Reason: "invalid domain ID"})
			continue
		}
		accessLevel := d.AccessLevel
		if accessLevel == "" {
			accessLevel = "full"
		}
		if accessLevel != "full" && accessLevel != "create_inbox" && accessLevel != "read_only" {
			failed = append(failed, domain.BulkDomainFailed{DomainID: d.DomainID, Reason: "invalid access_level"})
			continue
		}
		// The domain must belong to this org and be fully verified, the same
		// rule AssignDomain enforces.
		var mxOK, txtOK bool
		err = tx.QueryRow(ctx, `SELECT mx_verified, txt_verified FROM domains WHERE id = $1 AND org_id = $2`, domainID, orgID).Scan(&mxOK, &txtOK)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				slog.Error("create team: look up initial domain", "domain_id", domainID, "error", err)
			}
			failed = append(failed, domain.BulkDomainFailed{DomainID: d.DomainID, Reason: "domain not found in this organization"})
			continue
		}
		if !mxOK || !txtOK {
			failed = append(failed, domain.BulkDomainFailed{DomainID: d.DomainID, Reason: "domain must have both MX and TXT records verified before assignment"})
			continue
		}
		var inserted bool
		err = createInSavepoint(ctx, tx, func(sp pgx.Tx) error {
			tag, err := sp.Exec(ctx,
				`INSERT INTO domain_assignments (id, team_id, domain_id, access_level) VALUES ($1, $2, $3, $4)
				 ON CONFLICT (team_id, domain_id) DO NOTHING`,
				uuid.New(), teamID, domainID, accessLevel)
			inserted = err == nil && tag.RowsAffected() > 0
			return err
		})
		if err != nil {
			slog.Error("create team: assign initial domain", "team_id", teamID, "domain_id", domainID, "error", err)
			failed = append(failed, domain.BulkDomainFailed{DomainID: d.DomainID, Reason: "failed to assign domain"})
			continue
		}
		if inserted {
			assigned++
		}
	}
	return failed, assigned
}

// resolveOrgMember resolves a member input to a user id and requires the user
// to be a member of orgID. Unknown emails, unknown ids and non-members all get
// ErrNotOrgMember so the endpoint can't be used to probe for accounts.
func (s *TeamService) resolveOrgMember(ctx context.Context, orgRepo *postgres.OrgRepo, userRepo *postgres.UserRepo, orgID uuid.UUID, input domain.AddTeamMemberInput) (uuid.UUID, string, error) {
	var uid uuid.UUID
	switch {
	case input.Email != "":
		user, err := userRepo.GetByEmail(ctx, domain.NormalizeEmail(input.Email))
		if err != nil {
			return uuid.Nil, input.Email, ErrNotOrgMember
		}
		uid = user.ID
	case input.UserID != "":
		id, err := uuid.Parse(input.UserID)
		if err != nil {
			return uuid.Nil, input.UserID, fmt.Errorf("invalid user_id")
		}
		uid = id
	default:
		return uuid.Nil, "", fmt.Errorf("email or user_id is required")
	}
	if _, err := orgRepo.GetMembership(ctx, uid, orgID); err != nil {
		return uuid.Nil, memberIdentifier(input), ErrNotOrgMember
	}
	return uid, memberIdentifier(input), nil
}

func (s *TeamService) GetTeam(ctx context.Context, orgID, id uuid.UUID) (*domain.Team, error) {
	t, err := s.teamRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if t.OrgID != orgID {
		return nil, notFound("team not found")
	}
	return t, nil
}

func (s *TeamService) GetTeamDetail(ctx context.Context, orgID, id uuid.UUID) (*domain.TeamDetail, error) {
	td, err := s.teamRepo.GetDetail(ctx, id)
	if err != nil {
		return nil, err
	}
	if td.OrgID != orgID {
		return nil, notFound("team not found")
	}
	// Fetch total_emails_received from counter repo
	if s.counterRepo != nil {
		totalEmails, err := s.counterRepo.GetTeamCounters(ctx, id)
		if err != nil {
			slog.Warn("failed to fetch team counters", "team_id", id, "error", err)
		}
		td.TotalEmailsReceived = totalEmails
	}
	return td, nil
}

func (s *TeamService) ListByOrg(ctx context.Context, orgID uuid.UUID, opts postgres.ListTeamsOpts) ([]domain.Team, int, error) {
	if opts.Page < 1 {
		opts.Page = 1
	}
	opts.PerPage = domain.ClampPerPage(opts.PerPage)
	// Default to non-archived when not specified
	if opts.IsArchived == nil {
		f := false
		opts.IsArchived = &f
	}
	return s.teamRepo.ListByOrg(ctx, orgID, opts)
}

func (s *TeamService) ListByUserMembership(ctx context.Context, orgID, userID uuid.UUID, opts postgres.ListTeamsOpts) ([]domain.Team, int, error) {
	if opts.Page < 1 {
		opts.Page = 1
	}
	opts.PerPage = domain.ClampPerPage(opts.PerPage)
	if opts.IsArchived == nil {
		f := false
		opts.IsArchived = &f
	}
	return s.teamRepo.ListByUserMembership(ctx, orgID, userID, opts)
}

// ListMyTeamRoles returns the team memberships userID holds in orgID.
func (s *TeamService) ListMyTeamRoles(ctx context.Context, orgID, userID uuid.UUID) ([]domain.MyTeamRole, error) {
	return s.teamRepo.ListUserTeamRoles(ctx, orgID, userID)
}

// ErrTeamAttachmentsRequireOrgPermission is returned when a caller without
// org.domains.manage tries to change a team's attachments_enabled.
var ErrTeamAttachmentsRequireOrgPermission = errors.New("forbidden: a team's attachments_enabled is controlled by the organization (requires org.domains.manage)")

// UpdateTeam updates a team's name, description and settings. A team's
// attachments_enabled overrides the domain and org policy for every inbox of
// the team, so it is org-controlled like the assignment-level setting: unless
// orgLevel is true (the caller holds org.domains.manage) a change to it is
// rejected. Sending the value the team already has is not a change.
func (s *TeamService) UpdateTeam(ctx context.Context, orgID, id uuid.UUID, input domain.UpdateTeamInput, orgLevel bool) (*domain.Team, error) {
	team, err := s.teamRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if team.OrgID != orgID {
		return nil, notFound("team not found")
	}
	if team.IsArchived {
		return nil, fmt.Errorf("cannot update an archived team")
	}
	if input.Name != nil {
		team.Name = *input.Name
		team.Slug = teamSlug(*input.Name)
	}
	if input.Description != nil {
		team.Description = input.Description
	}
	if input.Settings != nil || input.ClearMaxInboxesPerDomain {
		in := input.Settings
		if in == nil {
			in = &domain.TeamSettings{}
		}
		if !orgLevel && changesTeamAttachments(in, &team.Settings) {
			return nil, ErrTeamAttachmentsRequireOrgPermission
		}
		if err := s.applyTeamSettings(ctx, orgID, &team.Settings, in, input.ClearMaxInboxesPerDomain); err != nil {
			return nil, err
		}
	}
	if err := s.teamRepo.Update(ctx, team); err != nil {
		return nil, err
	}
	return team, nil
}

// applyTeamSettings validates and merges a settings patch. TTLs must parse,
// be positive and stay within the org's (or platform's) max; an empty string,
// "inherit" or JSON null (decoded to "" by UpdateTeamInput) clears a TTL
// override. clearMaxInboxes removes the max_inboxes_per_domain override. The
// merged default may not exceed the merged max.
func (s *TeamService) applyTeamSettings(ctx context.Context, orgID uuid.UUID, cur *domain.TeamSettings, in *domain.TeamSettings, clearMaxInboxes bool) error {
	org, err := s.orgRepo.GetByID(ctx, orgID)
	if err != nil {
		return err
	}
	orgMax := s.orgMaxInboxTTL(org)
	clears := func(v string) bool { v = strings.TrimSpace(v); return v == "" || v == "inherit" }

	merged := *cur
	if in.AttachmentsEnabled != nil {
		switch *in.AttachmentsEnabled {
		case "enabled", "disabled", "inherit":
			merged.AttachmentsEnabled = in.AttachmentsEnabled
		default:
			return fmt.Errorf("attachments_enabled must be one of enabled, disabled, inherit")
		}
	}
	if in.MaxInboxTTL != nil {
		if clears(*in.MaxInboxTTL) {
			merged.MaxInboxTTL = nil
		} else {
			d, err := parsePositiveTTL("max_inbox_ttl", *in.MaxInboxTTL)
			if err != nil {
				return err
			}
			if orgMax > 0 && d > orgMax {
				return fmt.Errorf("max_inbox_ttl exceeds the organization maximum (%s)", orgMax)
			}
			merged.MaxInboxTTL = in.MaxInboxTTL
		}
	}
	if in.DefaultInboxTTL != nil {
		if clears(*in.DefaultInboxTTL) {
			merged.DefaultInboxTTL = nil
		} else {
			if _, err := parsePositiveTTL("default_inbox_ttl", *in.DefaultInboxTTL); err != nil {
				return err
			}
			merged.DefaultInboxTTL = in.DefaultInboxTTL
		}
	}
	if merged.DefaultInboxTTL != nil {
		maxTTL := ""
		if merged.MaxInboxTTL != nil {
			maxTTL = *merged.MaxInboxTTL
		} else if orgMax > 0 {
			maxTTL = orgMax.String()
		}
		if err := s.validateDefaultInboxTTL(*merged.DefaultInboxTTL, maxTTL); err != nil {
			return err
		}
	}
	if clearMaxInboxes {
		merged.MaxInboxesPerDomain = nil
	} else if in.MaxInboxesPerDomain != nil {
		if err := s.validateMaxInboxesPerDomain(*in.MaxInboxesPerDomain); err != nil {
			return err
		}
		merged.MaxInboxesPerDomain = in.MaxInboxesPerDomain
	}
	*cur = merged
	return nil
}

// attachmentsSetting normalises a stored attachments_enabled value: unset and
// "inherit" are the same setting.
func attachmentsSetting(v *string) string {
	if v == nil || *v == "" {
		return "inherit"
	}
	return *v
}

// changesTeamAttachments reports whether a settings patch changes the team's
// attachments_enabled. An invalid value is left to applyTeamSettings, which
// rejects it as a validation error.
func changesTeamAttachments(in, cur *domain.TeamSettings) bool {
	if in.AttachmentsEnabled == nil {
		return false
	}
	switch v := attachmentsSetting(in.AttachmentsEnabled); v {
	case "inherit", "enabled", "disabled":
		return v != attachmentsSetting(cur.AttachmentsEnabled)
	}
	return false
}

func (s *TeamService) DeleteTeam(ctx context.Context, orgID, id uuid.UUID) error {
	t, err := s.teamRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if t.OrgID != orgID {
		return notFound("team not found")
	}
	// Cascade invite revocation before delete (for audit logging and partial assignment removal)
	if s.orgSvc != nil {
		if err := s.orgSvc.CascadeTeamInviteRevocation(ctx, id); err != nil {
			slog.Warn("failed to cascade invite revocation on team delete", "team_id", id, "error", err)
		}
	}
	if s.inboxRepo == nil {
		if err := s.teamRepo.Delete(ctx, id); err != nil {
			return err
		}
		s.teamAccessChanged(ctx, id)
		return nil
	}
	// The team's assignments, and with them its inboxes, go with the team.
	// Their SMTP routing keys must go too: smtpd answers RCPT from Redis, so
	// a key left behind accepts mail for an inbox that no longer exists and
	// the message is then dropped without a bounce.
	var addrs []string
	err = withScopeRetry(func() error {
		var err error
		addrs, err = s.deleteTeamTx(ctx, id)
		return err
	})
	if err != nil {
		return err
	}
	s.dropInboxKeys(ctx, addrs)
	s.teamAccessChanged(ctx, id)
	return nil
}

// deleteTeamTx deletes the team in one transaction under the global lock
// order (see scope_locking.go): the team-leads guard lock, then the access
// lock of every user with rows on the team, then the team, assignment and
// inbox rows. Account deletion, org deactivation and member removal take the
// same per-user lock before touching those rows, so they queue behind the
// team delete (or it behind them) instead of each holding rows the other
// needs.
func (s *TeamService) deleteTeamTx(ctx context.Context, id uuid.UUID) ([]string, error) {
	var addrs []string
	err := withTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, id); err != nil {
			return err
		}
		if err := lockScope(ctx, tx, postgres.RowScope{TeamIDs: []uuid.UUID{id}}, nil); err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				return notFound("team not found")
			}
			return err
		}
		var err error
		addrs, err = s.inboxRepo.WithTx(tx).LockTeamInboxAddresses(ctx, id)
		if err != nil {
			return err
		}
		return s.teamRepo.WithTx(tx).Delete(ctx, id)
	})
	return addrs, err
}

// teamAccessChanged wakes the live inbox streams on the team's domains, so a
// member removed or demoted, or a team archived, deleted or moved, stops
// streaming at once rather than at the next periodic check.
func (s *TeamService) teamAccessChanged(ctx context.Context, teamID uuid.UUID) {
	s.accessChanged(ctx, auth.AccessChange{TeamID: teamID})
}

func (s *TeamService) ArchiveTeam(ctx context.Context, orgID, id uuid.UUID) (*domain.Team, error) {
	team, err := s.teamRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if team.OrgID != orgID {
		return nil, notFound("team not found")
	}
	if team.IsArchived {
		return nil, fmt.Errorf("team is already archived")
	}
	if err := s.teamRepo.SetArchived(ctx, id, true); err != nil {
		return nil, err
	}
	s.teamAccessChanged(ctx, id)
	// Cascade invite revocation after archiving
	if s.orgSvc != nil {
		if err := s.orgSvc.CascadeTeamInviteRevocation(ctx, id); err != nil {
			slog.Warn("failed to cascade invite revocation on team archive", "team_id", id, "error", err)
		}
	}
	return s.teamRepo.GetByID(ctx, id)
}

func (s *TeamService) RestoreTeam(ctx context.Context, orgID, id uuid.UUID) (*domain.Team, error) {
	team, err := s.teamRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if team.OrgID != orgID {
		return nil, notFound("team not found")
	}
	if !team.IsArchived {
		return nil, fmt.Errorf("team is not archived")
	}
	if err := s.teamRepo.SetArchived(ctx, id, false); err != nil {
		return nil, err
	}
	return s.teamRepo.GetByID(ctx, id)
}

func (s *TeamService) GetImpact(ctx context.Context, orgID, id uuid.UUID) (*domain.TeamImpact, error) {
	team, err := s.teamRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if team.OrgID != orgID {
		return nil, postgres.ErrNotFound
	}
	return s.teamRepo.GetImpact(ctx, id)
}

// removeMemberLocked removes userID from teamID inside tx, which must already
// hold the team-leads lock, refusing to remove the last lead. It expires the
// member's inboxes on the team's assignments and returns their addresses.
func (s *TeamService) removeMemberLocked(ctx context.Context, tx pgx.Tx, teamID, userID uuid.UUID, lastLeadMsg string) ([]string, error) {
	if err := lockUserAccess(ctx, tx, userID); err != nil {
		return nil, err
	}
	teamRepoTx := s.teamRepo.WithTx(tx)
	membership, err := teamRepoTx.GetMembership(ctx, userID, teamID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("not a member of this team")
		}
		return nil, err
	}
	if membership.Role == rbac.TeamLead {
		leadCount, err := teamRepoTx.CountLeads(ctx, teamID)
		if err != nil {
			return nil, err
		}
		if leadCount <= 1 {
			return nil, errors.New(lastLeadMsg)
		}
	}
	if err := teamRepoTx.DeleteMembership(ctx, userID, teamID); err != nil {
		return nil, err
	}
	return s.expireMemberInboxes(ctx, tx, userID, teamID)
}

func (s *TeamService) LeaveTeam(ctx context.Context, orgID, teamID, userID uuid.UUID) error {
	team, err := s.teamRepo.GetByID(ctx, teamID)
	if err != nil {
		return err
	}
	if team.OrgID != orgID {
		return notFound("team not found")
	}
	var addrs []string
	err = withTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, teamID); err != nil {
			return err
		}
		addrs, err = s.removeMemberLocked(ctx, tx, teamID, userID, "cannot leave: you are the last lead of this team")
		return err
	})
	if err != nil {
		return err
	}
	s.teamAccessChanged(ctx, teamID)
	s.dropInboxKeys(ctx, addrs)
	return nil
}

// activeTeam loads a team and checks it is not archived. The org binding
// is enforced by the route middleware (RequireTeamPermission resolves the
// team inside the URL's org), so the team's own org is authoritative here.
func (s *TeamService) activeTeam(ctx context.Context, teamID uuid.UUID, archivedMsg string) (*domain.Team, error) {
	team, err := s.teamRepo.GetByID(ctx, teamID)
	if err != nil {
		return nil, err
	}
	if team.IsArchived {
		return nil, errors.New(archivedMsg)
	}
	return team, nil
}

func (s *TeamService) BulkAddMembers(ctx context.Context, teamID uuid.UUID, members []domain.AddTeamMemberInput) (*domain.BulkMemberResult, error) {
	if len(members) > 100 {
		return nil, fmt.Errorf("maximum 100 members per bulk operation")
	}
	team, err := s.activeTeam(ctx, teamID, "cannot add members to an archived team")
	if err != nil {
		return nil, err
	}

	result := &domain.BulkMemberResult{
		Skipped: []domain.BulkMemberSkipped{},
	}
	for _, m := range members {
		identifier := memberIdentifier(m)
		if !rbac.ValidTeamRole(m.Role) {
			result.Failed = append(result.Failed, domain.BulkMemberFailed{Identifier: identifier, Reason: fmt.Sprintf("invalid role: %s", m.Role)})
			continue
		}
		userID, ident, err := s.resolveOrgMember(ctx, s.orgRepo, s.userRepo, team.OrgID, m)
		if err != nil {
			result.Failed = append(result.Failed, domain.BulkMemberFailed{Identifier: ident, Reason: err.Error()})
			continue
		}
		mem := &domain.TeamMembership{ID: uuid.New(), UserID: userID, TeamID: teamID, Role: m.Role}
		created, err := s.teamRepo.CreateMembershipIfAbsent(ctx, mem)
		if err != nil {
			slog.Error("bulk add team member", "team_id", teamID, "user_id", userID, "error", err)
			result.Failed = append(result.Failed, domain.BulkMemberFailed{Identifier: ident, Reason: "failed to add member"})
			continue
		}
		if !created {
			result.Skipped = append(result.Skipped, domain.BulkMemberSkipped{Identifier: ident, Reason: "already a member"})
			continue
		}
		result.AddedCount++
	}
	return result, nil
}

func (s *TeamService) BulkRemoveMembers(ctx context.Context, teamID uuid.UUID, userIDs []uuid.UUID) (*domain.BulkMemberResult, error) {
	if len(userIDs) > 100 {
		return nil, fmt.Errorf("maximum 100 members per bulk operation")
	}
	if _, err := s.activeTeam(ctx, teamID, "cannot modify an archived team"); err != nil {
		return nil, err
	}

	result := &domain.BulkMemberResult{
		Skipped: []domain.BulkMemberSkipped{},
	}
	var addrs []string
	err := withTx(ctx, s.pool, func(tx pgx.Tx) error {
		// The lead count and the removals must see the same membership set,
		// or two concurrent bulk removals could each leave "one other lead".
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, teamID); err != nil {
			return err
		}
		teamRepoTx := s.teamRepo.WithTx(tx)
		leadCount, err := teamRepoTx.CountLeads(ctx, teamID)
		if err != nil {
			return err
		}

		var toRemove []uuid.UUID
		leadsToRemove := 0
		seen := make(map[uuid.UUID]bool, len(userIDs))
		for _, uid := range userIDs {
			if seen[uid] {
				continue
			}
			seen[uid] = true
			m, err := teamRepoTx.GetMembership(ctx, uid, teamID)
			if err != nil {
				if !errors.Is(err, postgres.ErrNotFound) {
					return err
				}
				result.Skipped = append(result.Skipped, domain.BulkMemberSkipped{Identifier: uid.String(), Reason: "not a member"})
				continue
			}
			if m.Role == rbac.TeamLead {
				leadsToRemove++
			}
			toRemove = append(toRemove, uid)
		}
		if leadCount-leadsToRemove <= 0 {
			return fmt.Errorf("cannot remove: would leave the team with zero leads")
		}
		if err := lockUserAccess(ctx, tx, toRemove...); err != nil {
			return err
		}
		for _, uid := range toRemove {
			if err := teamRepoTx.DeleteMembership(ctx, uid, teamID); err != nil {
				return fmt.Errorf("remove member %s: %w", uid, err)
			}
			a, err := s.expireMemberInboxes(ctx, tx, uid, teamID)
			if err != nil {
				return err
			}
			addrs = append(addrs, a...)
			result.RemovedCount++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.teamAccessChanged(ctx, teamID)
	s.dropInboxKeys(ctx, addrs)
	return result, nil
}

func (s *TeamService) AddMember(ctx context.Context, teamID uuid.UUID, input domain.AddTeamMemberInput) error {
	team, err := s.activeTeam(ctx, teamID, "cannot add members to an archived team")
	if err != nil {
		return err
	}
	if !rbac.ValidTeamRole(input.Role) {
		return fmt.Errorf("invalid role: %s", input.Role)
	}
	userID, _, err := s.resolveOrgMember(ctx, s.orgRepo, s.userRepo, team.OrgID, input)
	if err != nil {
		return err
	}
	m := &domain.TeamMembership{ID: uuid.New(), UserID: userID, TeamID: teamID, Role: input.Role}
	created, err := s.teamRepo.CreateMembershipIfAbsent(ctx, m)
	if err != nil {
		return err
	}
	if !created {
		return fmt.Errorf("user already a member: %w", postgres.ErrConflict)
	}
	return nil
}

func (s *TeamService) ListMembers(ctx context.Context, teamID uuid.UUID, opts postgres.ListMembersOpts) ([]domain.TeamMembership, int, error) {
	return s.teamRepo.ListMembersFiltered(ctx, teamID, opts)
}

func (s *TeamService) ChangeRole(ctx context.Context, teamID, userID uuid.UUID, role string) error {
	if _, err := s.activeTeam(ctx, teamID, "cannot modify an archived team"); err != nil {
		return err
	}
	if !rbac.ValidTeamRole(role) {
		return fmt.Errorf("invalid role: %s", role)
	}
	err := withTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, teamID); err != nil {
			return err
		}
		teamRepoTx := s.teamRepo.WithTx(tx)
		current, err := teamRepoTx.GetMembership(ctx, userID, teamID)
		if err != nil {
			if errors.Is(err, postgres.ErrNotFound) {
				return notFound("member not found")
			}
			return err
		}
		if current.Role == rbac.TeamLead && role != rbac.TeamLead {
			leadCount, err := teamRepoTx.CountLeads(ctx, teamID)
			if err != nil {
				return err
			}
			if leadCount <= 1 {
				return fmt.Errorf("cannot change role: this is the last lead of the team")
			}
		}
		return teamRepoTx.UpdateMemberRole(ctx, userID, teamID, role)
	})
	if err != nil {
		return err
	}
	s.teamAccessChanged(ctx, teamID)
	return nil
}

func (s *TeamService) RemoveMember(ctx context.Context, teamID, userID uuid.UUID) error {
	if _, err := s.activeTeam(ctx, teamID, "cannot modify an archived team"); err != nil {
		return err
	}
	var addrs []string
	err := withTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, teamID); err != nil {
			return err
		}
		var err error
		addrs, err = s.removeMemberLocked(ctx, tx, teamID, userID, "cannot remove the last team lead")
		return err
	})
	if err != nil {
		return err
	}
	s.teamAccessChanged(ctx, teamID)
	s.dropInboxKeys(ctx, addrs)
	return nil
}

func (s *TeamService) GetMembership(ctx context.Context, userID, teamID uuid.UUID) (*domain.TeamMembership, error) {
	return s.teamRepo.GetMembership(ctx, userID, teamID)
}

// TransferTeam moves a team to another org. The team's domain assignments
// stay behind (the domains belong to the source org), so every inbox on them
// is expired first; members who don't belong to the target org are dropped.
// All database work happens in one transaction; Redis keys are dropped after
// it commits.
//
// Note: inboxes.domain_assignment_id is ON DELETE CASCADE, so removing the
// assignments also removes the (already expired) inbox rows and their emails.
func (s *TeamService) TransferTeam(ctx context.Context, orgID, teamID, targetOrgID uuid.UUID) (*domain.TransferTeamResult, error) {
	team, err := s.teamRepo.GetByID(ctx, teamID)
	if err != nil {
		return nil, err
	}
	if team.OrgID != orgID {
		return nil, notFound("team not found in this organization")
	}
	if team.IsArchived {
		return nil, fmt.Errorf("cannot transfer an archived team")
	}
	if targetOrgID == orgID {
		return nil, fmt.Errorf("team already belongs to this organization")
	}

	targetOrg, err := s.orgRepo.GetByID(ctx, targetOrgID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("target organization not found")
		}
		return nil, err
	}
	maxTeams := s.cfg.RuntimeDefaults().MaxTeams
	if targetOrg.Settings.MaxTeams != nil {
		maxTeams = *targetOrg.Settings.MaxTeams
	}

	var removedMembers []domain.TransferRemoved
	var addrs []string
	err = withScopeRetry(func() error {
		removedMembers, addrs = nil, nil
		return withTx(ctx, s.pool, func(tx pgx.Tx) error {
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockOrgTeams, targetOrgID); err != nil {
				return err
			}
			if err := postgres.AdvisoryXactLock(ctx, tx, postgres.LockTeamLeads, teamID); err != nil {
				return err
			}
			teamRepoTx := s.teamRepo.WithTx(tx)
			targetCount, err := teamRepoTx.CountByOrg(ctx, targetOrgID)
			if err != nil {
				return err
			}
			if targetCount >= maxTeams {
				return fmt.Errorf("target organization has reached its team limit (%d)", maxTeams)
			}

			// 1. Expire the team's inboxes before their assignments go away.
			// First lock every user with rows on the team (members whose
			// memberships go, creators of the inboxes that expire and go
			// with the assignments), then the team's rows, in the global
			// lock order. The assignment locks also make an inbox create on
			// them either commit before this (and be expired with the rest)
			// or fail; otherwise its inbox would be removed by the
			// assignment cascade below without its address being collected
			// for key removal.
			if err := lockScope(ctx, tx, postgres.RowScope{TeamIDs: []uuid.UUID{teamID}}, nil); err != nil {
				if errors.Is(err, postgres.ErrNotFound) {
					return notFound("team not found")
				}
				return err
			}
			if s.inboxRepo != nil {
				addrs, err = s.inboxRepo.WithTx(tx).ExpireByTeam(ctx, teamID)
				if err != nil {
					return fmt.Errorf("expire team inboxes: %w", err)
				}
			}

			// 2. Remove the assignments (domains stay with the source org).
			if err := teamRepoTx.RemoveDomainAssignments(ctx, teamID); err != nil {
				return err
			}

			// 3. Drop members who aren't in the target org.
			memberIDs, err := teamRepoTx.ListMemberUserIDs(ctx, teamID)
			if err != nil {
				return err
			}
			orgRepoTx := s.orgRepo.WithTx(tx)
			userRepoTx := s.userRepo.WithTx(tx)
			var removeIDs []uuid.UUID
			for _, uid := range memberIDs {
				if _, err := orgRepoTx.GetMembership(ctx, uid, targetOrgID); err == nil {
					continue
				} else if !errors.Is(err, postgres.ErrNotFound) {
					return err
				}
				rm := domain.TransferRemoved{UserID: uid}
				if u, uErr := userRepoTx.GetByID(ctx, uid); uErr == nil && u != nil {
					rm.Email = u.Email
					rm.DisplayName = u.DisplayName
				}
				removedMembers = append(removedMembers, rm)
				removeIDs = append(removeIDs, uid)
			}
			if err := teamRepoTx.BulkDeleteMemberships(ctx, teamID, removeIDs); err != nil {
				return err
			}

			// 4. Move the team.
			if _, err := tx.Exec(ctx, `UPDATE teams SET org_id = $1 WHERE id = $2`, targetOrgID, teamID); err != nil {
				return err
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	s.teamAccessChanged(ctx, teamID)
	s.dropInboxKeys(ctx, addrs)

	// Pending invites made in the source org must not put anyone into the
	// team now that it lives in another org: strip the team from them, or
	// revoke the ones that only assigned this team. AcceptInvite also skips a
	// team outside the invite's org, so a failure here cannot leak access.
	if s.orgSvc != nil {
		if err := s.orgSvc.CascadeTeamInviteRevocation(ctx, teamID); err != nil {
			slog.Error("failed to revoke pending invites of a transferred team", "team_id", teamID, "error", err)
		}
	}

	updatedTeam, err := s.teamRepo.GetByID(ctx, teamID)
	if err != nil {
		return nil, err
	}
	return &domain.TransferTeamResult{
		Team:           updatedTeam,
		RemovedMembers: removedMembers,
		ExpiredInboxes: len(addrs),
	}, nil
}
