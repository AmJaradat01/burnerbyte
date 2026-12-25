package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

type DomainAssignmentService struct {
	accessHook

	db             TxBeginner
	assignmentRepo *postgres.DomainAssignmentRepo
	domainRepo     *postgres.DomainRepo
	orgRepo        *postgres.OrgRepo
	teamRepo       *postgres.TeamRepo
	inboxRepo      *postgres.InboxRepo
	redisInboxRepo RedisInboxDeleter
	defaults       config.DefaultsConfig
	// defaultsFn, when set, supplies the current platform defaults, so
	// runtime changes to them apply (see SetDefaultsSource).
	defaultsFn func() config.DefaultsConfig
	perms      TeamPermissionChecker
}

// SetTeamPermissionChecker installs the RBAC check /my/domains runs against
// the caller's team role. Without one the listing is empty.
func (s *DomainAssignmentService) SetTeamPermissionChecker(p TeamPermissionChecker) { s.perms = p }

// SetDefaultsSource makes the service read the platform defaults from f
// (typically cfg.RuntimeDefaults) instead of the copy it was built with.
func (s *DomainAssignmentService) SetDefaultsSource(f func() config.DefaultsConfig) { s.defaultsFn = f }

func (s *DomainAssignmentService) runtimeDefaults() config.DefaultsConfig {
	if s.defaultsFn != nil {
		return s.defaultsFn()
	}
	return s.defaults
}

func NewDomainAssignmentService(
	db TxBeginner,
	assignmentRepo *postgres.DomainAssignmentRepo,
	domainRepo *postgres.DomainRepo,
	orgRepo *postgres.OrgRepo,
	teamRepo *postgres.TeamRepo,
	inboxRepo *postgres.InboxRepo,
	redisInboxRepo RedisInboxDeleter,
	defaults config.DefaultsConfig,
) *DomainAssignmentService {
	return &DomainAssignmentService{
		db: db, assignmentRepo: assignmentRepo, domainRepo: domainRepo, orgRepo: orgRepo,
		teamRepo: teamRepo, inboxRepo: inboxRepo, redisInboxRepo: redisInboxRepo, defaults: defaults,
	}
}

func validAccessLevel(v string) bool {
	return v == "full" || v == "create_inbox" || v == "read_only"
}

// requireTeamInOrg loads the team and confirms it belongs to orgID. A team in
// another org is reported exactly like a missing one.
func (s *DomainAssignmentService) requireTeamInOrg(ctx context.Context, orgID, teamID uuid.UUID) (*domain.Team, error) {
	t, err := s.teamRepo.GetByID(ctx, teamID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("team not found")
		}
		return nil, err
	}
	if t.OrgID != orgID {
		return nil, notFound("team not found")
	}
	return t, nil
}

// requireDomainInOrg loads the domain and confirms it belongs to orgID.
func (s *DomainAssignmentService) requireDomainInOrg(ctx context.Context, orgID, domainID uuid.UUID) (*domain.Domain, error) {
	d, err := s.domainRepo.GetByID(ctx, domainID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("domain not found")
		}
		return nil, err
	}
	if d.OrgID != orgID {
		return nil, notFound("domain not found")
	}
	return d, nil
}

// GetInOrg returns the assignment of domainID to teamID, after binding both the
// team and the domain to orgID. Every route that takes {orgId}/{teamId}/
// {domainId} must go through this (or an equivalent check): the caller's
// permission is evaluated against orgID only.
func (s *DomainAssignmentService) GetInOrg(ctx context.Context, orgID, teamID, domainID uuid.UUID) (*domain.DomainAssignment, error) {
	if _, err := s.requireTeamInOrg(ctx, orgID, teamID); err != nil {
		return nil, err
	}
	if _, err := s.requireDomainInOrg(ctx, orgID, domainID); err != nil {
		return nil, err
	}
	a, err := s.assignmentRepo.GetByTeamAndDomain(ctx, teamID, domainID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, notFound("domain assignment not found")
		}
		return nil, err
	}
	return a, nil
}

func (s *DomainAssignmentService) AssignDomain(ctx context.Context, orgID, teamID uuid.UUID, input domain.CreateAssignmentInput, assignedBy uuid.UUID) (*domain.DomainAssignment, error) {
	if !validAccessLevel(input.AccessLevel) {
		return nil, fmt.Errorf("invalid access_level: %s", input.AccessLevel)
	}

	domainID, err := uuid.Parse(input.DomainID)
	if err != nil {
		return nil, fmt.Errorf("invalid domain_id")
	}

	team, err := s.requireTeamInOrg(ctx, orgID, teamID)
	if err != nil {
		return nil, err
	}
	if team.IsArchived {
		return nil, fmt.Errorf("cannot assign domains to an archived team")
	}
	d, err := s.requireDomainInOrg(ctx, orgID, domainID)
	if err != nil {
		return nil, err
	}
	if !d.MXVerified || !d.TXTVerified {
		return nil, fmt.Errorf("domain must have both MX and TXT records verified before assignment")
	}

	a := &domain.DomainAssignment{
		ID:          uuid.New(),
		TeamID:      teamID,
		DomainID:    domainID,
		AccessLevel: input.AccessLevel,
		AssignedBy:  &assignedBy,
		DomainName:  d.DomainName,
	}

	if err := s.assignmentRepo.Create(ctx, a); err != nil {
		if errors.Is(err, postgres.ErrConflict) {
			return nil, fmt.Errorf("domain already assigned to this team")
		}
		return nil, err
	}

	return a, nil
}

// ListByUser returns the assignments the caller can create inboxes on, one
// entry per assignment (so per team), for the /my/domains picker. Each is
// checked the way creating an inbox is: the team is active, the caller's
// team role (or org-role fallback) holds team.inboxes.create, and an API key
// only sees its own team, filtered in the query. default_ttl and max_ttl are
// the limits creation applies, team settings included.
func (s *DomainAssignmentService) ListByUser(ctx context.Context, userID uuid.UUID) ([]domain.DomainAssignment, error) {
	var onlyTeam *uuid.UUID
	if teamID, isKey := auth.APIKeyTeam(ctx); isKey {
		onlyTeam = &teamID
	}
	rows, err := s.assignmentRepo.ListByUser(ctx, userID, onlyTeam)
	if err != nil {
		return nil, err
	}
	resolver := NewSettingsResolver(s.assignmentRepo, s.domainRepo, s.orgRepo, s.teamRepo, s.runtimeDefaults())
	allowed := map[uuid.UUID]bool{}
	teams := map[uuid.UUID]*domain.Team{}
	out := make([]domain.DomainAssignment, 0, len(rows))
	for _, row := range rows {
		ok, seen := allowed[row.TeamID]
		if !seen {
			// A check that could not complete fails the request rather
			// than silently leaving the team out.
			var err error
			if ok, err = teamPermitted(ctx, s.perms, userID, row.OrgID, row.TeamID, permInboxesCreate); err != nil {
				return nil, err
			}
			allowed[row.TeamID] = ok
		}
		if !ok {
			continue
		}
		team, loaded := teams[row.TeamID]
		if !loaded {
			team, err = s.teamRepo.GetByID(ctx, row.TeamID)
			if err != nil {
				return nil, err
			}
			teams[row.TeamID] = team
		}
		a := row.DomainAssignment
		def, maxTTL := resolver.ResolveInboxTTLs(ctx, a.ID, &team.Settings)
		a.DefaultTTL = def.String()
		a.MaxTTL = maxTTL.String()
		out = append(out, a)
	}
	return out, nil
}

func (s *DomainAssignmentService) ListByTeam(ctx context.Context, teamID uuid.UUID, page, perPage int) ([]domain.DomainAssignment, int, error) {
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	return s.assignmentRepo.ListByTeam(ctx, teamID, page, perPage)
}

// ErrOrgSettingRequiresOrgPermission is returned when a team-level caller tries
// to change an assignment field the organization controls.
var ErrOrgSettingRequiresOrgPermission = errors.New("forbidden: access_level and attachments_enabled are controlled by the organization (requires org.domains.manage)")

// UpdateAssignment updates an assignment after binding team and domain to the
// org. access_level and attachments_enabled are org-controlled: unless
// orgLevel is true (caller holds org.domains.manage) they are rejected.
// max_inbox_ttl may be narrowed by the team: it must be a positive duration
// and is clamped to the domain/org/system maximum ("" or "inherit" clears it).
func (s *DomainAssignmentService) UpdateAssignment(ctx context.Context, orgID, teamID, domainID uuid.UUID, input domain.UpdateAssignmentInput, orgLevel bool) (*domain.DomainAssignment, error) {
	a, err := s.GetInOrg(ctx, orgID, teamID, domainID)
	if err != nil {
		return nil, err
	}

	touchesOrgSettings := input.AccessLevel != nil || (input.Settings != nil && input.Settings.AttachmentsEnabled != nil)
	if touchesOrgSettings && !orgLevel {
		return nil, ErrOrgSettingRequiresOrgPermission
	}

	if input.AccessLevel != nil {
		v := *input.AccessLevel
		if !validAccessLevel(v) {
			return nil, fmt.Errorf("invalid access_level: %s", v)
		}
		a.AccessLevel = v
	}

	if input.Settings != nil {
		if input.Settings.AttachmentsEnabled != nil {
			v := *input.Settings.AttachmentsEnabled
			if v != "inherit" && v != "enabled" && v != "disabled" {
				return nil, fmt.Errorf("invalid attachments_enabled: %s", v)
			}
			a.Settings.AttachmentsEnabled = input.Settings.AttachmentsEnabled
		}
		if input.Settings.MaxInboxTTL != nil {
			raw := strings.TrimSpace(*input.Settings.MaxInboxTTL)
			if raw == "" || raw == "inherit" {
				a.Settings.MaxInboxTTL = nil
			} else {
				d, err := time.ParseDuration(raw)
				if err != nil {
					return nil, fmt.Errorf("invalid max_inbox_ttl duration")
				}
				if d <= 0 {
					return nil, fmt.Errorf("max_inbox_ttl must be a positive duration")
				}
				resolver := NewSettingsResolver(s.assignmentRepo, s.domainRepo, s.orgRepo, s.teamRepo, s.defaults)
				if parent := resolver.ResolveDomainMaxInboxTTL(ctx, domainID); d > parent {
					d = parent
				}
				v := d.String()
				a.Settings.MaxInboxTTL = &v
			}
		}
	}

	if err := s.assignmentRepo.Update(ctx, a); err != nil {
		return nil, err
	}
	return a, nil
}

func (s *DomainAssignmentService) GetByTeamAndDomain(ctx context.Context, teamID, domainID uuid.UUID) (*domain.DomainAssignment, error) {
	return s.assignmentRepo.GetByTeamAndDomain(ctx, teamID, domainID)
}

// UnassignResult describes an unassignment, or — with
// ErrAssignmentHasActiveInboxes — why it was refused.
type UnassignResult struct {
	Assignment     *domain.DomainAssignment
	ActiveInboxes  int
	Inboxes        []postgres.DomainInboxImpact // only this assignment's inboxes
	ExpiredInboxes int
}

// Unassign removes a team's domain assignment after binding team and domain
// to the org. If the assignment still has active inboxes and force is false it
// returns ErrAssignmentHasActiveInboxes with those inboxes (and only those —
// never the rest of the domain). With force, the inboxes are expired and their
// Redis address keys dropped before the assignment is removed, in one
// transaction, so the SMTP side stops accepting mail for them immediately.
func (s *DomainAssignmentService) Unassign(ctx context.Context, orgID, teamID, domainID uuid.UUID, force bool) (*UnassignResult, error) {
	a, err := s.GetInOrg(ctx, orgID, teamID, domainID)
	if err != nil {
		return nil, err
	}
	res := &UnassignResult{Assignment: a}

	count, err := s.inboxRepo.CountActiveByAssignment(ctx, a.ID)
	if err != nil {
		return nil, fmt.Errorf("count active inboxes: %w", err)
	}
	res.ActiveInboxes = count
	if count > 0 && !force {
		inboxes, err := s.inboxRepo.ListActiveByAssignment(ctx, a.ID)
		if err != nil {
			return nil, fmt.Errorf("list active inboxes: %w", err)
		}
		res.Inboxes = inboxes
		return res, ErrAssignmentHasActiveInboxes
	}

	// Lock order (see scope_locking.go): the access lock of every user with
	// rows on the assignment, the domain's inbox-quota lock, then the
	// assignment and its inboxes.
	var addresses []string
	err = withScopeRetry(func() error {
		return withTx(ctx, s.db, func(tx pgx.Tx) error {
			if err := lockScope(ctx, tx, postgres.RowScope{AssignmentIDs: []uuid.UUID{a.ID}}, func() error {
				return postgres.AdvisoryXactLock(ctx, tx, postgres.LockInboxQuotaDomain, domainID)
			}); err != nil {
				if errors.Is(err, postgres.ErrNotFound) {
					return notFound("domain assignment not found")
				}
				return err
			}
			addrs, err := s.inboxRepo.WithTx(tx).ExpireByAssignment(ctx, a.ID)
			if err != nil {
				return fmt.Errorf("expire inboxes: %w", err)
			}
			addresses = addrs
			return s.assignmentRepo.WithTx(tx).Delete(ctx, a.ID)
		})
	})
	if err != nil {
		return nil, err
	}
	res.ExpiredInboxes = len(addresses)
	// The team's inbox streams on this domain lose their inbox.
	s.accessChanged(ctx, auth.AccessChange{TeamID: teamID})
	s.dropAddressKeys(ctx, addresses)
	return res, nil
}

func (s *DomainAssignmentService) dropAddressKeys(ctx context.Context, addresses []string) {
	if s.redisInboxRepo == nil {
		return
	}
	for _, addr := range addresses {
		if err := s.redisInboxRepo.Delete(ctx, addr); err != nil {
			slog.Error("redis: failed to delete inbox address key", "address", addr, "error", err)
		}
	}
}
