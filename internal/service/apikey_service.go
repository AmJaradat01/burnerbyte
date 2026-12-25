package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// ValidScopesProvider returns the set of valid API key scopes.
// When nil, the hardcoded legacy scopes are used as fallback.
type ValidScopesProvider func() []string

type APIKeyService struct {
	accessHook

	repo           *postgres.APIKeyRepo
	scopesProvider ValidScopesProvider
	perms          TeamPermissionChecker
}

// SetTeamPermissionChecker installs the RBAC check that caps a key's scopes
// at what the acting user (and, for a request made with an API key, that
// key) currently holds. Without one, creating, updating or rotating a key is
// refused.
func (s *APIKeyService) SetTeamPermissionChecker(p TeamPermissionChecker) { s.perms = p }

// Errors for key management. Each carries "forbidden" so handlers answer 403.
var (
	errAPIKeyNotCreator = errors.New("forbidden: only the key's creator can change or rotate it; others with team.apikeys.manage may disable or revoke it")
	errAPIKeyNotAllowed = errors.New("forbidden: you may only revoke API keys you created")
)

// requireScopesHeld checks that the actor holds every scope in the team right
// now. A key can never carry a permission its creator lacks, and a request
// made with an API key can never hand out a scope that key lacks: the RBAC
// check intersects the key's scopes with its creator's role.
func (s *APIKeyService) requireScopesHeld(ctx context.Context, actorID, orgID, teamID uuid.UUID, scopes []string) error {
	for _, sc := range scopes {
		if err := requireTeamPermission(ctx, s.perms, actorID, orgID, teamID, sc); err != nil {
			if errors.Is(err, rbac.ErrCheckFailed) {
				return err // could not check: not a refusal
			}
			return fmt.Errorf("forbidden: cannot grant scope %s, which you do not hold in this team", sc)
		}
	}
	return nil
}

// isDisableOnly reports whether input does nothing but deactivate the key.
// That narrows what the key can do and reveals nothing, so a manager other
// than the creator may apply it.
func isDisableOnly(input domain.UpdateAPIKeyInput) bool {
	return input.IsActive != nil && !*input.IsActive &&
		input.Name == nil && input.Description == nil && len(input.Scopes) == 0 &&
		input.ExpiresAt == nil && input.AllowedIPs == nil
}

func NewAPIKeyService(repo *postgres.APIKeyRepo, opts ...func(*APIKeyService)) *APIKeyService {
	s := &APIKeyService{repo: repo}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// WithScopesProvider sets a dynamic scopes provider for API key validation.
func WithScopesProvider(provider ValidScopesProvider) func(*APIKeyService) {
	return func(s *APIKeyService) {
		s.scopesProvider = provider
	}
}

func (s *APIKeyService) isValidScope(scope string) bool {
	if s.scopesProvider != nil {
		for _, valid := range s.scopesProvider() {
			if valid == scope {
				return true
			}
		}
	}
	return false
}

// ValidateIPs validates that each entry is a valid IPv4, IPv6, or CIDR string.
func ValidateIPs(ips []string) error {
	for _, entry := range ips {
		if net.ParseIP(entry) != nil {
			continue
		}
		if _, _, err := net.ParseCIDR(entry); err == nil {
			continue
		}
		return fmt.Errorf("invalid IP/CIDR: %s", entry)
	}
	return nil
}

// Generate creates a key for userID in teamID (which belongs to orgID). Every
// requested scope must be held by userID in the team right now, and, when the
// request itself is made with an API key, by that key as well.
func (s *APIKeyService) Generate(ctx context.Context, orgID, teamID, userID uuid.UUID, input domain.CreateAPIKeyInput) (*domain.APIKey, error) {
	if input.Name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if len(input.Scopes) == 0 {
		return nil, fmt.Errorf("at least one scope is required")
	}
	for _, sc := range input.Scopes {
		if !s.isValidScope(sc) {
			return nil, fmt.Errorf("invalid scope: %s", sc)
		}
	}
	if err := s.requireScopesHeld(ctx, userID, orgID, teamID, input.Scopes); err != nil {
		return nil, err
	}

	if len(input.AllowedIPs) > 0 {
		if err := ValidateIPs(input.AllowedIPs); err != nil {
			return nil, err
		}
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("failed to generate key: %w", err)
	}
	rawKey := "bb_" + hex.EncodeToString(raw)
	hash := sha256.Sum256([]byte(rawKey))

	var expiresAt *time.Time
	if input.ExpiresIn != nil {
		d, err := time.ParseDuration(*input.ExpiresIn)
		if err != nil {
			return nil, fmt.Errorf("invalid expires_in")
		}
		if d <= 0 {
			return nil, fmt.Errorf("expires_in must be positive")
		}
		t := time.Now().Add(d)
		expiresAt = &t
	}

	k := &domain.APIKey{
		ID:          uuid.New(),
		TeamID:      teamID,
		CreatedBy:   userID,
		KeyHash:     hex.EncodeToString(hash[:]),
		KeyPrefix:   rawKey[:11],
		Name:        input.Name,
		Description: input.Description,
		Scopes:      input.Scopes,
		IsActive:    true,
		AllowedIPs:  input.AllowedIPs,
		ExpiresAt:   expiresAt,
		RawKey:      rawKey,
	}
	if err := s.repo.Create(ctx, k); err != nil {
		return nil, err
	}
	return k, nil
}

func (s *APIKeyService) Get(ctx context.Context, teamID, keyID uuid.UUID) (*domain.APIKey, error) {
	k, err := s.repo.GetByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if k.TeamID != teamID {
		return nil, fmt.Errorf("API key not found")
	}
	return k, nil
}

// List is a page of the team's keys, their number and how many are active.
func (s *APIKeyService) List(ctx context.Context, teamID uuid.UUID, includeRevoked bool, page, perPage int) ([]domain.APIKey, int, postgres.APIKeySummary, error) {
	if page < 1 {
		page = 1
	}
	perPage = domain.ClampPerPage(perPage)
	return s.repo.ListByTeam(ctx, teamID, includeRevoked, page, perPage)
}

// Update changes a key. Only the key's creator may change it, and the
// resulting scopes must all be held by the creator (and by the calling key,
// for a request made with one) right now. Anyone else with
// team.apikeys.manage may only disable it: rewriting another member's key
// (its scopes, IP allowlist or expiry) and then rotating it was a way to take
// it over.
func (s *APIKeyService) Update(ctx context.Context, orgID, teamID, keyID, actorID uuid.UUID, input domain.UpdateAPIKeyInput) (*domain.APIKey, error) {
	k, err := s.repo.GetByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if k.TeamID != teamID {
		return nil, fmt.Errorf("API key not found")
	}
	if k.RevokedAt != nil {
		return nil, fmt.Errorf("cannot modify revoked key")
	}
	if k.CreatedBy != actorID && !isDisableOnly(input) {
		return nil, errAPIKeyNotCreator
	}

	// Validate scopes if provided
	if len(input.Scopes) > 0 {
		for _, sc := range input.Scopes {
			if !s.isValidScope(sc) {
				return nil, fmt.Errorf("invalid scope: %s", sc)
			}
		}
	}

	// Validate IPs if provided
	if input.AllowedIPs != nil && len(*input.AllowedIPs) > 0 {
		if err := ValidateIPs(*input.AllowedIPs); err != nil {
			return nil, err
		}
	}

	if k.CreatedBy == actorID && !isDisableOnly(input) {
		final := k.Scopes
		if len(input.Scopes) > 0 {
			final = input.Scopes
		}
		if err := s.requireScopesHeld(ctx, actorID, orgID, teamID, final); err != nil {
			return nil, err
		}
	}

	if err := s.repo.Update(ctx, keyID, input); err != nil {
		return nil, err
	}
	// Disabling the key, narrowing its scopes or allowlist, or bringing its
	// expiry forward takes effect on its open sockets now.
	s.accessChanged(ctx, auth.AccessChange{APIKeyID: keyID})

	// Return the updated key
	return s.repo.GetByID(ctx, keyID)
}

// Rotate issues a new secret for a key and returns it once. Only the key's
// creator may rotate it, since the response carries a working credential
// that authenticates as the creator, and the key's scopes must still be held
// by the creator (and by the calling key, for a request made with one).
func (s *APIKeyService) Rotate(ctx context.Context, orgID, teamID, keyID, actorID uuid.UUID) (*domain.APIKey, error) {
	k, err := s.repo.GetByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if k.TeamID != teamID {
		return nil, fmt.Errorf("API key not found")
	}
	if k.RevokedAt != nil {
		return nil, fmt.Errorf("cannot modify revoked key")
	}
	if !k.IsActive {
		return nil, fmt.Errorf("cannot rotate inactive key")
	}
	if k.CreatedBy != actorID {
		return nil, errAPIKeyNotCreator
	}
	if err := s.requireScopesHeld(ctx, actorID, orgID, teamID, k.Scopes); err != nil {
		return nil, err
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("failed to generate key: %w", err)
	}
	rawKey := "bb_" + hex.EncodeToString(raw)
	hash := sha256.Sum256([]byte(rawKey))
	newHash := hex.EncodeToString(hash[:])
	newPrefix := rawKey[:11]

	if err := s.repo.RotateKey(ctx, keyID, newHash, newPrefix); err != nil {
		return nil, err
	}
	// Sockets opened with the old secret close: it is no longer a key.
	s.accessChanged(ctx, auth.AccessChange{APIKeyID: keyID})

	// Return the key with the new raw key (shown once)
	updated, err := s.repo.GetByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	updated.RawKey = rawKey
	return updated, nil
}

// Revoke revokes a key. The creator may always revoke their own key,
// whatever their role; anyone else needs canManage (team.apikeys.manage,
// resolved by the caller).
func (s *APIKeyService) Revoke(ctx context.Context, teamID, keyID, userID uuid.UUID, canManage bool) error {
	k, err := s.repo.GetByID(ctx, keyID)
	if err != nil {
		return err
	}
	if k.TeamID != teamID {
		return fmt.Errorf("API key not found")
	}
	if k.CreatedBy != userID && !canManage {
		return errAPIKeyNotAllowed
	}
	if err := s.repo.SoftRevoke(ctx, keyID, userID); err != nil {
		return err
	}
	s.accessChanged(ctx, auth.AccessChange{APIKeyID: keyID})
	return nil
}

func (s *APIKeyService) BulkRevoke(ctx context.Context, teamID, userID uuid.UUID, input domain.BulkRevokeInput) (*domain.BulkRevokeResult, error) {
	if len(input.KeyIDs) == 0 {
		return nil, fmt.Errorf("key_ids is required")
	}
	revoked, skipped, err := s.repo.BulkSoftRevoke(ctx, teamID, input.KeyIDs, userID)
	if err != nil {
		return nil, err
	}
	if revoked > 0 {
		// Skipped ids were not revoked; waking their sockets is harmless.
		for _, id := range input.KeyIDs {
			s.accessChanged(ctx, auth.AccessChange{APIKeyID: id})
		}
	}
	if skipped == nil {
		skipped = []uuid.UUID{}
	}
	return &domain.BulkRevokeResult{
		Revoked: revoked,
		Skipped: skipped,
	}, nil
}

func (s *APIKeyService) ValidateAndResolve(ctx context.Context, rawKey string, remoteIP string) (*domain.APIKey, error) {
	hash := sha256.Sum256([]byte(rawKey))
	keyHash := hex.EncodeToString(hash[:])

	key, err := s.repo.GetByHash(ctx, keyHash)
	if err != nil {
		return nil, fmt.Errorf("invalid API key")
	}

	if key.ExpiresAt != nil && time.Now().After(*key.ExpiresAt) {
		return nil, fmt.Errorf("API key expired")
	}

	if key.RevokedAt != nil {
		return nil, fmt.Errorf("API key revoked")
	}

	if !key.IsActive {
		return nil, fmt.Errorf("API key disabled")
	}

	_ = s.repo.UpdateLastUsedWithTracking(ctx, key.ID, remoteIP)
	return key, nil
}
