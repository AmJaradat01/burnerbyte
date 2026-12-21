package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// WebSocket tickets exist because a browser cannot set an Authorization
// header on a WebSocket upgrade. A ticket is a short-lived, single-use
// stand-in for the caller's access token on exactly that request.
//
// Two things used to be wrong with them. POST /ws/ticket accepted API-key
// authentication, and the main auth middleware honoured ?ticket= on every
// authenticated route, building a UserContext from the user row with no
// API-key scopes and the account's real system-admin flag. A scoped API key
// could therefore be exchanged for a full, unscoped — and for an admin's key,
// system-admin — session on any endpoint.
//
// Now a ticket can only be minted from an interactive (JWT) session, it
// records where it came from, and it is only accepted by WSMiddleware, which
// is mounted on the /ws/* upgrade routes alone.

// TicketPurposeWebSocket is the only purpose a ticket is currently issued for.
const TicketPurposeWebSocket = "ws"

// DefaultTicketTTL is how long a freshly minted ticket stays redeemable.
const DefaultTicketTTL = 30 * time.Second

// ErrTicketInvalid is returned for unknown, expired or already-used tickets.
var ErrTicketInvalid = errors.New("invalid or expired ticket")

// TicketGrant is the provenance recorded with a ticket when it is issued.
type TicketGrant struct {
	UserID uuid.UUID `json:"user_id"`
	// Purpose is what the ticket may be redeemed for ("ws").
	Purpose string `json:"purpose"`
	// AuthMethod is how the issuing request authenticated. Only "jwt" is ever
	// issued; it is stored so a redeemer can refuse anything else.
	AuthMethod string `json:"auth_method"`
	// SessionID is the refresh-token session behind the issuing access token
	// (uuid.Nil for tokens minted before the sid claim existed).
	SessionID uuid.UUID `json:"session_id"`
	// TokenFamily is the refresh-token family of the issuing access token, so
	// signing that device out also stops its tickets (uuid.Nil when unknown).
	TokenFamily uuid.UUID `json:"token_family,omitempty"`
	// TokenIssuedAt is when the issuing access token was minted. Redemption
	// re-applies the password-change and revocation checks against it, so a
	// ticket cannot outlive the token that bought it.
	TokenIssuedAt time.Time `json:"token_issued_at"`
	IssuedAt      time.Time `json:"issued_at"`
}

// TicketIssuer mints tickets.
type TicketIssuer interface {
	Issue(ctx context.Context, grant TicketGrant) (string, error)
}

// TicketResolver redeems a ticket. Resolution consumes the ticket.
type TicketResolver interface {
	Resolve(ctx context.Context, ticket string) (*TicketGrant, error)
}

// RedisTicketStore keeps tickets in Redis under ws_ticket:<ticket>.
type RedisTicketStore struct {
	rdb *redis.Client
	ttl time.Duration
}

// NewTicketStore returns a Redis-backed ticket store. A non-positive ttl uses
// DefaultTicketTTL.
func NewTicketStore(rdb *redis.Client, ttl time.Duration) *RedisTicketStore {
	if ttl <= 0 {
		ttl = DefaultTicketTTL
	}
	return &RedisTicketStore{rdb: rdb, ttl: ttl}
}

func ticketKey(ticket string) string { return "ws_ticket:" + ticket }

// Issue stores the grant and returns an unguessable ticket value.
func (s *RedisTicketStore) Issue(ctx context.Context, grant TicketGrant) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate ticket: %w", err)
	}
	ticket := hex.EncodeToString(b)
	if grant.IssuedAt.IsZero() {
		grant.IssuedAt = time.Now()
	}
	raw, err := json.Marshal(grant)
	if err != nil {
		return "", fmt.Errorf("marshal ticket: %w", err)
	}
	if err := s.rdb.Set(ctx, ticketKey(ticket), raw, s.ttl).Err(); err != nil {
		return "", fmt.Errorf("store ticket: %w", err)
	}
	return ticket, nil
}

// Resolve consumes the ticket (GETDEL) and returns its grant. Tickets in the
// pre-provenance format (a bare user ID) are refused: their origin is unknown.
func (s *RedisTicketStore) Resolve(ctx context.Context, ticket string) (*TicketGrant, error) {
	if ticket == "" {
		return nil, ErrTicketInvalid
	}
	val, err := s.rdb.GetDel(ctx, ticketKey(ticket)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrTicketInvalid
		}
		return nil, fmt.Errorf("resolve ticket: %w", err)
	}
	var g TicketGrant
	if err := json.Unmarshal([]byte(val), &g); err != nil || g.UserID == uuid.Nil {
		return nil, ErrTicketInvalid
	}
	return &g, nil
}

// IssueWSTicketHandler serves POST /ws/ticket. Only an interactive session
// may buy a ticket: API keys are refused (a key that needs a socket can send
// its Authorization header on the upgrade itself, where it stays subject to
// its scopes and team), and a ticket-authenticated request cannot mint
// another ticket.
func IssueWSTicketHandler(issuer TicketIssuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uc := GetUser(r.Context())
		if uc == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if uc.AuthMethod != AuthMethodJWT {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "WebSocket tickets can only be issued to an interactive session"})
			return
		}
		ticket, err := issuer.Issue(r.Context(), TicketGrant{
			UserID:        uc.UserID,
			Purpose:       TicketPurposeWebSocket,
			AuthMethod:    uc.AuthMethod,
			SessionID:     uc.SessionID,
			TokenFamily:   uc.TokenFamily,
			TokenIssuedAt: uc.TokenIssuedAt,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to issue ticket"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"ticket": ticket})
	}
}
