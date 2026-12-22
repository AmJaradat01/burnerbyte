package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/clientip"

	"github.com/amjaradat01/burnerbyte/internal/domain"
)

type contextKey string

const UserContextKey contextKey = "user"

// How a request authenticated. Stored on the UserContext so authorization code
// can tell an interactive session from an API key or a WebSocket ticket.
const (
	AuthMethodJWT      = "jwt"
	AuthMethodAPIKey   = "api_key"
	AuthMethodWSTicket = "ws_ticket"
)

type UserContext struct {
	UserID        uuid.UUID
	Email         string
	DisplayName   string
	IsSystemAdmin bool
	APIKeyScopes  []string // non-nil only for API key auth

	// AuthMethod is one of the AuthMethod* constants.
	AuthMethod string
	// SessionID is the refresh-token session behind a JWT (or the JWT that
	// bought a WebSocket ticket). uuid.Nil when unknown.
	SessionID uuid.UUID
	// TokenFamily is the refresh-token family behind a JWT (or the JWT that
	// bought a WebSocket ticket). uuid.Nil when unknown.
	TokenFamily uuid.UUID
	// TokenIssuedAt is when the presented access token was minted.
	TokenIssuedAt time.Time
	// APIKeyID and APIKeyTeamID identify the key for API-key auth. A key is
	// issued for one team and acts only within it: team routes for any other
	// team, and inboxes on any other team's domains, are refused.
	APIKeyID     uuid.UUID
	APIKeyTeamID uuid.UUID

	// apiKeyHash and clientIP record what an API-key request presented, so a
	// live connection admitted with the key can be re-validated later
	// (Revalidator) against the key as it then stands: a rotated key no
	// longer matches the hash, and an allowlist edit applies to the address
	// the connection came from.
	apiKeyHash string
	clientIP   string
}

// IsAPIKey reports whether the request authenticated with an API key.
func (uc *UserContext) IsAPIKey() bool {
	if uc == nil {
		return false
	}
	return uc.AuthMethod == AuthMethodAPIKey || uc.APIKeyScopes != nil
}

// APIKeyTeam returns the team an API-key request is bound to. ok is false for
// every other kind of authentication.
func APIKeyTeam(ctx context.Context) (teamID uuid.UUID, ok bool) {
	uc := GetUser(ctx)
	if !uc.IsAPIKey() {
		return uuid.Nil, false
	}
	return uc.APIKeyTeamID, true
}

// APIKeyRepo is the minimal interface for API key validation.
type APIKeyRepo interface {
	GetByHash(ctx context.Context, hash string) (*domain.APIKey, error)
	UpdateLastUsedWithTracking(ctx context.Context, id uuid.UUID, ip string) error
}

// UserRepo is the minimal interface the middleware needs to check password_changed_at.
type UserRepo interface {
	GetByID(ctx context.Context, id uuid.UUID) (*domain.User, error)
}

// SessionRevocationChecker is the interface the middleware needs to check session revocations.
// RevokedAt is the user-wide cut-off ("sign out everywhere"), with
// millisecond precision, or the zero time when none is recorded;
// FamilyRevoked covers a single sign-in (one device's refresh-token family).
type SessionRevocationChecker interface {
	RevokedAt(ctx context.Context, userID uuid.UUID) time.Time
	FamilyRevoked(ctx context.Context, family uuid.UUID) bool
}

// RevokedBy reports whether an access token minted at issuedAt is cut off by
// a user-wide revocation recorded at cutoff (zero: none). Both sides are
// compared in milliseconds, and a token minted in the same millisecond as the
// revocation counts as revoked: comparing whole seconds let a token minted
// in the same second as "sign out everywhere" survive it. The only cost is
// that a brand-new sign-in racing the revocation within that millisecond has
// to sign in again.
func RevokedBy(issuedAt, cutoff time.Time) bool {
	if cutoff.IsZero() {
		return false
	}
	return issuedAt.UnixMilli() <= cutoff.UnixMilli()
}

// checkSessionToken applies the checks every session-backed credential (an
// access token, or the WebSocket ticket or live socket it bought) must pass
// on each use: it must not predate a password change, a user-wide session
// revocation, or the revocation of its own token family. The HTTP
// middleware, the ticket redemption and the live-socket re-validation all
// call it, so the three cannot drift apart.
func checkSessionToken(ctx context.Context, user *domain.User, issuedAt time.Time, family uuid.UUID, rc SessionRevocationChecker) *authError {
	// Milliseconds on both sides: a whole-second iat compared against a
	// microsecond timestamp rejected the very token minted right after
	// registering or changing a password.
	if user.PasswordChangedAt != nil && issuedAt.UnixMilli() < user.PasswordChangedAt.UnixMilli() {
		return &authError{http.StatusUnauthorized, "token invalidated by password change"}
	}
	if rc == nil {
		return nil
	}
	// Sessions revoked after this token was issued: user-wide ("sign out
	// everywhere") or only this token's own family (sign-out, a single
	// session revoked, refresh-token reuse, the session limit).
	if RevokedBy(issuedAt, rc.RevokedAt(ctx, user.ID)) {
		return &authError{http.StatusUnauthorized, "session revoked"}
	}
	if rc.FamilyRevoked(ctx, family) {
		return &authError{http.StatusUnauthorized, "session revoked"}
	}
	return nil
}

// checkAPIKey applies the per-use rules of an API key: not expired, revoked
// or disabled, bound to a team with at least one scope, and used from an
// allowed address. remoteIP is the resolved client address.
func checkAPIKey(key *domain.APIKey, remoteIP string, now time.Time) *authError {
	if key.ExpiresAt != nil && now.After(*key.ExpiresAt) {
		return &authError{http.StatusUnauthorized, "API key expired"}
	}
	if key.RevokedAt != nil {
		return &authError{http.StatusUnauthorized, "API key revoked"}
	}
	if !key.IsActive {
		return &authError{http.StatusUnauthorized, "API key disabled"}
	}
	// A key is meaningless without a team and at least one scope. Handlers
	// historically tested "len(APIKeyScopes) > 0" to recognise key auth, so
	// a scope-less key would have been treated like an unrestricted session;
	// refuse it outright instead.
	if key.TeamID == uuid.Nil || len(key.Scopes) == 0 {
		return &authError{http.StatusUnauthorized, "API key has no team or scopes"}
	}
	// IP allowlist enforcement. The resolved client IP, not r.RemoteAddr: a
	// caller must not be able to satisfy its own allowlist by naming an
	// address in a forwarded header.
	if len(key.AllowedIPs) > 0 && !ipAllowed(remoteIP, key.AllowedIPs) {
		return &authError{http.StatusForbidden, "IP not allowed for this API key"}
	}
	return nil
}

// AllowTokenQueryParam mirrors config.Security.AllowTokenQueryParam. A token
// in a URL is captured by reverse-proxy access logs and browser history, so
// the "?token=" fallback is off unless an operator turns it back on for a
// non-browser client. Browsers use the one-time ?ticket= flow on /ws/* routes.
var AllowTokenQueryParam = false

// authError is a rejection decided by one of the authenticators.
type authError struct {
	status int
	msg    string
}

// Middleware authenticates a request from its Authorization header: either a
// bb_-prefixed API key or a JWT access token. WebSocket tickets are NOT
// accepted here — only WSMiddleware, mounted on the /ws/* upgrade routes,
// redeems them.
func Middleware(tm *TokenManager, userRepo UserRepo, apikeyRepo APIKeyRepo, revocationCache SessionRevocationChecker) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := r.Header.Get("Authorization")
			// WebSocket connections can't set headers. The supported answer is
			// the one-time ticket handled by WSMiddleware; this raw-token
			// fallback is opt-in because the value ends up in URLs.
			if header == "" && AllowTokenQueryParam {
				if t := r.URL.Query().Get("token"); t != "" {
					header = "Bearer " + t
				}
			}
			if header == "" {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing authorization header"})
				return
			}

			parts := strings.SplitN(header, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid authorization format"})
				return
			}

			token := parts[1]

			var uc *UserContext
			var aerr *authError
			if strings.HasPrefix(token, "bb_") && apikeyRepo != nil {
				uc, aerr = authenticateAPIKey(r, token, userRepo, apikeyRepo)
			} else {
				uc, aerr = authenticateJWT(r, token, tm, userRepo, revocationCache)
			}
			if aerr != nil {
				writeJSON(w, aerr.status, map[string]string{"error": aerr.msg})
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), UserContextKey, uc)))
		})
	}
}

func authenticateAPIKey(r *http.Request, token string, userRepo UserRepo, apikeyRepo APIKeyRepo) (*UserContext, *authError) {
	hash := sha256.Sum256([]byte(token))
	keyHash := hex.EncodeToString(hash[:])
	key, err := apikeyRepo.GetByHash(r.Context(), keyHash)
	if err != nil {
		return nil, &authError{http.StatusUnauthorized, "invalid API key"}
	}
	remoteIP := clientip.From(r)
	if aerr := checkAPIKey(key, remoteIP, time.Now()); aerr != nil {
		return nil, aerr
	}

	if err := apikeyRepo.UpdateLastUsedWithTracking(r.Context(), key.ID, remoteIP); err != nil {
		slog.Error("failed to update API key tracking", "error", err, "key_id", key.ID)
	}

	// Resolve the key creator as the user context. The key then acts with
	// the intersection of its scopes and the creator's permissions, and only
	// within the key's own team (APIKeyTeamID).
	user, err := userRepo.GetByID(r.Context(), key.CreatedBy)
	if err != nil {
		return nil, &authError{http.StatusUnauthorized, "API key user not found"}
	}
	scopes := make([]string, len(key.Scopes))
	copy(scopes, key.Scopes)
	return &UserContext{
		UserID:        user.ID,
		Email:         user.Email,
		DisplayName:   user.DisplayName,
		IsSystemAdmin: false, // API keys never grant system admin
		APIKeyScopes:  scopes,
		AuthMethod:    AuthMethodAPIKey,
		APIKeyID:      key.ID,
		APIKeyTeamID:  key.TeamID,
		apiKeyHash:    keyHash,
		clientIP:      remoteIP,
	}, nil
}

func authenticateJWT(r *http.Request, token string, tm *TokenManager, userRepo UserRepo, revocationCache SessionRevocationChecker) (*UserContext, *authError) {
	claims, err := tm.ValidateAccessToken(token)
	if err != nil {
		return nil, &authError{http.StatusUnauthorized, "invalid or expired token"}
	}

	userID, err := uuid.Parse(claims.Subject)
	if err != nil {
		return nil, &authError{http.StatusUnauthorized, "invalid token subject"}
	}

	// Check password_changed_at — reject tokens issued before password change
	user, err := userRepo.GetByID(r.Context(), userID)
	if err != nil {
		slog.Error("auth middleware: failed to get user", "error", err, "user_id", userID)
		return nil, &authError{http.StatusUnauthorized, "user not found"}
	}

	issuedAt := claims.IssuedAtTime()
	if aerr := checkSessionToken(r.Context(), user, issuedAt, claims.FamilyUUID(), revocationCache); aerr != nil {
		return nil, aerr
	}

	return &UserContext{
		UserID:      userID,
		Email:       claims.Email,
		DisplayName: user.DisplayName,
		// From the row, not from claims.IsSystemAdmin. The user is already
		// loaded for the password_changed_at check, and trusting the claim
		// meant a demoted admin kept system-admin until their access token
		// expired — up to the full 15-minute TTL after the privilege was
		// revoked.
		IsSystemAdmin: user.IsSystemAdmin,
		AuthMethod:    AuthMethodJWT,
		SessionID:     claims.SessionUUID(),
		TokenFamily:   claims.FamilyUUID(),
		TokenIssuedAt: issuedAt,
	}, nil
}

// WSMiddleware authenticates WebSocket upgrade requests. A "?ticket=" value is
// redeemed (single use) when present; otherwise the request falls through to
// the ordinary header-based Middleware, which keeps API keys usable by
// non-browser clients that can send headers — still bound to their scopes and
// team. Mount it only on the /ws/* upgrade routes.
func WSMiddleware(tm *TokenManager, userRepo UserRepo, apikeyRepo APIKeyRepo, revocationCache SessionRevocationChecker, tickets TicketResolver) func(http.Handler) http.Handler {
	base := Middleware(tm, userRepo, apikeyRepo, revocationCache)
	return func(next http.Handler) http.Handler {
		headerAuth := base(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ticket := r.URL.Query().Get("ticket")
			if ticket == "" {
				headerAuth.ServeHTTP(w, r)
				return
			}
			// A ticket stands in for a header the browser cannot set on an
			// upgrade. Anything that is not an upgrade can send a header.
			if !isWebSocketUpgrade(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "tickets are only accepted on WebSocket upgrade requests"})
				return
			}
			if tickets == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired ticket"})
				return
			}
			grant, err := tickets.Resolve(r.Context(), ticket)
			if err != nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired ticket"})
				return
			}
			if grant.Purpose != TicketPurposeWebSocket || grant.AuthMethod != AuthMethodJWT {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired ticket"})
				return
			}
			user, err := userRepo.GetByID(r.Context(), grant.UserID)
			if err != nil {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "user not found"})
				return
			}
			// A ticket cannot outlive the access token that bought it: the
			// same password-change and revocation cut-offs apply.
			if aerr := checkSessionToken(r.Context(), user, grant.TokenIssuedAt, grant.TokenFamily, revocationCache); aerr != nil {
				writeJSON(w, aerr.status, map[string]string{"error": aerr.msg})
				return
			}
			ctx := context.WithValue(r.Context(), UserContextKey, &UserContext{
				UserID:        user.ID,
				Email:         user.Email,
				DisplayName:   user.DisplayName,
				IsSystemAdmin: user.IsSystemAdmin,
				AuthMethod:    AuthMethodWSTicket,
				SessionID:     grant.SessionID,
				TokenFamily:   grant.TokenFamily,
				TokenIssuedAt: grant.TokenIssuedAt,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isWebSocketUpgrade(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	for _, v := range strings.Split(r.Header.Get("Connection"), ",") {
		if strings.EqualFold(strings.TrimSpace(v), "upgrade") {
			return true
		}
	}
	return false
}

// extractIP extracts the IP address from a RemoteAddr string, stripping the port.
func extractIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr // already just an IP
	}
	return host
}

// ipAllowed checks if the given IP matches any entry in the allowlist.
// Entries can be exact IPs or CIDR ranges.
func ipAllowed(ip string, allowedIPs []string) bool {
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		return false
	}
	for _, entry := range allowedIPs {
		// Try exact IP match
		if entryIP := net.ParseIP(entry); entryIP != nil {
			if entryIP.Equal(parsedIP) {
				return true
			}
			continue
		}
		// Try CIDR match
		if _, cidr, err := net.ParseCIDR(entry); err == nil {
			if cidr.Contains(parsedIP) {
				return true
			}
		}
	}
	return false
}

// OptionalAuth extracts user context if a token is present but doesn't require it.
// Note: This does not check password_changed_at (would require a DB lookup per request).
// Sensitive operations must use the full auth middleware which performs that check.
func OptionalAuth(tm *TokenManager, revocationCache ...SessionRevocationChecker) func(http.Handler) http.Handler {
	var revCache SessionRevocationChecker
	if len(revocationCache) > 0 {
		revCache = revocationCache[0]
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := r.Header.Get("Authorization")
			if header == "" {
				next.ServeHTTP(w, r)
				return
			}

			parts := strings.SplitN(header, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
				next.ServeHTTP(w, r)
				return
			}

			claims, err := tm.ValidateAccessToken(parts[1])
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}

			userID, err := uuid.Parse(claims.Subject)
			if err != nil {
				next.ServeHTTP(w, r) // Invalid subject — treat as unauthenticated
				return
			}

			// Check if sessions were revoked after this token was issued
			if revCache != nil {
				if RevokedBy(claims.IssuedAtTime(), revCache.RevokedAt(r.Context(), userID)) ||
					revCache.FamilyRevoked(r.Context(), claims.FamilyUUID()) {
					next.ServeHTTP(w, r) // treat as unauthenticated
					return
				}
			}

			ctx := context.WithValue(r.Context(), UserContextKey, &UserContext{
				UserID:        userID,
				Email:         claims.Email,
				IsSystemAdmin: claims.IsSystemAdmin,
				AuthMethod:    AuthMethodJWT,
				SessionID:     claims.SessionUUID(),
				TokenFamily:   claims.FamilyUUID(),
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func RequireSystemAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uc := GetUser(r.Context())
		if uc == nil || !uc.IsSystemAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "system admin required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func GetUser(ctx context.Context) *UserContext {
	uc, _ := ctx.Value(UserContextKey).(*UserContext)
	return uc
}

// HasScope checks if the user context has the required scope.
// Returns true for JWT-authenticated users (no scope restrictions).
// Returns false for API key users missing the required scope.
func HasScope(ctx context.Context, scope string) bool {
	uc := GetUser(ctx)
	if uc == nil {
		return false
	}
	if !uc.IsAPIKey() {
		return true // session auth — no scope restrictions
	}
	for _, s := range uc.APIKeyScopes {
		if s == scope {
			return true
		}
	}
	return false
}

// writeJSON is a minimal helper to avoid importing handler package.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if m, ok := v.(map[string]string); ok {
		b, _ := json.Marshal(m)
		w.Write(b)
	}
}
