package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// ===========================================================================
// Live sockets stop when access is withdrawn — end to end.
//
// Each case signs in through the real AuthService, buys a ticket, opens a
// socket through the real WSMiddleware and handlers, withdraws access through
// the real service call, and expects the server to close the socket with the
// matching close code. The guard's periodic interval is an hour unless a case
// says otherwise, so these closes come from the announced access changes.
// ===========================================================================

const liveTestPassword = "Correct-Horse-9-battery"

type liveStack struct {
	t        *testing.T
	pool     *pgxpool.Pool
	srv      *httptest.Server
	authSvc  *service.AuthService
	orgSvc   *service.OrgService
	teamSvc  *service.TeamService
	keySvc   *service.APIKeyService
	inboxSvc *service.InboxService
	registry *realtime.AccessRegistry
	permC    *rbac.PermissionCache
}

type liveRoleSource struct{ repo *postgres.RoleRepo }

func (a liveRoleSource) ListRoles(ctx context.Context, scope string) ([]rbac.Role, error) {
	pgRoles, err := a.repo.ListRoles(ctx, scope)
	if err != nil {
		return nil, err
	}
	roles := make([]rbac.Role, len(pgRoles))
	for i, r := range pgRoles {
		roles[i] = rbac.Role{Value: r.Value, Rank: r.Rank, Permissions: r.Permissions}
	}
	return roles, nil
}

// newLiveStack wires the services, the socket guard and the /ws routes as
// cmd/api does. interval is the guard's periodic re-check; push selects
// whether access changes are announced to open sockets.
func newLiveStack(t *testing.T, interval time.Duration, push bool) *liveStack {
	t.Helper()
	return newLiveStackWith(t, interval, push, nil)
}

// newLiveStackWith is newLiveStack with the team repository the inbox
// permission checker reads through replaced by wrapTeam's result (nil keeps
// the real one), so a case can make those lookups fail.
func newLiveStackWith(t *testing.T, interval time.Duration, push bool, wrapTeam func(*postgres.TeamRepo) rbac.TeamMembershipRepo) *liveStack {
	t.Helper()
	pool := handlerTestPool(t)
	ctx := context.Background()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := &config.Config{JWT: config.JWTConfig{
		Secret:     "live-socket-test-secret-at-least-32-bytes",
		AccessTTL:  15 * time.Minute,
		RefreshTTL: time.Hour,
	}}
	cfg.Password.BcryptCost = 4
	cfg.Defaults.MaxSessionsPerUser = 5
	cfg.Defaults.MaxTeams = 50

	tokens := auth.NewTokenManager(cfg.JWT)
	userRepo := postgres.NewUserRepo(pool)
	sessionRepo := postgres.NewSessionRepo(pool)
	orgRepo := postgres.NewOrgRepo(pool)
	teamRepo := postgres.NewTeamRepo(pool)
	inboxRepo := postgres.NewInboxRepo(pool)
	apikeyRepo := postgres.NewAPIKeyRepo(pool)

	registry := realtime.NewAccessRegistry()
	publisher := realtime.NewAccessPublisher(rdb, registry)
	revCache := auth.NewSessionRevocationCache(rdb, cfg.JWT.AccessTTL)

	authSvc := service.NewAuthService(pool, userRepo, sessionRepo, nil, nil, orgRepo, nil, nil, teamRepo, nil,
		tokens, auth.NewLockout(rdb, 50, time.Minute), nil, cfg, revCache, nil, nil)
	orgSvc := service.NewOrgService(pool, orgRepo, teamRepo, userRepo, nil, nil, "", 0)
	orgSvc.SetMemberAccessDeps(inboxRepo, nil, sessionRepo, revCache)
	teamSvc := service.NewTeamService(pool, teamRepo, orgRepo, userRepo, nil, cfg)
	teamSvc.SetInboxDeps(inboxRepo, nil)
	keySvc := service.NewAPIKeyService(apikeyRepo)
	inboxSvc := service.NewInboxService(pool, inboxRepo, redisrepo.NewInboxRepo(rdb), postgres.NewDomainAssignmentRepo(pool),
		postgres.NewDomainRepo(pool), orgRepo, teamRepo, nil, cfg)

	permCache, err := rbac.NewPermissionCache(ctx, liveRoleSource{postgres.NewRoleRepo(pool)})
	if err != nil {
		t.Fatal(err)
	}
	prev := rbac.DefaultCache()
	rbac.SetDefaultCache(permCache)
	t.Cleanup(func() { rbac.SetDefaultCache(prev) })
	var checkerTeams rbac.TeamMembershipRepo = teamRepo
	if wrapTeam != nil {
		checkerTeams = wrapTeam(teamRepo)
	}
	inboxSvc.SetTeamPermissionChecker(rbac.NewChecker(orgRepo, checkerTeams, permCache))

	if push {
		revCache.SetAccessNotifier(publisher)
		authSvc.SetAccessNotifier(publisher)
		orgSvc.SetAccessNotifier(publisher)
		teamSvc.SetAccessNotifier(publisher)
		keySvc.SetAccessNotifier(publisher)
		inboxSvc.SetAccessNotifier(publisher)
	}

	guard := NewLiveSocketGuard(auth.NewRevalidator(userRepo, apikeyRepo, revCache, sessionRepo, cfg.JWT.AccessTTL), registry, interval)
	origins := []string{"*"}
	ws := NewWSHandler(realtime.NewHub(), inboxSvc, origins, guard)
	notif := NewNotifWSHandler(realtime.NewNotifHub(), origins, guard)
	admin := NewAdminWSHandler(realtime.NewAdminHub(), origins, guard)
	tickets := auth.NewTicketStore(rdb, time.Minute)

	r := chi.NewRouter()
	r.With(auth.Middleware(tokens, userRepo, apikeyRepo, revCache)).Post("/ws/ticket", auth.IssueWSTicketHandler(tickets))
	r.Group(func(r chi.Router) {
		r.Use(auth.WSMiddleware(tokens, userRepo, apikeyRepo, revCache, tickets))
		r.Get("/ws/inboxes/{inboxId}", ws.InboxWS)
		r.Get("/ws/notifications", notif.NotificationsWS)
		r.Get("/ws/admin-stats", admin.AdminStatsWS)
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	return &liveStack{t: t, pool: pool, srv: srv, authSvc: authSvc, orgSvc: orgSvc, teamSvc: teamSvc,
		keySvc: keySvc, inboxSvc: inboxSvc, registry: registry, permC: permCache}
}

func (s *liveStack) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.pool.Exec(context.Background(), sql, args...); err != nil {
		s.t.Fatalf("exec %q: %v", sql, err)
	}
}

// liveUser seeds an account with a password and returns its id and email.
func (s *liveStack) liveUser(admin bool) (uuid.UUID, string) {
	s.t.Helper()
	id := uuid.New()
	email := "live-" + id.String()[:12] + "@example.com"
	hash, err := auth.HashPassword(liveTestPassword, config.PasswordConfig{BcryptCost: 4})
	if err != nil {
		s.t.Fatal(err)
	}
	s.exec(`INSERT INTO users (id, email, display_name, password_hash, email_verified, is_system_admin) VALUES ($1,$2,'Live',$3,TRUE,$4)`,
		id, email, hash, admin)
	s.t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM users WHERE id=$1`, id)
	})
	return id, email
}

type liveSignIn struct {
	access, refresh string
	sessionID       uuid.UUID
}

func (s *liveStack) signIn(email, userAgent string) liveSignIn {
	s.t.Helper()
	_, pair, err := s.authSvc.Login(context.Background(), domain.LoginInput{Email: email, Password: liveTestPassword}, "198.51.100.7", userAgent)
	if err != nil {
		s.t.Fatalf("login: %v", err)
	}
	return liveSignIn{access: pair.AccessToken, refresh: pair.RefreshToken, sessionID: s.sessionOf(pair.AccessToken)}
}

func (s *liveStack) claimsOf(access string) *auth.Claims {
	s.t.Helper()
	tm := auth.NewTokenManager(config.JWTConfig{Secret: "live-socket-test-secret-at-least-32-bytes"})
	claims, err := tm.ValidateAccessToken(access)
	if err != nil {
		s.t.Fatal(err)
	}
	return claims
}

func (s *liveStack) sessionOf(access string) uuid.UUID { return s.claimsOf(access).SessionUUID() }
func (s *liveStack) familyOf(access string) uuid.UUID  { return s.claimsOf(access).FamilyUUID() }

func (s *liveStack) ticket(access string) string {
	s.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, s.srv.URL+"/ws/ticket", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct{ Ticket string }
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusOK || body.Ticket == "" {
		s.t.Fatalf("ticket: status %d", resp.StatusCode)
	}
	return body.Ticket
}

// open dials path with a fresh ticket bought by access and waits until the
// guard watches the socket.
func (s *liveStack) open(path, access string) *websocket.Conn {
	s.t.Helper()
	sel := auth.AccessChange{Family: s.familyOf(access)}
	before := s.registry.Count(sel)
	url := "ws" + strings.TrimPrefix(s.srv.URL, "http") + path + "?ticket=" + s.ticket(access)
	conn, resp, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		s.t.Fatalf("dial %s: %v (status %d)", path, err, status)
	}
	s.t.Cleanup(func() { _ = conn.Close() })
	waitFor(s.t, func() bool { return s.registry.Count(sel) > before })
	return conn
}

// openWithKey dials path authenticating with an API key header.
func (s *liveStack) openWithKey(path string, keyID uuid.UUID, rawKey string) *websocket.Conn {
	s.t.Helper()
	sel := auth.AccessChange{APIKeyID: keyID}
	before := s.registry.Count(sel)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+rawKey)
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(s.srv.URL, "http")+path, h)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		s.t.Fatalf("dial %s with key: %v (status %d)", path, err, status)
	}
	s.t.Cleanup(func() { _ = conn.Close() })
	waitFor(s.t, func() bool { return s.registry.Count(sel) > before })
	return conn
}

// stillOpen asserts the server has not closed conn within d. A read that
// times out leaves a gorilla connection unusable, so call it last.
func stillOpen(t *testing.T, conn *websocket.Conn, d time.Duration) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(d))
	_, _, err := conn.ReadMessage()
	var ce *websocket.CloseError
	if errors.As(err, &ce) {
		t.Fatalf("socket closed with %d (%s), want it open", ce.Code, ce.Text)
	}
	var ne interface{ Timeout() bool }
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("socket ended: %v", err)
	}
}

func wantClose(t *testing.T, conn *websocket.Conn, code int) {
	t.Helper()
	if got := expectClose(t, conn, 5*time.Second); got != code {
		t.Fatalf("close code %d, want %d", got, code)
	}
}

// inboxWorld is an org with a team, a verified domain assigned to it, and a
// member who created an inbox there.
type inboxWorld struct {
	org, team, user, inbox uuid.UUID
	email                  string
}

func (s *liveStack) inboxWorld(teamRole string) inboxWorld {
	s.t.Helper()
	var w inboxWorld
	w.user, w.email = s.liveUser(false)
	w.org, w.team = uuid.New(), uuid.New()
	short := w.org.String()[:8]
	s.exec(`INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`, w.org, "Live "+short, "live-"+short)
	s.t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), `DELETE FROM organizations WHERE id=$1`, w.org) })
	s.exec(`INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,$3,$4,'{}'::jsonb)`, w.team, w.org, "Team "+short, "team-"+short)
	s.exec(`INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,'member')`, uuid.New(), w.user, w.org)
	s.exec(`INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1,$2,$3,$4)`, uuid.New(), w.user, w.team, teamRole)
	// A second lead, so the member can be demoted or removed.
	lead, _ := s.liveUser(false)
	s.exec(`INSERT INTO org_memberships (id, user_id, org_id, role) VALUES ($1,$2,$3,'owner')`, uuid.New(), lead, w.org)
	s.exec(`INSERT INTO team_memberships (id, user_id, team_id, role) VALUES ($1,$2,$3,'lead')`, uuid.New(), lead, w.team)

	domainID, assignment := uuid.New(), uuid.New()
	domainName := "live-" + domainID.String()[:12] + ".example.com"
	s.exec(`INSERT INTO domains (id, org_id, domain_name, mx_verified, txt_verified) VALUES ($1,$2,$3,TRUE,TRUE)`, domainID, w.org, domainName)
	s.exec(`INSERT INTO domain_assignments (id, team_id, domain_id, access_level, settings) VALUES ($1,$2,$3,'full','{}'::jsonb)`, assignment, w.team, domainID)
	w.inbox = uuid.New()
	local := "i" + w.inbox.String()[:10]
	s.exec(`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,TRUE,$7)`, w.inbox, assignment, domainID, w.user, local, local+"@"+domainName, time.Now().Add(time.Hour))
	return w
}

// seedKey inserts an API key for the world's member and returns its id and
// raw secret.
func (s *liveStack) seedKey(w inboxWorld, expiresAt *time.Time) (uuid.UUID, string) {
	s.t.Helper()
	id := uuid.New()
	raw := "bb_" + strings.ReplaceAll(uuid.New().String(), "-", "")
	sum := sha256.Sum256([]byte(raw))
	s.exec(`INSERT INTO api_keys (id, team_id, created_by, key_hash, key_prefix, name, scopes, is_active, expires_at)
		VALUES ($1,$2,$3,$4,$5,'live','["team.inboxes.view","team.emails.view"]'::jsonb,TRUE,$6)`,
		id, w.team, w.user, hex.EncodeToString(sum[:]), raw[:11], expiresAt)
	return id, raw
}

func ctxAs(userID uuid.UUID) context.Context {
	return context.WithValue(context.Background(), auth.UserContextKey, &auth.UserContext{UserID: userID, AuthMethod: auth.AuthMethodJWT})
}

func TestIntegration_LiveSockets_SessionRevocation(t *testing.T) {
	s := newLiveStack(t, time.Hour, true)
	// The system admins made here must stay admins while the test runs.
	sweeplock.Shared(t, s.pool)
	ctx := context.Background()

	t.Run("sign-out closes that sign-in's socket only", func(t *testing.T) {
		_, email := s.liveUser(false)
		laptop, phone := s.signIn(email, "laptop"), s.signIn(email, "phone")
		laptopWS := s.open("/ws/notifications", laptop.access)
		phoneWS := s.open("/ws/notifications", phone.access)
		if _, err := s.authSvc.Logout(ctx, laptop.refresh); err != nil {
			t.Fatal(err)
		}
		wantClose(t, laptopWS, closeAuthRevoked)
		stillOpen(t, phoneWS, 300*time.Millisecond)
	})

	t.Run("sign out everywhere", func(t *testing.T) {
		uid, email := s.liveUser(false)
		a, b := s.signIn(email, "a"), s.signIn(email, "b")
		wsA, wsB := s.open("/ws/notifications", a.access), s.open("/ws/notifications", b.access)
		if _, err := s.authSvc.RevokeAllSessions(ctx, uid); err != nil {
			t.Fatal(err)
		}
		wantClose(t, wsA, closeAuthRevoked)
		wantClose(t, wsB, closeAuthRevoked)
	})

	t.Run("password change closes every socket opened before it", func(t *testing.T) {
		uid, email := s.liveUser(false)
		mine, other := s.signIn(email, "mine"), s.signIn(email, "other")
		mineWS, otherWS := s.open("/ws/notifications", mine.access), s.open("/ws/notifications", other.access)
		pair, err := s.authSvc.ChangePassword(ctx, uid, domain.ChangePasswordInput{
			CurrentPassword: liveTestPassword, NewPassword: "An0ther-Correct-horse-battery",
		}, mine.sessionID, "198.51.100.7", "mine")
		if err != nil {
			t.Fatal(err)
		}
		wantClose(t, mineWS, closeAuthRevoked)
		wantClose(t, otherWS, closeAuthRevoked)
		waitFor(t, func() bool { return s.registry.Count(auth.AccessChange{UserID: uid}) == 0 })
		// The session that changed the password reconnects with its new token.
		stillOpen(t, s.open("/ws/notifications", pair.AccessToken), 300*time.Millisecond)
	})

	t.Run("revoking one session", func(t *testing.T) {
		uid, email := s.liveUser(false)
		keep, drop := s.signIn(email, "keep"), s.signIn(email, "drop")
		keepWS, dropWS := s.open("/ws/notifications", keep.access), s.open("/ws/notifications", drop.access)
		if err := s.authSvc.RevokeSession(ctx, uid, drop.sessionID); err != nil {
			t.Fatal(err)
		}
		wantClose(t, dropWS, closeAuthRevoked)
		stillOpen(t, keepWS, 300*time.Millisecond)
	})

	t.Run("session-limit eviction", func(t *testing.T) {
		uid, email := s.liveUser(false)
		s.exec(`UPDATE users SET max_sessions = 1 WHERE id = $1`, uid)
		first := s.signIn(email, "first")
		firstWS := s.open("/ws/notifications", first.access)
		second := s.signIn(email, "second") // evicts the first sign-in
		wantClose(t, firstWS, closeAuthRevoked)
		stillOpen(t, s.open("/ws/notifications", second.access), 300*time.Millisecond)
	})

	t.Run("refresh-token reuse revokes the family", func(t *testing.T) {
		_, email := s.liveUser(false)
		in := s.signIn(email, "victim")
		ws := s.open("/ws/notifications", in.access)
		if _, err := s.authSvc.Refresh(ctx, in.refresh, "198.51.100.7", "victim"); err != nil {
			t.Fatal(err)
		}
		// The rotated token replayed from another client.
		if _, err := s.authSvc.Refresh(ctx, in.refresh, "203.0.113.50", "thief"); !errors.Is(err, service.ErrRefreshTokenReused) {
			t.Fatalf("replay: %v", err)
		}
		wantClose(t, ws, closeAuthRevoked)
	})

	t.Run("account deletion", func(t *testing.T) {
		uid, email := s.liveUser(false)
		in := s.signIn(email, "x")
		ws := s.open("/ws/notifications", in.access)
		if err := s.authSvc.DeleteAccount(ctx, uid, in.sessionID, domain.DeleteAccountInput{Password: liveTestPassword}, "198.51.100.7"); err != nil {
			t.Fatal(err)
		}
		wantClose(t, ws, closeAuthRevoked)
	})

	t.Run("system admin demoted", func(t *testing.T) {
		// Another system admin, so the demotion is not refused as removing
		// the last one.
		s.liveUser(true)
		uid, email := s.liveUser(true)
		in := s.signIn(email, "x")
		adminWS := s.open("/ws/admin-stats", in.access)
		notifWS := s.open("/ws/notifications", in.access)
		off := false
		if _, err := s.authSvc.AdminUpdateUser(ctx, uid, service.AdminUserUpdate{IsSystemAdmin: &off}); err != nil {
			t.Fatal(err)
		}
		wantClose(t, adminWS, closeForbidden)
		stillOpen(t, notifWS, 300*time.Millisecond) // the session itself is fine
	})
}

func TestIntegration_LiveSockets_InboxAccess(t *testing.T) {
	s := newLiveStack(t, time.Hour, true)
	ctx := context.Background()

	t.Run("inbox deleted", func(t *testing.T) {
		w := s.inboxWorld("member")
		ws := s.open("/ws/inboxes/"+w.inbox.String(), s.signIn(w.email, "x").access)
		if _, err := s.inboxSvc.DeleteInbox(ctxAs(w.user), w.inbox, w.user); err != nil {
			t.Fatal(err)
		}
		wantClose(t, ws, closeNotFound)
	})

	t.Run("removed from the team", func(t *testing.T) {
		w := s.inboxWorld("member")
		ws := s.open("/ws/inboxes/"+w.inbox.String(), s.signIn(w.email, "x").access)
		if err := s.teamSvc.RemoveMember(ctx, w.team, w.user); err != nil {
			t.Fatal(err)
		}
		wantClose(t, ws, closeNotFound)
	})

	t.Run("demoted to a team role without email access", func(t *testing.T) {
		w := s.inboxWorld("member")
		role := seedLiveTeamRole(t, s, "team.inboxes.view")
		ws := s.open("/ws/inboxes/"+w.inbox.String(), s.signIn(w.email, "x").access)
		if err := s.teamSvc.ChangeRole(ctx, w.team, w.user, role); err != nil {
			t.Fatal(err)
		}
		wantClose(t, ws, closeForbidden)
	})

	t.Run("a role's permissions edited", func(t *testing.T) {
		w := s.inboxWorld("member")
		role := seedLiveTeamRole(t, s, "team.inboxes.view", "team.emails.view")
		s.exec(`UPDATE team_memberships SET role=$1 WHERE user_id=$2 AND team_id=$3`, role, w.user, w.team)
		ws := s.open("/ws/inboxes/"+w.inbox.String(), s.signIn(w.email, "x").access)
		s.exec(`DELETE FROM role_permissions WHERE role_id = (SELECT id FROM roles WHERE scope='team' AND value=$1)
			AND permission_id = (SELECT id FROM permissions WHERE key='team.emails.view')`, role)
		// What cmd/api does when a role edit is broadcast.
		if err := s.permC.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		s.registry.Notify(auth.AccessChange{All: true})
		wantClose(t, ws, closeForbidden)
	})

	t.Run("deactivated in the org", func(t *testing.T) {
		w := s.inboxWorld("member")
		ws := s.open("/ws/inboxes/"+w.inbox.String(), s.signIn(w.email, "x").access)
		if _, err := s.orgSvc.DeactivateUser(ctx, w.org, w.user); err != nil {
			t.Fatal(err)
		}
		// Their only org, so the sessions are revoked too (4401). A check
		// that runs between the membership removal and the session
		// revocation sees the inbox out of reach first (4404); both end
		// the stream.
		if code := expectClose(t, ws, 5*time.Second); code != closeAuthRevoked && code != closeNotFound {
			t.Fatalf("close code %d, want %d or %d", code, closeAuthRevoked, closeNotFound)
		}
	})

	t.Run("API key revoked", func(t *testing.T) {
		w := s.inboxWorld("member")
		keyID, raw := s.seedKey(w, nil)
		ws := s.openWithKey("/ws/inboxes/"+w.inbox.String(), keyID, raw)
		if err := s.keySvc.Revoke(ctx, w.team, keyID, w.user, false); err != nil {
			t.Fatal(err)
		}
		wantClose(t, ws, closeAuthRevoked)
	})

	t.Run("API key disabled", func(t *testing.T) {
		w := s.inboxWorld("member")
		keyID, raw := s.seedKey(w, nil)
		ws := s.openWithKey("/ws/inboxes/"+w.inbox.String(), keyID, raw)
		off := false
		if _, err := s.keySvc.Update(ctx, w.org, w.team, keyID, w.user, domain.UpdateAPIKeyInput{IsActive: &off}); err != nil {
			t.Fatal(err)
		}
		wantClose(t, ws, closeAuthRevoked)
	})

	t.Run("API key reaches its expiry", func(t *testing.T) {
		w := s.inboxWorld("member")
		exp := time.Now().Add(1500 * time.Millisecond)
		keyID, raw := s.seedKey(w, &exp)
		ws := s.openWithKey("/ws/inboxes/"+w.inbox.String(), keyID, raw)
		// Nothing is announced and the interval is an hour: the guard
		// re-checks at the key's own expiry.
		wantClose(t, ws, closeAuthRevoked)
	})
}

// Without any announcement, the periodic re-validation still closes a socket
// whose sign-in was ended behind the API's back.
func TestIntegration_LiveSockets_PeriodicSafetyNet(t *testing.T) {
	s := newLiveStack(t, 200*time.Millisecond, false)
	_, email := s.liveUser(false)
	in := s.signIn(email, "x")
	ws := s.open("/ws/notifications", in.access)
	time.Sleep(600 * time.Millisecond) // several checks pass
	s.exec(`UPDATE sessions SET revoked = TRUE WHERE id = $1`, in.sessionID)
	wantClose(t, ws, closeAuthRevoked)
}

// flakyTeamRepo makes the permission checker's team lookup fail while fail
// is set, as a database timeout, a dropped connection or an exhausted pool
// would.
type flakyTeamRepo struct {
	*postgres.TeamRepo
	fail             atomic.Bool
	failed, answered atomic.Int32
}

func (f *flakyTeamRepo) GetTeamOrgID(ctx context.Context, teamID uuid.UUID) (uuid.UUID, error) {
	if f.fail.Load() {
		f.failed.Add(1)
		return uuid.Nil, fmt.Errorf("get team org: %w", context.DeadlineExceeded)
	}
	f.answered.Add(1)
	return f.TeamRepo.GetTeamOrgID(ctx, teamID)
}

// A permission check on an inbox stream that cannot be completed is not a
// denial. The socket stays open through a short outage, and only an outage
// longer than liveSocketUnverifiedLimit intervals closes it, with 1013 (try
// again later), which clients retry; never with the final 4403/4404.
func TestIntegration_LiveSockets_InboxCheckFailures(t *testing.T) {
	const interval = 300 * time.Millisecond
	var flaky *flakyTeamRepo
	s := newLiveStackWith(t, interval, false, func(r *postgres.TeamRepo) rbac.TeamMembershipRepo {
		flaky = &flakyTeamRepo{TeamRepo: r}
		return flaky
	})

	t.Run("transient failure, then recovery", func(t *testing.T) {
		w := s.inboxWorld("member")
		ws := s.open("/ws/inboxes/"+w.inbox.String(), s.signIn(w.email, "x").access)
		flaky.fail.Store(true)
		defer flaky.fail.Store(false)
		failedBefore := flaky.failed.Load()
		// Two re-checks fail: within the limit.
		waitFor(t, func() bool { return flaky.failed.Load() >= failedBefore+2 })
		flaky.fail.Store(false)
		answeredBefore := flaky.answered.Load()
		stillOpen(t, ws, 3*interval+interval/2)
		if flaky.answered.Load() == answeredBefore {
			t.Fatal("no re-check completed after the recovery")
		}
	})

	t.Run("failure that lasts", func(t *testing.T) {
		w := s.inboxWorld("member")
		start := time.Now()
		ws := s.open("/ws/inboxes/"+w.inbox.String(), s.signIn(w.email, "x").access)
		flaky.fail.Store(true)
		defer flaky.fail.Store(false)
		wantClose(t, ws, websocket.CloseTryAgainLater)
		if elapsed := time.Since(start); elapsed < 2*interval {
			t.Fatalf("closed after %v, before the unverified limit", elapsed)
		}
	})
}

// seedLiveTeamRole creates a team role holding exactly perms.
func seedLiveTeamRole(t *testing.T, s *liveStack, perms ...string) string {
	t.Helper()
	ctx := context.Background()
	value := "live-" + uuid.New().String()[:8]
	var roleID uuid.UUID
	if err := s.pool.QueryRow(ctx, `INSERT INTO roles (scope, value, label, rank) VALUES ('team', $1, 'Live', 1) RETURNING id`, value).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM team_memberships WHERE role=$1`, value)
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM roles WHERE scope='team' AND value=$1`, value)
	})
	for _, p := range perms {
		s.exec(`INSERT INTO role_permissions (role_id, permission_id) SELECT $1, id FROM permissions WHERE key=$2`, roleID, p)
	}
	if err := s.permC.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	return value
}
