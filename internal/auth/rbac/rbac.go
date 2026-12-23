package rbac

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

const (
	OrgOwner  = "owner"
	OrgAdmin  = "admin"
	OrgMember = "member"

	TeamLead   = "lead"
	TeamMember = "member"
)

// Role scopes. Org and team roles live in separate namespaces: both seed a
// "member" role, and the two carry entirely different permission sets and
// ranks. Every cache lookup is keyed by scope so one can never shadow the other.
const (
	ScopeOrg  = "org"
	ScopeTeam = "team"
)

// defaultCache is a package-level reference to the permission cache,
// used by ValidOrgRole/ValidTeamRole for callers that don't have access to a Checker.
var defaultCache *PermissionCache

// SetDefaultCache sets the package-level permission cache reference.
// Call this at startup after creating the PermissionCache.
func SetDefaultCache(pc *PermissionCache) { defaultCache = pc }

// DefaultCache returns the package-level permission cache (nil in tests that
// never installed one).
func DefaultCache() *PermissionCache { return defaultCache }

// ValidOrgRole checks if a role string is a valid org role using the permission cache.
func ValidOrgRole(role string) bool {
	if defaultCache != nil {
		return defaultCache.HasRole(ScopeOrg, role)
	}
	// Fallback for tests without cache
	return role == OrgOwner || role == OrgAdmin || role == OrgMember
}

// ValidTeamRole checks if a role string is a valid team role using the permission cache.
func ValidTeamRole(role string) bool {
	if defaultCache != nil {
		return defaultCache.HasRole(ScopeTeam, role)
	}
	// Fallback for tests without cache
	return role == TeamLead || role == TeamMember
}

// OrgRoleRank returns the rank of an org role from the default cache, falling
// back to the built-in ranks when no cache is installed (unit tests).
func OrgRoleRank(role string) int {
	if defaultCache != nil {
		return defaultCache.GetRank(ScopeOrg, role)
	}
	switch role {
	case OrgOwner:
		return 3
	case OrgAdmin:
		return 2
	case OrgMember:
		return 1
	}
	return 0
}

// TeamRoleRank returns the rank of a team role from the default cache, falling
// back to the built-in ranks when no cache is installed (unit tests).
func TeamRoleRank(role string) int {
	if defaultCache != nil {
		return defaultCache.GetRank(ScopeTeam, role)
	}
	switch role {
	case TeamLead:
		return 2
	case TeamMember:
		return 1
	}
	return 0
}

// ── Repository interfaces ──

type OrgMembershipRepo interface {
	GetMembership(ctx context.Context, userID, orgID uuid.UUID) (*domain.OrgMembership, error)
}

type TeamMembershipRepo interface {
	GetMembership(ctx context.Context, userID, teamID uuid.UUID) (*domain.TeamMembership, error)
	// GetTeamOrgID returns the org a team belongs to, used to bind a route's
	// {teamId} to its {orgId} so org-level access can't reach another org's team.
	GetTeamOrgID(ctx context.Context, teamID uuid.UUID) (uuid.UUID, error)
}

// Role is a local representation of a role for the permission cache.
type Role struct {
	Value       string
	Rank        int
	Permissions []string
}

// RolePermissionRepo is the interface the permission cache needs to load roles.
type RolePermissionRepo interface {
	ListRoles(ctx context.Context, scope string) ([]Role, error)
}

// ── Permission Cache ──

// cacheKey namespaces a role value by its scope ("org:member", "team:member").
func cacheKey(scope, roleValue string) string { return scope + ":" + roleValue }

// PermissionCache holds an in-memory map of (scope, roleValue) → permission keys
// and ranks, loaded from the database. Thread-safe via sync.RWMutex.
//
// The cache is per-process. Mutations made through the admin role endpoints
// refresh the local copy and broadcast an invalidation (see cfgsync) so every
// other API replica reloads too; a periodic refresh backs that up in case a
// pub/sub message is lost across a Redis reconnect.
type PermissionCache struct {
	mu          sync.RWMutex
	permissions map[string]map[string]bool // "scope:value" → set of permission keys
	ranks       map[string]int             // "scope:value" → rank
	repo        RolePermissionRepo
}

// NewPermissionCache creates a new cache and loads all org and team roles from the DB.
func NewPermissionCache(ctx context.Context, repo RolePermissionRepo) (*PermissionCache, error) {
	pc := &PermissionCache{
		permissions: make(map[string]map[string]bool),
		ranks:       make(map[string]int),
		repo:        repo,
	}
	if err := pc.load(ctx); err != nil {
		return nil, fmt.Errorf("failed to load permission cache: %w", err)
	}
	return pc, nil
}

func (pc *PermissionCache) load(ctx context.Context) error {
	perms := make(map[string]map[string]bool)
	ranks := make(map[string]int)

	for _, scope := range []string{ScopeOrg, ScopeTeam} {
		roles, err := pc.repo.ListRoles(ctx, scope)
		if err != nil {
			return fmt.Errorf("failed to list %s roles: %w", scope, err)
		}
		for _, role := range roles {
			permSet := make(map[string]bool, len(role.Permissions))
			for _, p := range role.Permissions {
				permSet[p] = true
			}
			k := cacheKey(scope, role.Value)
			perms[k] = permSet
			ranks[k] = role.Rank
		}
	}

	pc.mu.Lock()
	pc.permissions = perms
	pc.ranks = ranks
	pc.mu.Unlock()
	return nil
}

// Refresh reloads the cache from the database.
func (pc *PermissionCache) Refresh(ctx context.Context) error {
	return pc.load(ctx)
}

// HasPermission checks if the role of the given scope has the specified permission key.
func (pc *PermissionCache) HasPermission(scope, roleValue, permissionKey string) bool {
	pc.mu.RLock()
	defer pc.mu.RUnlock()
	if permSet, ok := pc.permissions[cacheKey(scope, roleValue)]; ok {
		return permSet[permissionKey]
	}
	return false
}

// GetRank returns the rank for the given scoped role, or 0 if not found.
func (pc *PermissionCache) GetRank(scope, roleValue string) int {
	pc.mu.RLock()
	defer pc.mu.RUnlock()
	return pc.ranks[cacheKey(scope, roleValue)]
}

// HasRole checks if a role value exists in the given scope.
func (pc *PermissionCache) HasRole(scope, roleValue string) bool {
	pc.mu.RLock()
	defer pc.mu.RUnlock()
	_, exists := pc.permissions[cacheKey(scope, roleValue)]
	return exists
}

// RolePermissions returns the permission keys held by the scoped role, sorted,
// or an empty slice when the role is unknown.
func (pc *PermissionCache) RolePermissions(scope, roleValue string) []string {
	pc.mu.RLock()
	defer pc.mu.RUnlock()
	permSet := pc.permissions[cacheKey(scope, roleValue)]
	keys := make([]string, 0, len(permSet))
	for k, ok := range permSet {
		if ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// TeamPermissionKeys returns all team.* permission keys held by team-scoped roles.
func (pc *PermissionCache) TeamPermissionKeys() []string {
	pc.mu.RLock()
	defer pc.mu.RUnlock()
	seen := make(map[string]bool)
	prefix := ScopeTeam + ":"
	for k, permSet := range pc.permissions {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		for key := range permSet {
			if strings.HasPrefix(key, "team.") {
				seen[key] = true
			}
		}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ── Checker ──

var (
	ErrUnauthorized     = errors.New("unauthorized")
	ErrNotOrgMember     = errors.New("not a member of this organization")
	ErrNotTeamMember    = errors.New("not a member of this team")
	ErrInsufficientOrg  = errors.New("insufficient org permissions")
	ErrInsufficientTeam = errors.New("insufficient team permissions")
	// ErrRankTooLow is returned when the actor tries to act on a member at the
	// same or a higher rank, or to grant a role at or above their own rank.
	ErrRankTooLow = errors.New("cannot modify users at the same or higher rank")
	// ErrCannotGrantRole is returned when the actor tries to grant a team role
	// ranked above their own.
	ErrCannotGrantRole = errors.New("cannot grant a role above your own rank")
	// ErrAPIKeyWrongTeam is returned when an API key is used on a team route
	// for a team other than the one it was issued for.
	ErrAPIKeyWrongTeam = errors.New("API key is not valid for this team")
	// ErrAPIKeyScope is returned when an API key lacks the scope a team
	// permission check asks for.
	ErrAPIKeyScope = errors.New("API key is missing the required scope")
	// ErrCheckFailed is wrapped around a lookup error that kept a check
	// from completing (the database timed out, was unreachable or ran out
	// of connections). It is not a denial: the caller may well hold the
	// permission. Callers still refuse the request, but answer it as a
	// server error, and a live socket re-checks later instead of closing
	// for good. Every other error from a check is a denial.
	ErrCheckFailed = errors.New("permission check could not be completed")
)

// checkFailed wraps a lookup error in ErrCheckFailed, keeping the cause
// reachable through errors.Is and errors.As.
func checkFailed(err error) error { return fmt.Errorf("%w: %w", ErrCheckFailed, err) }

// isNotFound reports whether a repository lookup found no row: the
// membership, team or org does not exist, which is an answer. Any other
// error means the lookup itself failed.
func isNotFound(err error) bool { return errors.Is(err, postgres.ErrNotFound) }

// lookupErr classifies a failed lookup: denial when the row does not exist,
// ErrCheckFailed otherwise.
func lookupErr(err, denial error) error {
	if isNotFound(err) {
		return denial
	}
	return checkFailed(err)
}

// orgTeamOverridePermission is the org permission that lets an org-level role
// manage team memberships (role changes, removals) in teams the actor does not
// belong to, subject to the org-rank rule in RequireTeamRankAbove.
const orgTeamOverridePermission = "org.teams.manage"

type Checker struct {
	org   OrgMembershipRepo
	team  TeamMembershipRepo
	cache *PermissionCache
}

func NewChecker(org OrgMembershipRepo, team TeamMembershipRepo, cache *PermissionCache) *Checker {
	return &Checker{org: org, team: team, cache: cache}
}

// GetOrgRole returns the user's role in the given org, or an error if not a member.
func (c *Checker) GetOrgRole(ctx context.Context, userID, orgID uuid.UUID) (string, error) {
	m, err := c.org.GetMembership(ctx, userID, orgID)
	if err != nil {
		return "", err
	}
	return m.Role, nil
}

// GetOrgMembership returns the user's membership row in the org, or an error
// (postgres.ErrNotFound from the production repository) when not a member.
func (c *Checker) GetOrgMembership(ctx context.Context, userID, orgID uuid.UUID) (*domain.OrgMembership, error) {
	return c.org.GetMembership(ctx, userID, orgID)
}

// OrgRolePermissions returns the permission keys of an org-scoped role.
func (c *Checker) OrgRolePermissions(role string) []string {
	if c.cache == nil {
		return []string{}
	}
	return c.cache.RolePermissions(ScopeOrg, role)
}

// OrgPermission reports whether the caller's org role holds permissionKey
// (system admins always do). A lookup that failed is not an answer: it
// returns false with an error matching ErrCheckFailed, which handlers answer
// with 500. Every other refusal is false with no error.
func (c *Checker) OrgPermission(r *http.Request, orgID uuid.UUID, permissionKey string) (bool, error) {
	err := c.RequireOrgPermission(r, orgID, permissionKey)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrCheckFailed):
		return false, err
	default:
		return false, nil
	}
}

// ── Permission-based methods ──

// RequireOrgPermission checks if the user's org role has the specified permission key.
// System admins bypass. Returns ErrNotOrgMember if not a member, ErrInsufficientOrg if lacking permission.
// A membership lookup that fails returns ErrCheckFailed instead.
func (c *Checker) RequireOrgPermission(r *http.Request, orgID uuid.UUID, permissionKey string) error {
	uc := auth.GetUser(r.Context())
	if uc == nil {
		return ErrUnauthorized
	}
	if uc.IsSystemAdmin {
		return nil
	}
	m, err := c.org.GetMembership(r.Context(), uc.UserID, orgID)
	if err != nil {
		return lookupErr(err, ErrNotOrgMember)
	}
	if c.cache != nil && c.cache.HasPermission(ScopeOrg, m.Role, permissionKey) {
		return nil
	}
	return ErrInsufficientOrg
}

// RequireTeamPermission checks if the user's team role (or org-level fallback) has the specified permission key.
// System admins bypass.
//
// The org-level fallback consults the user's ORG role and grants a team
// permission only when that org role explicitly holds the team.* key (the
// seeded owner/admin roles do; see migration 000053). It no longer grants
// everything to "rank >= 2", and an org role can never borrow the permissions
// of the team role that happens to share its name.
func (c *Checker) RequireTeamPermission(r *http.Request, orgID, teamID uuid.UUID, permissionKey string) error {
	return c.RequireTeamPermissionCtx(r.Context(), orgID, teamID, permissionKey)
}

// RequireTeamPermissionCtx is RequireTeamPermission for callers that hold a
// context rather than the request: the service layer, which authorizes the
// flat /inboxes and /emails routes after resolving an inbox to its team.
//
// For an API key the result is the intersection of three things, all checked
// on every call: the key's team binding, the key's own scopes, and the
// permissions its creator holds right now. A creator who is demoted after
// minting a key therefore cannot keep using the wider grant through it.
//
// A lookup that fails, rather than finding no team or membership, returns
// ErrCheckFailed wrapping the cause, unless the permission is granted
// regardless.
func (c *Checker) RequireTeamPermissionCtx(ctx context.Context, orgID, teamID uuid.UUID, permissionKey string) error {
	uc := auth.GetUser(ctx)
	if uc == nil {
		return ErrUnauthorized
	}
	// An API key is issued for exactly one team. Without this check it acted
	// with every membership its creator holds, so a key minted for team A
	// could drive team B's routes (and, for an org admin's key, every team in
	// the org) as long as its scopes matched.
	if uc.IsAPIKey() && uc.APIKeyTeamID != teamID {
		return ErrAPIKeyWrongTeam
	}
	if uc.IsAPIKey() && !auth.HasScope(ctx, permissionKey) {
		return ErrAPIKeyScope
	}
	if uc.IsSystemAdmin {
		return nil
	}

	// Bind the route's teamID to its orgID. Every grant below keys off orgID
	// (org-level fallback) or teamID (team membership); without confirming the
	// team actually lives in this org, an admin of their own org could pair that
	// orgID with another org's teamID and act across the tenant boundary.
	teamOrgID, err := c.team.GetTeamOrgID(ctx, teamID)
	if err != nil {
		return lookupErr(err, ErrNotTeamMember)
	}
	if teamOrgID != orgID {
		return ErrNotTeamMember
	}

	// Org-level fallback: only an explicit grant of this team key on the
	// caller's org-scoped role counts. A failed lookup here is kept: if the
	// team role does not grant the permission either, the answer is "could
	// not check", not a denial, since the org role might have granted it.
	m, orgErr := c.org.GetMembership(ctx, uc.UserID, orgID)
	if orgErr == nil && c.cache != nil && c.cache.HasPermission(ScopeOrg, m.Role, permissionKey) {
		return nil
	}
	if orgErr != nil && isNotFound(orgErr) {
		orgErr = nil
	}

	// Team-level check
	tm, err := c.team.GetMembership(ctx, uc.UserID, teamID)
	if err != nil {
		if !isNotFound(err) {
			return checkFailed(err)
		}
		if orgErr != nil {
			return checkFailed(orgErr)
		}
		return ErrNotTeamMember
	}
	if c.cache != nil && c.cache.HasPermission(ScopeTeam, tm.Role, permissionKey) {
		return nil
	}
	if orgErr != nil {
		return checkFailed(orgErr)
	}
	return ErrInsufficientTeam
}

// TeamInOrg reports whether teamID belongs to orgID. Routes that authorize
// without RequireTeamPermission (a creator revoking their own API key) use it
// to bind the URL's {teamId} to its {orgId}.
//
// A missing team is false; a lookup that failed returns an error matching
// ErrCheckFailed.
func (c *Checker) TeamInOrg(ctx context.Context, orgID, teamID uuid.UUID) (bool, error) {
	teamOrgID, err := c.team.GetTeamOrgID(ctx, teamID)
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		return false, checkFailed(err)
	}
	return teamOrgID == orgID, nil
}

// RequireRankAbove checks that the acting user's org role rank is strictly higher than the target user's.
// Used for self-protection on role change operations.
func (c *Checker) RequireRankAbove(r *http.Request, orgID, targetUserID uuid.UUID) error {
	uc := auth.GetUser(r.Context())
	if uc == nil {
		return ErrUnauthorized
	}
	if uc.IsSystemAdmin {
		return nil
	}
	actorMembership, err := c.org.GetMembership(r.Context(), uc.UserID, orgID)
	if err != nil {
		return lookupErr(err, ErrNotOrgMember)
	}
	targetMembership, err := c.org.GetMembership(r.Context(), targetUserID, orgID)
	if err != nil {
		return lookupErr(err, ErrNotOrgMember)
	}
	actorRank := c.cache.GetRank(ScopeOrg, actorMembership.Role)
	targetRank := c.cache.GetRank(ScopeOrg, targetMembership.Role)
	if actorRank <= targetRank {
		return ErrRankTooLow
	}
	return nil
}

// RequireCanGrantOrgRole checks that the acting user may hand out newRole in
// the org: the role's rank must be strictly below the actor's own rank, and the
// owner role can only be granted by an existing owner. System admins are exempt.
// This is what stops an admin from promoting anyone (themselves included, via a
// second account) to admin or owner.
func (c *Checker) RequireCanGrantOrgRole(r *http.Request, orgID uuid.UUID, newRole string) error {
	uc := auth.GetUser(r.Context())
	if uc == nil {
		return ErrUnauthorized
	}
	if uc.IsSystemAdmin {
		return nil
	}
	actor, err := c.org.GetMembership(r.Context(), uc.UserID, orgID)
	if err != nil {
		return lookupErr(err, ErrNotOrgMember)
	}
	if newRole == OrgOwner {
		if actor.Role == OrgOwner {
			return nil
		}
		return errors.New("only an owner can grant the owner role")
	}
	if c.cache == nil {
		return ErrInsufficientOrg
	}
	if c.cache.GetRank(ScopeOrg, newRole) >= c.cache.GetRank(ScopeOrg, actor.Role) {
		return errors.New("cannot grant a role at or above your own rank")
	}
	return nil
}

// RequireTeamRankAbove checks that the acting user outranks the target member
// of the team. It passes when either:
//   - both are team members and the actor's team rank is strictly higher, or
//   - the actor's org role holds org.teams.manage and the actor's org rank is
//     strictly higher than the target's org rank (org admins/owners managing a
//     team they are not part of, without reaching peers or superiors).
//
// System admins bypass. The target must be a member of the team.
func (c *Checker) RequireTeamRankAbove(r *http.Request, orgID, teamID, targetUserID uuid.UUID) error {
	uc := auth.GetUser(r.Context())
	if uc == nil {
		return ErrUnauthorized
	}
	if uc.IsSystemAdmin {
		return nil
	}
	if c.cache == nil {
		return ErrInsufficientTeam
	}
	targetMembership, err := c.team.GetMembership(r.Context(), targetUserID, teamID)
	if err != nil {
		return lookupErr(err, ErrNotTeamMember)
	}

	// A lookup that failed (rather than found nothing) on a path that could
	// have granted the action makes the answer "could not check".
	var failed error
	noteFailure := func(err error) {
		if err != nil && !isNotFound(err) && failed == nil {
			failed = err
		}
	}

	// Team-rank path.
	actorMembership, err := c.team.GetMembership(r.Context(), uc.UserID, teamID)
	if err == nil {
		if c.cache.GetRank(ScopeTeam, actorMembership.Role) > c.cache.GetRank(ScopeTeam, targetMembership.Role) {
			return nil
		}
	}
	noteFailure(err)

	// Org-rank path.
	actorOrg, err := c.org.GetMembership(r.Context(), uc.UserID, orgID)
	if err == nil && c.cache.HasPermission(ScopeOrg, actorOrg.Role, orgTeamOverridePermission) {
		actorRank := c.cache.GetRank(ScopeOrg, actorOrg.Role)
		targetRank := 0
		targetOrg, err := c.org.GetMembership(r.Context(), targetUserID, orgID)
		if err == nil {
			targetRank = c.cache.GetRank(ScopeOrg, targetOrg.Role)
		} else if !isNotFound(err) {
			return checkFailed(err)
		}
		if actorRank > targetRank {
			return nil
		}
	}
	noteFailure(err)
	if failed != nil {
		return checkFailed(failed)
	}
	return ErrRankTooLow
}

// RequireCanGrantTeamRole checks that the actor may give newRole to someone
// in teamID. Team members may grant roles up to their own team rank (a lead
// can add another lead, a member-level manager cannot mint leads). Org roles
// holding org.teams.manage may grant any team role. System admins are exempt.
func (c *Checker) RequireCanGrantTeamRole(r *http.Request, orgID, teamID uuid.UUID, newRole string) error {
	return c.RequireCanGrantTeamRoleCtx(r.Context(), orgID, teamID, newRole)
}

// RequireCanGrantTeamRoleCtx is RequireCanGrantTeamRole for the service
// layer, which applies it to the team roles an invite will hand out.
func (c *Checker) RequireCanGrantTeamRoleCtx(ctx context.Context, orgID, teamID uuid.UUID, newRole string) error {
	uc := auth.GetUser(ctx)
	if uc == nil {
		return ErrUnauthorized
	}
	if uc.IsSystemAdmin {
		return nil
	}
	if c.cache == nil {
		return ErrInsufficientTeam
	}
	actorOrg, orgErr := c.org.GetMembership(ctx, uc.UserID, orgID)
	if orgErr == nil && c.cache.HasPermission(ScopeOrg, actorOrg.Role, orgTeamOverridePermission) {
		return nil
	}
	actor, teamErr := c.team.GetMembership(ctx, uc.UserID, teamID)
	if teamErr == nil && c.cache.GetRank(ScopeTeam, actor.Role) >= c.cache.GetRank(ScopeTeam, newRole) {
		return nil
	}
	for _, err := range []error{orgErr, teamErr} {
		if err != nil && !isNotFound(err) {
			return checkFailed(err)
		}
	}
	return ErrCannotGrantRole
}

// RefreshCache is a convenience method to refresh the permission cache.
func (c *Checker) RefreshCache(ctx context.Context) error {
	if c.cache == nil {
		return nil
	}
	return c.cache.Refresh(ctx)
}

// Cache returns the permission cache for external use (e.g., API key scope validation).
func (c *Checker) Cache() *PermissionCache {
	return c.cache
}
