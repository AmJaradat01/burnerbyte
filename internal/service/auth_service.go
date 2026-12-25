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
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/mailer"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// stripPort extracts the host/IP from a "host:port" string.
// If there is no port, returns the input unchanged.
func stripPort(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// dbPool is the subset of *pgxpool.Pool the auth service uses — transactions
// and direct queries. Abstracting it lets the transactional flows (registration,
// login, password reset) be unit-tested without a live database. *pgxpool.Pool
// satisfies it, so production wiring is unchanged.
type dbPool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type AuthService struct {
	accessHook

	pool              dbPool
	userRepo          *postgres.UserRepo
	sessionRepo       *postgres.SessionRepo
	resetRepo         *postgres.PasswordResetRepo
	emailVerifyRepo   *postgres.EmailVerificationRepo
	orgRepo           *postgres.OrgRepo
	ssoIdentityRepo   *postgres.SSOIdentityRepo
	ssoProviderRepo   *postgres.SSOProviderRepo
	teamRepo          *postgres.TeamRepo
	domainMappingRepo *postgres.SSODomainMappingRepo
	tokens            *auth.TokenManager
	lockout           *auth.Lockout
	mailer            *mailer.Mailer
	cfg               *config.Config
	revocationCache   revocationMarker
	pendingLoginStore *auth.PendingLoginStore
	ssoCodeStore      *auth.SSOCodeStore
	ssoProviders      SSOProviderResolver
	refreshGrace      refreshSuccessorStore
	inboxKeys         RedisInboxDeleter
}

// refreshSuccessorStore remembers which refresh token replaced a rotated one
// for the grace window. *auth.RefreshGraceStore satisfies it.
type refreshSuccessorStore interface {
	Put(ctx context.Context, presented, successor string, ttl time.Duration) error
	Get(ctx context.Context, presented string) (string, error)
}

// SetRefreshGraceStore wires the store that lets a refresh repeated within
// the grace window receive the same successor refresh token. Without it such
// a request still succeeds, with an access token only.
func (s *AuthService) SetRefreshGraceStore(st *auth.RefreshGraceStore) {
	if st != nil {
		s.refreshGrace = st
	}
}

// revocationMarker publishes session revocations so the auth middleware
// rejects the access tokens concerned at once: MarkRevoked for every session
// of a user, MarkFamilyRevoked for one sign-in (token family).
// *auth.SessionRevocationCache satisfies it.
type revocationMarker interface {
	MarkRevoked(ctx context.Context, userID uuid.UUID)
	MarkFamilyRevoked(ctx context.Context, family uuid.UUID)
}

func NewAuthService(
	pool dbPool,
	userRepo *postgres.UserRepo,
	sessionRepo *postgres.SessionRepo,
	resetRepo *postgres.PasswordResetRepo,
	emailVerifyRepo *postgres.EmailVerificationRepo,
	orgRepo *postgres.OrgRepo,
	ssoIdentityRepo *postgres.SSOIdentityRepo,
	ssoProviderRepo *postgres.SSOProviderRepo,
	teamRepo *postgres.TeamRepo,
	domainMappingRepo *postgres.SSODomainMappingRepo,
	tokens *auth.TokenManager,
	lockout *auth.Lockout,
	mailer *mailer.Mailer,
	cfg *config.Config,
	revocationCache *auth.SessionRevocationCache,
	pendingLoginStore *auth.PendingLoginStore,
	ssoCodeStore *auth.SSOCodeStore,
) *AuthService {
	// Keep a nil *SessionRevocationCache from becoming a non-nil interface.
	var marker revocationMarker
	if revocationCache != nil {
		marker = revocationCache
	}
	return &AuthService{
		pool: pool, userRepo: userRepo, sessionRepo: sessionRepo,
		resetRepo: resetRepo, emailVerifyRepo: emailVerifyRepo, orgRepo: orgRepo,
		ssoIdentityRepo: ssoIdentityRepo, ssoProviderRepo: ssoProviderRepo, teamRepo: teamRepo,
		domainMappingRepo: domainMappingRepo,
		tokens:            tokens, lockout: lockout, mailer: mailer, cfg: cfg,
		revocationCache:   marker,
		pendingLoginStore: pendingLoginStore,
		ssoCodeStore:      ssoCodeStore,
	}
}

// LoginBinding ties a sign-in hand-off (an SSO code, a session-conflict
// pending token) to the browser it was issued to. Hash is the SHA-256 of the
// login-binding cookie: the one being set when the hand-off is created, or
// the one the request presented when it is redeemed ("" if none). CookieMode
// is true when the request asks for a browser session (refresh cookie).
type LoginBinding struct {
	Hash       string
	CookieMode bool
}

type loginBindingKey struct{}

// WithLoginBinding attaches the request's login binding to ctx for Login,
// SSOLogin, ResolveLogin and GetPendingSessions.
func WithLoginBinding(ctx context.Context, b LoginBinding) context.Context {
	return context.WithValue(ctx, loginBindingKey{}, b)
}

func loginBindingFrom(ctx context.Context) LoginBinding {
	b, _ := ctx.Value(loginBindingKey{}).(LoginBinding)
	return b
}

// ErrLoginBindingMismatch is returned when a pending sign-in is redeemed by a
// browser other than the one it was issued to.
var ErrLoginBindingMismatch = errors.New("this sign-in was started in another browser; sign in again here")

// checkPendingBinding enforces the browser binding of a pending login.
func checkPendingBinding(pending *auth.PendingLogin, b LoginBinding) error {
	if pending.BindingHash != "" {
		if !auth.BindingMatches(pending.BindingHash, b.Hash) {
			return ErrLoginBindingMismatch
		}
		return nil
	}
	// Unbound: issued to a non-browser client, which got the token in its
	// own response body. It must never become a browser session.
	if b.CookieMode {
		return ErrLoginBindingMismatch
	}
	return nil
}

// StoreSSOCode records the one-time code the SSO callback hands to the
// browser, bound to that browser's login-binding cookie (bindingHash).
func (s *AuthService) StoreSSOCode(ctx context.Context, code string, tokens *domain.TokenPair, userID uuid.UUID, bindingHash string) error {
	return s.ssoCodeStore.Store(ctx, code, tokens.AccessToken, tokens.RefreshToken, userID, bindingHash)
}

// ExchangeSSOCode redeems a code; bindingHash must match the one it was
// stored with (see LoginBinding).
func (s *AuthService) ExchangeSSOCode(ctx context.Context, code, bindingHash string) (*auth.SSOCodeData, error) {
	return s.ssoCodeStore.Exchange(ctx, code, bindingHash)
}

func (s *AuthService) Register(ctx context.Context, input domain.CreateUserInput) (*domain.User, *domain.TokenPair, error) {
	input.Email = domain.NormalizeEmail(input.Email)
	if _, err := mail.ParseAddress(input.Email); err != nil {
		return nil, nil, fmt.Errorf("invalid email format")
	}

	if err := auth.ValidateDisplayName(input.DisplayName); err != nil {
		return nil, nil, err
	}

	if err := auth.ValidatePassword(input.Password, s.cfg.PasswordPolicy()); err != nil {
		return nil, nil, err
	}

	// Invite-only mode enforcement: when registration is restricted, require a pending invite
	if !s.cfg.RuntimeDefaults().AllowRegistration {
		if s.orgRepo == nil {
			slog.Warn("invite-only registration rejected: orgRepo not configured", "email", input.Email)
			return nil, nil, fmt.Errorf("registration requires an invite")
		}
		// Validate by the invite token, not just the email: the token is the
		// proof of invitation. Matching on email alone let anyone who knew an
		// invited address pre-register it (squatting the invitee, blocking their
		// signup) with any non-empty token. Require a pending, unexpired invite
		// whose email matches the one being registered.
		invite, err := s.orgRepo.GetInviteByToken(ctx, input.InviteToken)
		if err != nil || invite.AcceptedAt != nil || time.Now().After(invite.ExpiresAt) ||
			!strings.EqualFold(invite.Email, input.Email) {
			slog.Info("invite-only registration rejected: no valid invite for email", "email", input.Email)
			return nil, nil, fmt.Errorf("registration requires a valid invite for this email address")
		}
		if !isAuthMethodAllowed(invite.AllowedAuth, "password") {
			slog.Info("invite-only registration rejected: password auth not allowed",
				"email", input.Email, "allowed_auth", invite.AllowedAuth)
			return nil, nil, fmt.Errorf("password registration is not allowed for this invite; allowed methods: %v", invite.AllowedAuth)
		}
	}

	hash, err := auth.HashPassword(input.Password, s.cfg.PasswordPolicy())
	if err != nil {
		return nil, nil, err
	}

	now := time.Now()
	user := &domain.User{
		ID:                uuid.New(),
		Email:             input.Email,
		DisplayName:       input.DisplayName,
		PasswordHash:      &hash,
		IsSystemAdmin:     false,
		EmailVerified:     false,
		PasswordChangedAt: &now,
	}

	var tokenPair *domain.TokenPair
	pgxTx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin tx: %w", err)
	}
	defer pgxTx.Rollback(ctx)

	userRepoTx := s.userRepo.WithTx(pgxTx)
	sessionRepoTx := s.sessionRepo.WithTx(pgxTx)

	if err := userRepoTx.Create(ctx, user); err != nil {
		if errors.Is(err, postgres.ErrConflict) {
			// Answered exactly like a sign-up that needs email
			// verification, so the response does not reveal that the
			// address has an account. The owner is told by email instead.
			s.notifyRegistrationAttempt(input.Email)
			return nil, nil, ErrRegistrationPendingVerification
		}
		return nil, nil, err
	}

	// With require_email_verification on, registering must not sign the
	// account in: Login refuses unverified accounts, and issuing a session
	// here (renewable through /auth/refresh) bypassed that entirely. The
	// caller gets the user back with no tokens and is told to verify first.
	requireVerification := s.cfg.Security.RequireEmailVerification
	if !requireVerification {
		tokenPair, err = s.createSession(ctx, sessionRepoTx, user, "", "", nil)
		if err != nil {
			return nil, nil, err
		}
	}

	if err := pgxTx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit: %w", err)
	}

	// Send verification email (non-blocking). Always when verification is
	// required — otherwise the new account could never sign in.
	if s.verificationMailEnabled() {
		s.sendVerificationEmail(user.ID, user.Email)
	}

	return user, tokenPair, nil
}

// ErrRegistrationPendingVerification is returned by Register when the address
// already has an account. The handler answers it exactly like a sign-up that
// awaits email verification, so registration is not an oracle for which
// addresses have accounts; the account's owner is emailed instead.
var ErrRegistrationPendingVerification = errors.New("registration pending email verification")

// verificationMailEnabled reports whether verification emails are sent.
func (s *AuthService) verificationMailEnabled() bool {
	return (s.cfg.EmailVerificationEnabled() || s.cfg.Security.RequireEmailVerification) &&
		s.emailVerifyRepo != nil && s.mailer != nil
}

// sendVerificationEmail issues a verification token and mails the link, in
// the background.
func (s *AuthService) sendVerificationEmail(userID uuid.UUID, email string) {
	bgtask.Go("verification-email", func(ctx context.Context) {
		token := generateSecureToken(32)
		tokenHash := postgres.HashToken(token)
		ttl := s.cfg.EmailVerification.TTL
		if ttl <= 0 {
			ttl = 24 * time.Hour
		}
		expiresAt := time.Now().Add(ttl)
		if err := s.emailVerifyRepo.Create(ctx, userID, tokenHash, expiresAt); err != nil {
			slog.Error("failed to create email verification token", "error", err, "user_id", userID)
			return
		}
		verifyURL := fmt.Sprintf("%s/verify-email?token=%s", s.cfg.Server.FrontendURL, token)
		if err := s.mailer.SendContext(ctx, email, "Verify your email", "verify_email.html", map[string]string{
			"VerifyURL": verifyURL,
		}); err != nil {
			slog.Error("failed to send verification email", "error", err, "user_id", userID)
		}
	})
}

// notifyRegistrationAttempt tells the owner of an existing account that
// someone tried to register with their address, pointing them at sign-in and
// password reset.
func (s *AuthService) notifyRegistrationAttempt(email string) {
	if s.mailer == nil {
		return
	}
	base := s.cfg.Server.FrontendURL
	bgtask.Go("registration-attempt-email", func(ctx context.Context) {
		if err := s.mailer.SendContext(ctx, email, "Someone tried to register with your email address", "registration_attempt.html", map[string]string{
			"LoginURL": base + "/login",
			"ResetURL": base + "/forgot-password",
		}); err != nil {
			slog.Error("failed to send registration-attempt email", "error", err)
		}
	})
}

// verificationResendCooldown is the minimum time between two verification
// emails to one address, however many clients ask.
const verificationResendCooldown = 2 * time.Minute

// ResendVerification mails a fresh verification link to an account that has
// not verified its address. It reports nothing: unknown addresses, verified
// accounts, deployments with verification off and requests inside the
// per-address cooldown all return nil, and the handler answers every request
// identically, so the endpoint reveals nothing about which addresses exist.
func (s *AuthService) ResendVerification(ctx context.Context, email string) error {
	if !s.verificationMailEnabled() {
		return nil
	}
	email = domain.NormalizeEmail(email)
	if _, err := mail.ParseAddress(email); err != nil {
		return nil
	}
	user, err := s.userRepo.GetByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil
		}
		return err
	}
	if user.EmailVerified {
		return nil
	}
	last, ok, err := s.emailVerifyRepo.LatestIssuedAt(ctx, user.ID)
	if err != nil {
		return err
	}
	if ok && time.Since(last) < verificationResendCooldown {
		return nil
	}
	s.sendVerificationEmail(user.ID, user.Email)
	return nil
}

func (s *AuthService) Login(ctx context.Context, input domain.LoginInput, ip, userAgent string) (*domain.User, *domain.TokenPair, error) {
	ip = stripPort(ip)
	input.Email = domain.NormalizeEmail(input.Email)

	// Throttling is keyed on the address and client IP, not the user ID, so
	// unknown addresses are throttled exactly like real ones.
	//
	// The attempt is counted before the password is checked, atomically, so
	// a burst of concurrent guesses gets at most the threshold of checks;
	// the rest are refused unchecked. A reservation whose password is never
	// checked (a database error) is taken back.
	attempt, locked, retryAfter, err := s.lockout.Reserve(ctx, input.Email, ip)
	if err != nil {
		slog.Error("lockout check failed", "error", err)
	}
	if locked {
		return nil, nil, &LockedError{RetryAfter: retryAfter}
	}
	defer func() {
		if err := attempt.Release(context.WithoutCancel(ctx)); err != nil {
			slog.Warn("lockout release failed", "error", err)
		}
	}()

	// Every outcome that does not prove knowledge of the password — unknown
	// address, SSO-only account, wrong password — returns the same error
	// after the same bcrypt work. Account properties (auth-method lock, SSO
	// enforcement, unverified email) are only disclosed once the password
	// is correct; reporting them earlier answered "this address has an
	// account" to anyone who asked.
	user, err := s.userRepo.GetByEmail(ctx, input.Email)
	if err != nil && !errors.Is(err, postgres.ErrNotFound) {
		return nil, nil, err
	}
	passwordOK := false
	if user != nil && user.PasswordHash != nil {
		passwordOK = loginCheckPassword(*user.PasswordHash, input.Password)
	} else {
		loginDummyCheckPassword(input.Password, s.cfg.PasswordPolicy())
	}
	if !passwordOK {
		res, lockErr := attempt.Failed(context.WithoutCancel(ctx))
		if lockErr != nil {
			slog.Error("lockout record failed", "error", lockErr)
		}
		if res.AccountLocked && user != nil {
			s.sendLockoutEmail(user.Email)
		}
		if res.Tripped() {
			// The handler audits the lock this failure set, once.
			return nil, nil, &LockTrippedError{RetryAfter: res.RetryAfter, AccountWide: res.AccountLocked}
		}
		return nil, nil, ErrInvalidCredentials
	}

	// The password is correct: this IP is now trusted for the address.
	if err := attempt.Succeeded(context.WithoutCancel(ctx)); err != nil {
		slog.Warn("lockout success record failed", "error", err)
	}

	// Check auth method lock
	if err := checkAuthMethodLock(user, "password"); err != nil {
		return nil, nil, err
	}

	// Checked after the password, not before: answering "verify your email"
	// to a wrong password would confirm the address exists.
	if s.cfg.Security.RequireEmailVerification && !user.EmailVerified {
		return nil, nil, &EmailNotVerifiedError{Email: user.Email}
	}

	// Check enforce_sso: if any of user's orgs enforce SSO, reject password login
	// Enhanced: only block users who have linked SSO identities
	var enforced bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM organizations o JOIN org_memberships m ON m.org_id = o.id
			WHERE m.user_id = $1 AND (o.settings->>'enforce_sso')::boolean = true
		)`, user.ID).Scan(&enforced); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, fmt.Errorf("failed to check SSO enforcement: %w", err)
	}
	if enforced && s.ssoIdentityRepo != nil {
		identities, idErr := s.ssoIdentityRepo.ListByUser(ctx, user.ID)
		if idErr == nil && len(identities) > 0 {
			return nil, nil, fmt.Errorf("SSO login required for your organization")
		}
	} else if enforced {
		return nil, nil, fmt.Errorf("SSO login required for your organization")
	}

	// The check above joins through org_memberships, so it never evaluates a
	// system admin who belongs to no organisation — and that is the account
	// that can grant is_system_admin, transfer teams and read every audit
	// trail. This closes that gap without depending on org membership.
	//
	// Only enforced once the admin has a linked SSO identity: refusing the
	// password before they can possibly sign in another way would lock the
	// only administrator out of their own deployment.
	if s.cfg.Security.EnforceSSOForSystemAdmins && user.IsSystemAdmin && s.ssoIdentityRepo != nil {
		identities, idErr := s.ssoIdentityRepo.ListByUser(ctx, user.ID)
		if idErr != nil {
			// Fail closed. If we cannot tell whether this admin has an SSO
			// identity, we cannot tell whether the password path is supposed
			// to be shut, and guessing wrong in the permissive direction
			// leaves the most privileged account on a password. The detail
			// goes to the log, not to the caller.
			slog.Error("could not check SSO identities for system admin; refusing password login",
				"error", idErr, "user_id", user.ID)
			return nil, nil, fmt.Errorf("SSO login required for system administrators")
		}
		if len(identities) > 0 {
			return nil, nil, fmt.Errorf("SSO login required for system administrators")
		}
		slog.Warn("system admin signed in with a password while enforce_sso_for_system_admins is on; "+
			"no SSO identity is linked to this account, so the password path is still open",
			"user_id", user.ID, "email", user.Email, "ip", ip)
	}

	// ── Session limit check (interactive for password login) ──
	proceed, limitErr := s.enforceSessionLimit(ctx, user, ip, userAgent, nil)
	if !proceed {
		return nil, nil, limitErr
	}

	tokenPair, err := s.createSessionDirect(ctx, s.sessionRepo, user, ip, userAgent, nil)
	if err != nil {
		return nil, nil, err
	}

	s.updateLastLoginAt(ctx, user)

	return user, tokenPair, nil
}

// ResolveLogin completes a pending login by revoking the chosen session
// and creating a new session for the user.
func (s *AuthService) ResolveLogin(ctx context.Context, input domain.ResolveLoginInput, ip, userAgent string) (*domain.User, *domain.TokenPair, error) {
	ip = stripPort(ip)

	// Step 1: Check the token belongs to this browser, then consume it
	// (single-use). A mismatched attempt leaves the token for its owner.
	binding := loginBindingFrom(ctx)
	peeked, err := s.pendingLoginStore.Peek(ctx, input.PendingToken)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid or expired pending login token")
	}
	if err := checkPendingBinding(peeked, binding); err != nil {
		slog.Warn("pending login redeemed without its browser binding",
			"user_id", peeked.UserID, "cookie_mode", binding.CookieMode)
		return nil, nil, err
	}
	pending, err := s.pendingLoginStore.Consume(ctx, input.PendingToken)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid or expired pending login token")
	}

	// Step 2: Log IP mismatch (security telemetry, non-blocking)
	if pending.IP != ip {
		slog.Warn("pending login IP mismatch",
			"user_id", pending.UserID,
			"original_ip", pending.IP,
			"resolve_ip", ip)
	}

	// Step 3: Load user
	user, err := s.userRepo.GetByID(ctx, pending.UserID)
	if err != nil {
		return nil, nil, fmt.Errorf("user not found")
	}

	// Step 4: Revoke the chosen session, and (step 5) cut off the access
	// tokens of that sign-in only: the user's other devices stay signed in.
	if err := s.revokeSessionFamily(ctx, user.ID, input.RevokeSessionID); err != nil {
		return nil, nil, fmt.Errorf("failed to revoke session: %w", err)
	}

	// Step 6: Re-check limit (handle race condition)
	limit := s.resolveSessionLimit(user)
	activeCount, err := s.sessionRepo.CountActiveByUser(ctx, user.ID)
	if err != nil {
		slog.Warn("failed to count sessions after resolve", "user_id", user.ID, "error", err)
		// Fall through — attempt session creation
	} else if activeCount >= limit {
		// Race condition: another login filled the slot
		sessions, _ := s.sessionRepo.ListByUser(ctx, user.ID)
		pendingToken, storeErr := s.pendingLoginStore.Store(ctx, auth.PendingLogin{
			UserID:          user.ID,
			IP:              pending.IP,
			UserAgent:       pending.UserAgent,
			SSOProviderName: pending.SSOProviderName,
			BindingHash:     pending.BindingHash, // still the same browser
		})
		if storeErr != nil {
			return nil, nil, fmt.Errorf("failed to store new pending login: %w", storeErr)
		}
		return nil, nil, &SessionLimitError{
			PendingToken: pendingToken,
			Sessions:     sessions,
			Limit:        limit,
		}
	}

	// Step 7: Create new session using original IP/UA from pending login
	// The pending login remembers how the user authenticated, so a login that
	// went through SSO yields an SSO session here too.
	tokenPair, err := s.createSessionDirect(ctx, s.sessionRepo, user, pending.IP, pending.UserAgent, pending.SSOProviderName)
	if err != nil {
		return nil, nil, err
	}

	return user, tokenPair, nil
}

// Refresh rotates a refresh token: the presented session is retired and a
// successor in the same token family is issued.
//
// Reuse detection: a token presented after it was retired means it was
// copied, so the whole family is revoked and its access tokens are cut off.
//
// Grace window: a browser sends one refresh cookie from every tab, so two tabs
// loading at once (or a restored session) present the same token twice. The
// request that loses that race used to be indistinguishable from theft and
// signed the user out everywhere. A retired token presented again within
// jwt.refresh_reuse_grace of its rotation, by the same client (IP address and
// user agent as the request that rotated it), is instead answered from the
// successor session: an access token bound to the successor and, when the
// successor's refresh token is still on record (RefreshGraceStore), that same
// refresh token, so both responses converge on one cookie. No second chain is
// ever created. Anything else — after the window, from another client, or a
// successor that is no longer live — is reuse and revokes the family.
func (s *AuthService) Refresh(ctx context.Context, refreshToken, ip, userAgent string) (*domain.TokenPair, error) {
	ip = stripPort(ip)
	hash := auth.HashToken(refreshToken)

	session, err := s.sessionRepo.GetByTokenHash(ctx, hash)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, fmt.Errorf("invalid refresh token")
		}
		return nil, err
	}

	if session.Revoked {
		if pair, ok := s.refreshWithinGrace(ctx, session, refreshToken, ip, userAgent); ok {
			return pair, nil
		}
		return nil, s.handleRefreshReuse(ctx, session)
	}

	if time.Now().After(session.ExpiresAt) {
		return nil, fmt.Errorf("refresh token expired")
	}

	user, err := s.userRepo.GetByID(ctx, session.UserID)
	if err != nil {
		return nil, err
	}

	// A session that may no longer be renewed is ended rather than left for
	// the next attempt: the auth-method lock no longer matches how it signed
	// in, or require_email_verification is on and the address is unconfirmed
	// (a session created before the setting was turned on, or before an admin
	// cleared the flag).
	refuse := checkSessionAuthMethodLock(user, session)
	if refuse == nil && s.cfg.Security.RequireEmailVerification && !user.EmailVerified {
		refuse = &EmailNotVerifiedError{Email: user.Email}
	}
	if refuse != nil {
		if _, err := s.sessionRepo.RevokeIfActive(ctx, session.ID); err != nil {
			slog.Warn("failed to revoke session refused at refresh", "session_id", session.ID, "error", err)
		}
		// The sign-in has ended: its open sockets close now.
		s.accessChanged(ctx, auth.AccessChange{Family: session.TokenFamily})
		return nil, refuse
	}

	rawRefresh, refreshHash, err := s.tokens.GenerateRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}
	successor := &domain.Session{
		ID:               uuid.New(),
		UserID:           user.ID,
		RefreshTokenHash: refreshHash,
		TokenFamily:      session.TokenFamily,     // same family
		SSOProviderName:  session.SSOProviderName, // carry forward auth method
		AuthenticatedAt:  session.AuthenticatedAt, // a refresh is not a sign-in
		ExpiresAt:        time.Now().Add(s.tokens.RefreshTTL()),
	}
	if ip != "" {
		successor.IPAddress = &ip
	}
	if userAgent != "" {
		successor.UserAgent = &userAgent
	}

	// The successor's token is recorded for the grace window before the
	// rotation commits, so a concurrent request that waits on the row lock
	// can always hand back the same token. A recorded token whose rotation
	// then fails to commit is never served: the grace path checks it against
	// the successor row.
	recordSuccessor := func() {
		if s.refreshGrace == nil {
			return
		}
		if grace := s.cfg.JWT.RefreshGrace(); grace > 0 {
			if err := s.refreshGrace.Put(ctx, refreshToken, rawRefresh, grace); err != nil {
				// Without it a concurrent request still gets an access token,
				// just not the refresh token; nothing is weakened.
				slog.Warn("failed to record refresh successor for the grace window", "error", err)
			}
		}
	}
	won, err := s.rotateSession(ctx, session.ID, successor, recordSuccessor)
	if err != nil {
		return nil, err
	}
	if !won {
		// Another request rotated this token between our read and our
		// update. rotateSession serialises on the row lock, so that request's
		// rotation and its successor are committed by now: re-read and see
		// whether this is the same client's concurrent request.
		if current, err := s.sessionRepo.GetByID(ctx, session.ID); err == nil {
			if pair, ok := s.refreshWithinGrace(ctx, current, refreshToken, ip, userAgent); ok {
				return pair, nil
			}
		}
		return nil, s.handleRefreshReuse(ctx, session)
	}

	accessToken, err := s.tokens.GenerateFamilyAccessToken(user.ID, user.Email, user.IsSystemAdmin, successor.ID, successor.TokenFamily)
	if err != nil {
		return nil, err
	}
	return &domain.TokenPair{
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
		ExpiresIn:    int64(s.tokens.AccessTTL().Seconds()),
	}, nil
}

// rotateSession retires the session and inserts its successor in one
// transaction. The conditional update takes the row lock, so a concurrent
// rotation of the same session waits for this one to commit and then sees it
// lost — with the successor already visible for the grace path. won is false
// when another request had already rotated (or revoked) the session.
//
// beforeCommit runs once the rotation is certain to be this request's, just
// before it commits.
func (s *AuthService) rotateSession(ctx context.Context, sessionID uuid.UUID, successor *domain.Session, beforeCommit func()) (won bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)
	repo := s.sessionRepo.WithTx(tx)
	won, err = repo.MarkRotated(ctx, sessionID, successor.ID)
	if err != nil || !won {
		return false, err
	}
	if err := repo.Create(ctx, successor); err != nil {
		return false, err
	}
	if beforeCommit != nil {
		beforeCommit()
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit rotation: %w", err)
	}
	return true, nil
}

// maxGraceHops bounds how far refreshWithinGrace follows a chain of rotations
// that all happened inside one grace window.
const maxGraceHops = 4

// refreshWithinGrace answers a retired refresh token presented again shortly
// after its rotation by the client that rotated it. See Refresh. ok is false
// whenever the request does not qualify, and the caller then treats it as
// reuse.
func (s *AuthService) refreshWithinGrace(ctx context.Context, session *domain.Session, presented, ip, userAgent string) (*domain.TokenPair, bool) {
	grace := s.cfg.JWT.RefreshGrace()
	if grace <= 0 || session.RotatedAt == nil || session.ReplacedBy == nil {
		return nil, false // revoked by sign-out or revocation, not rotated
	}
	if time.Since(*session.RotatedAt) > grace {
		return nil, false
	}

	successor, err := s.sessionRepo.GetByID(ctx, *session.ReplacedBy)
	if err != nil || successor.UserID != session.UserID || successor.TokenFamily != session.TokenFamily {
		return nil, false
	}
	// The same client: the request that rotated the token recorded its IP
	// address and user agent on the successor. A copy of the token replayed
	// from anywhere else is theft, grace window or not.
	if !sameClient(successor, ip, userAgent) {
		return nil, false
	}

	// Follow rotations that happened within the window (a tab refreshing
	// again almost at once) to the live head of the chain, recovering each
	// successor's refresh token where it is still on record.
	raw := ""
	if s.refreshGrace != nil {
		if r, err := s.refreshGrace.Get(ctx, presented); err == nil && auth.HashToken(r) == successor.RefreshTokenHash {
			raw = r
		}
	}
	for hop := 0; successor.Revoked; hop++ {
		if hop >= maxGraceHops || successor.RotatedAt == nil || successor.ReplacedBy == nil ||
			time.Since(*successor.RotatedAt) > grace {
			return nil, false
		}
		next, err := s.sessionRepo.GetByID(ctx, *successor.ReplacedBy)
		if err != nil || next.UserID != session.UserID || next.TokenFamily != session.TokenFamily {
			return nil, false
		}
		nextRaw := ""
		if raw != "" && s.refreshGrace != nil {
			if r, err := s.refreshGrace.Get(ctx, raw); err == nil && auth.HashToken(r) == next.RefreshTokenHash {
				nextRaw = r
			}
		}
		successor, raw = next, nextRaw
	}
	if time.Now().After(successor.ExpiresAt) {
		return nil, false
	}

	user, err := s.userRepo.GetByID(ctx, successor.UserID)
	if err != nil {
		return nil, false
	}
	if checkSessionAuthMethodLock(user, successor) != nil ||
		(s.cfg.Security.RequireEmailVerification && !user.EmailVerified) {
		return nil, false
	}
	accessToken, err := s.tokens.GenerateFamilyAccessToken(user.ID, user.Email, user.IsSystemAdmin, successor.ID, successor.TokenFamily)
	if err != nil {
		return nil, false
	}
	slog.Info("refresh token presented again within the grace window; answered from its successor",
		"user_id", user.ID, "family", session.TokenFamily, "session_id", session.ID,
		"successor_id", successor.ID, "refresh_token_reissued", raw != "")
	return &domain.TokenPair{
		AccessToken:  accessToken,
		RefreshToken: raw, // "" when the successor's token is not on record: keep the current one
		ExpiresIn:    int64(s.tokens.AccessTTL().Seconds()),
	}, true
}

// sameClient reports whether a request comes from the client recorded on a
// session: the same IP address and the same user agent.
func sameClient(sess *domain.Session, ip, userAgent string) bool {
	recordedIP, recordedUA := "", ""
	if sess.IPAddress != nil {
		recordedIP = *sess.IPAddress
	}
	if sess.UserAgent != nil {
		recordedUA = *sess.UserAgent
	}
	if recordedUA != userAgent {
		return false
	}
	if recordedIP == ip {
		return true
	}
	a, b := parseSessionIP(recordedIP), parseSessionIP(ip)
	return a != nil && b != nil && a.Equal(b)
}

// parseSessionIP parses an address as stored on a session. The column is
// inet, whose text form carries a prefix length ("10.0.0.7/32").
func parseSessionIP(s string) net.IP {
	if ip, _, err := net.ParseCIDR(s); err == nil {
		return ip
	}
	return net.ParseIP(s)
}

// handleRefreshReuse responds to a refresh token presented after it was
// rotated (outside the grace window, or from another client): the whole token
// family is revoked and the revocation is published so access tokens already
// minted from the family stop working immediately rather than living out
// their TTL. The user's other sign-ins (other families) are left alone: the
// copied token only ever belonged to this one.
func (s *AuthService) handleRefreshReuse(ctx context.Context, session *domain.Session) error {
	slog.Warn("refresh token reuse detected, revoking family",
		"family", session.TokenFamily, "user_id", session.UserID, "session_id", session.ID)
	if err := s.sessionRepo.RevokeByFamily(ctx, session.TokenFamily); err != nil {
		slog.Error("failed to revoke token family after reuse", "error", err, "family", session.TokenFamily)
	}
	s.markFamiliesRevoked(ctx, session.TokenFamily)
	return ErrRefreshTokenReused
}

// markFamiliesRevoked publishes family revocations to the access-token check.
func (s *AuthService) markFamiliesRevoked(ctx context.Context, families ...uuid.UUID) {
	if s.revocationCache == nil {
		return
	}
	for _, f := range families {
		s.revocationCache.MarkFamilyRevoked(ctx, f)
	}
}

// ErrRefreshTokenReused is returned when a refresh token is replayed.
var ErrRefreshTokenReused = errors.New("refresh token reused — all sessions revoked")

func (s *AuthService) GetMe(ctx context.Context, userID uuid.UUID) (*domain.User, error) {
	return s.userRepo.GetByID(ctx, userID)
}

func (s *AuthService) UpdateProfile(ctx context.Context, userID uuid.UUID, input domain.UpdateProfileInput) (*domain.User, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}

	if input.DisplayName != nil {
		if err := auth.ValidateDisplayName(*input.DisplayName); err != nil {
			return nil, err
		}
		user.DisplayName = *input.DisplayName
	}
	if input.Timezone != nil {
		user.Timezone = input.Timezone
	}
	if input.DateFormat != nil {
		user.DateFormat = input.DateFormat
	}
	if input.TimeFormat != nil {
		user.TimeFormat = input.TimeFormat
	}

	if err := s.userRepo.Update(ctx, user); err != nil {
		return nil, err
	}
	return user, nil
}

// ChangePassword sets a new password and signs out every other session.
//
// The caller's own session (currentSessionID, from the access token's sid
// claim) is kept, and because bumping password_changed_at invalidates every
// access token minted before now — including the caller's — a fresh access
// token for that session is returned so the user stays signed in. The
// returned pair has no refresh token in that case: the session's existing
// refresh token stays valid.
//
// When the current session cannot be identified (a token minted before the
// sid claim existed, or a session that is no longer live) every session is
// revoked and a new one is created; the returned pair then carries a refresh
// token as well.
func (s *AuthService) ChangePassword(ctx context.Context, userID uuid.UUID, input domain.ChangePasswordInput, currentSessionID uuid.UUID, ip, userAgent string) (*domain.TokenPair, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}

	if user.PasswordHash == nil {
		return nil, fmt.Errorf("account uses SSO — no password to change")
	}

	if err := s.verifyCurrentPassword(ctx, user, currentSessionID, input.CurrentPassword, ip); err != nil {
		if errors.Is(err, ErrIncorrectPassword) {
			return nil, ErrCurrentPasswordIncorrect
		}
		return nil, err
	}

	if err := auth.ValidatePassword(input.NewPassword, s.cfg.PasswordPolicy()); err != nil {
		return nil, err
	}

	hash, err := auth.HashPassword(input.NewPassword, s.cfg.PasswordPolicy())
	if err != nil {
		return nil, err
	}

	now := time.Now()
	user.PasswordHash = &hash
	user.PasswordChangedAt = &now

	if err := s.userRepo.Update(ctx, user); err != nil {
		return nil, err
	}
	// Every socket opened before now, this session's included, was opened
	// with a token the new password_changed_at invalidates; they close and
	// the caller's own reconnect with the fresh token below.
	defer s.accessChanged(ctx, auth.AccessChange{UserID: userID})

	var current *domain.Session
	if currentSessionID != uuid.Nil {
		if sess, err := s.sessionRepo.GetActiveByIDForUser(ctx, userID, currentSessionID); err == nil {
			current = sess
		}
	}

	if current != nil {
		if err := s.sessionRepo.RevokeAllExcept(ctx, userID, current.ID); err != nil {
			return nil, err
		}
		// The current password was just proven on this session.
		if _, err := s.sessionRepo.MarkAuthenticated(ctx, userID, current.ID); err != nil {
			slog.Warn("failed to record re-authentication after password change", "user_id", userID, "error", err)
		}
		accessToken, err := s.tokens.GenerateFamilyAccessToken(user.ID, user.Email, user.IsSystemAdmin, current.ID, current.TokenFamily)
		if err != nil {
			return nil, err
		}
		return &domain.TokenPair{
			AccessToken: accessToken,
			ExpiresIn:   int64(s.tokens.AccessTTL().Seconds()),
		}, nil
	}

	if err := s.sessionRepo.RevokeAll(ctx, userID); err != nil {
		return nil, err
	}
	return s.createSessionDirect(ctx, s.sessionRepo, user, ip, userAgent, nil)
}

// sendLockoutEmail tells the account holder that failed password attempts
// locked their account. Sent once per lock period (Attempt.Failed reports
// AccountLocked only on the failure that sets the lock).
func (s *AuthService) sendLockoutEmail(to string) {
	if s.mailer == nil {
		return
	}
	policy := s.cfg.LockoutPolicy()
	bgtask.Go("lockout-email", func(ctx context.Context) {
		if err := s.mailer.SendContext(ctx, to, "Account locked", "lockout.html", map[string]string{
			"Attempts": fmt.Sprintf("%d", policy.MaxAttempts),
			"Duration": policy.Duration.String(),
		}); err != nil {
			slog.Error("failed to send lockout email", "error", err)
		}
	})
}

// verifyCurrentPassword checks a password the signed-in account holder typed
// to confirm a sensitive action (changing the password, deleting the account
// or an organization).
//
// It goes through the same lockout as sign-in, keyed on the account's address
// and the client IP: a stolen access token must not turn these endpoints into
// an unthrottled password oracle. Failures here count toward the same per-IP
// and account-wide limits as failed sign-ins (and send the same "account
// locked" email when they trip the account-wide one); a correct password
// clears this IP's failures exactly as a successful sign-in does.
//
// While locked it returns *LockedError without checking the password, so a
// guess made during the lock reveals nothing. Otherwise a wrong password
// returns ErrIncorrectPassword.
//
// Attempts are also counted per session (sessionID, the access token's
// sid), before the password is checked: security.reauth_max_failures
// attempts in a row within the lockout window are allowed. The attempt that
// reaches the limit with a wrong password revokes the session through the
// usual path, which rejects its access tokens and closes its live sockets,
// and returns ErrReauthSessionRevoked (the handler audits it). Every later
// attempt in the window is refused without checking the password
// (ErrReauthAttemptsExhausted), so a burst of parallel requests on one
// stolen token gets exactly reauth_max_failures guesses, however many it
// sends. A correct password resets the count. The lockout throttles
// guessing per IP; this ends the session a stolen access token is using,
// from any IP. Tokens without a sid are not counted.
//
// A correct password on a session that was signed out while the password
// was being checked (another request in the same burst hit the limit, or
// the user signed it out) returns ErrReauthSessionSignedOut: the access
// token was checked when the request started, and nothing may be done on
// the strength of a session that has since ended.
func (s *AuthService) verifyCurrentPassword(ctx context.Context, user *domain.User, sessionID uuid.UUID, password, ip string) error {
	ip = stripPort(ip)
	ipAttempt, locked, retryAfter, err := s.lockout.Reserve(ctx, user.Email, ip)
	if err != nil {
		slog.Error("lockout check failed", "error", err)
	}
	if locked {
		return &LockedError{RetryAfter: retryAfter}
	}
	defer func() {
		if err := ipAttempt.Release(context.WithoutCancel(ctx)); err != nil {
			slog.Warn("lockout release failed", "error", err)
		}
	}()
	attempt, limit := s.reserveReauthAttempt(ctx, sessionID)
	if limit > 0 && attempt > limit {
		return ErrReauthAttemptsExhausted
	}
	if user.PasswordHash == nil || !reauthCheckPassword(*user.PasswordHash, password) {
		res, lockErr := ipAttempt.Failed(context.WithoutCancel(ctx))
		if lockErr != nil {
			slog.Error("lockout record failed", "error", lockErr)
		}
		if res.AccountLocked {
			s.sendLockoutEmail(user.Email)
		}
		if limit > 0 && attempt == limit {
			// The attempt that reached the limit, and only that one,
			// signs the session out.
			if err := s.revokeSessionFamily(ctx, user.ID, sessionID); err != nil {
				slog.Error("failed to revoke session after failed re-verifications", "user_id", user.ID, "error", err)
				return ErrReauthAttemptsExhausted
			}
			return ErrReauthSessionRevoked
		}
		return ErrIncorrectPassword
	}
	if err := ipAttempt.Succeeded(context.WithoutCancel(ctx)); err != nil {
		slog.Warn("lockout success record failed", "error", err)
	}
	if limit > 0 {
		if err := s.lockout.ResetReauthFailures(ctx, sessionID.String()); err != nil {
			slog.Warn("re-verification failure reset failed", "error", err)
		}
	}
	return s.requireSessionActive(ctx, user.ID, sessionID)
}

// reauthCheckPassword is the password check verifyCurrentPassword uses; a
// variable so tests can count the checks.
var reauthCheckPassword = auth.CheckPassword

func (s *AuthService) reauthMaxFailures() int {
	if s.cfg == nil {
		return 0
	}
	return s.cfg.Security.ReauthMaxFailures
}

// reserveReauthAttempt counts one re-verification attempt on sessionID,
// atomically and before the password is checked, and returns its number
// with the limit. limit is 0 when attempts are not counted (no limit set,
// a token without a sid, or a counter that failed: the lockout still
// throttles the caller).
func (s *AuthService) reserveReauthAttempt(ctx context.Context, sessionID uuid.UUID) (attempt, limit int64) {
	maxFailures := s.reauthMaxFailures()
	if maxFailures <= 0 || sessionID == uuid.Nil {
		return 0, 0
	}
	n, err := s.lockout.RecordReauthAttempt(ctx, sessionID.String())
	if err != nil {
		slog.Error("re-verification attempt count failed", "error", err)
		return 0, 0
	}
	return n, int64(maxFailures)
}

// requireSessionActive returns ErrReauthSessionSignedOut unless the user's
// sign-in that sessionID belongs to is still live. A token without a sid
// has nothing to check.
func (s *AuthService) requireSessionActive(ctx context.Context, userID, sessionID uuid.UUID) error {
	if sessionID == uuid.Nil || s.sessionRepo == nil {
		return nil
	}
	sess, err := s.sessionRepo.GetByIDForUser(ctx, userID, sessionID)
	if errors.Is(err, postgres.ErrNotFound) {
		return ErrReauthSessionSignedOut
	}
	if err != nil {
		return fmt.Errorf("check session: %w", err)
	}
	live, err := s.sessionRepo.FamilyActive(ctx, userID, sess.TokenFamily)
	if err != nil {
		return err
	}
	if !live {
		return ErrReauthSessionSignedOut
	}
	return nil
}

// IsPasswordChangeBlocked returns true when the user belongs to an org that enforces SSO.
func (s *AuthService) IsPasswordChangeBlocked(ctx context.Context, userID uuid.UUID) bool {
	var enforced bool
	_ = s.pool.QueryRow(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM organizations o JOIN org_memberships m ON m.org_id = o.id
			WHERE m.user_id = $1 AND (o.settings->>'enforce_sso')::boolean = true
		)`, userID).Scan(&enforced)
	return enforced
}

// Errors returned by ConfirmIdentity, DeleteAccount and ConfirmSSOReauth.
var (
	ErrPasswordRequired  = errors.New("password is required")
	ErrIncorrectPassword = errors.New("incorrect password")
	// ErrReauthSessionRevoked: too many wrong passwords in a row on this
	// session (security.reauth_max_failures); this attempt reached the limit
	// and signed the session out.
	ErrReauthSessionRevoked = errors.New("too many incorrect passwords: this session has been signed out")
	// ErrReauthAttemptsExhausted: the session has used up its attempts and
	// is (being) signed out; the password was not checked.
	ErrReauthAttemptsExhausted = errors.New("too many incorrect passwords: this session has been signed out")
	// ErrReauthSessionSignedOut: the password was right, but the session was
	// signed out while it was being checked.
	ErrReauthSessionSignedOut = errors.New("this session has been signed out")
	// ErrCurrentPasswordIncorrect is ChangePassword's answer to a wrong
	// current password.
	ErrCurrentPasswordIncorrect = errors.New("current password is incorrect")
	ErrDeleteEmailMismatch      = errors.New("type your account's email address to confirm")
	ErrReauthRequired           = errors.New("sign in again to confirm it's you, then retry")
	ErrReauthWrongIdentity      = errors.New("the identity you signed in with is not linked to this account")
	ErrReauthNotFresh           = errors.New("the identity provider did not re-authenticate you")
	ErrReauthSessionGone        = errors.New("the session to re-authenticate has ended")
	ErrSSOIdentityNotLinked     = errors.New("no identity from this provider is linked to your account")
)

// ConfirmIdentity checks that the caller of an irreversible action (deleting
// the account or an organization) is the account holder, not just someone
// holding their access token.
//
// Accounts with a password must give it, whether or not they also have an
// SSO identity linked: ErrPasswordRequired when it is missing,
// ErrIncorrectPassword when it does not match. Accounts without one must have
// proven their identity on the session making the request (a sign-in, or a
// re-authentication with their identity provider through ConfirmSSOReauth)
// within security.reauth_max_age, else ErrReauthRequired.
//
// The password check goes through the sign-in lockout (see
// verifyCurrentPassword): while it is locked the answer is *LockedError.
// ip is the client address the lockout is keyed on.
func (s *AuthService) ConfirmIdentity(ctx context.Context, userID, sessionID uuid.UUID, password, ip string) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	return s.confirmIdentity(ctx, user, sessionID, password, ip)
}

func (s *AuthService) confirmIdentity(ctx context.Context, user *domain.User, sessionID uuid.UUID, password, ip string) error {
	if user.PasswordHash != nil {
		if password == "" {
			return ErrPasswordRequired
		}
		return s.verifyCurrentPassword(ctx, user, sessionID, password, ip)
	}
	if !s.recentlyAuthenticated(ctx, user.ID, sessionID) {
		return ErrReauthRequired
	}
	return nil
}

// DeleteAccount permanently deletes the caller's account.
//
// The caller confirms with ConfirmIdentity. Accounts without a password
// additionally type their email address, so a stray click on a recently
// signed-in session is not enough to destroy the account.
//
// The account is then removed through deleteUserAccount, which refuses while
// the user is the last owner of an organization, the last lead of a team or
// the last system admin (*AccountDeletionBlockedError).
func (s *AuthService) DeleteAccount(ctx context.Context, userID, sessionID uuid.UUID, input domain.DeleteAccountInput, ip string) error {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return err
	}

	if user.PasswordHash == nil && domain.NormalizeEmail(input.ConfirmEmail) != domain.NormalizeEmail(user.Email) {
		return ErrDeleteEmailMismatch
	}
	if err := s.confirmIdentity(ctx, user, sessionID, input.Password, ip); err != nil {
		return err
	}

	if err := s.deleteUserAccount(ctx, userID); err != nil {
		return err
	}
	slog.Info("account deleted", "user_id", userID, "email", user.Email)
	return nil
}

// recentlyAuthenticated reports whether the user proved their identity on
// the given live session within security.reauth_max_age.
func (s *AuthService) recentlyAuthenticated(ctx context.Context, userID, sessionID uuid.UUID) bool {
	if sessionID == uuid.Nil {
		return false
	}
	sess, err := s.sessionRepo.GetActiveByIDForUser(ctx, userID, sessionID)
	if err != nil || sess.AuthenticatedAt == nil {
		return false
	}
	return time.Since(*sess.AuthenticatedAt) <= s.cfg.Security.ReauthWindow()
}

// HasSSOIdentity reports whether the user has an identity from the provider.
func (s *AuthService) HasSSOIdentity(ctx context.Context, userID uuid.UUID, provider string) bool {
	if s.ssoIdentityRepo == nil {
		return false
	}
	_, err := s.ssoIdentityRepo.GetByUserAndProvider(ctx, userID, provider)
	return err == nil
}

// ConfirmSSOReauth records a successful re-authentication with an identity
// provider on the user's session. The identity returned by the provider must
// be one already linked to this user (by provider subject, not by email), and
// when the provider reports when it authenticated the user, that must be
// within security.reauth_max_age.
func (s *AuthService) ConfirmSSOReauth(ctx context.Context, userID, sessionID uuid.UUID, result *domain.SSOCallbackResult) error {
	if s.ssoIdentityRepo == nil {
		return ErrSSOIdentityNotLinked
	}
	identity, err := s.ssoIdentityRepo.GetByProviderSubject(ctx, result.Provider, result.Subject)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return ErrReauthWrongIdentity
		}
		return err
	}
	if identity.UserID != userID {
		return ErrReauthWrongIdentity
	}
	if result.AuthTime != nil && time.Since(*result.AuthTime) > s.cfg.Security.ReauthWindow() {
		return ErrReauthNotFresh
	}
	ok, err := s.sessionRepo.MarkAuthenticated(ctx, userID, sessionID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrReauthSessionGone
	}
	_ = s.ssoIdentityRepo.UpdateLastUsed(ctx, identity.ID)
	return nil
}

// ListSessions lists the user's active sessions and marks the one the
// request was made with (see MarkCurrentSession).
func (s *AuthService) ListSessions(ctx context.Context, userID, currentSessionID, currentFamily uuid.UUID) ([]domain.Session, error) {
	sessions, err := s.sessionRepo.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	MarkCurrentSession(sessions, currentSessionID, currentFamily)
	return sessions, nil
}

// MarkCurrentSession sets Current on the session behind the caller's access
// token: the one whose id is the token's sid or, when that row has since been
// rotated out by a refresh (an access token stays valid for a while after its
// session is replaced), the live row of the same token family. Nothing is
// marked when neither is known (an API key, or a token without sid).
func MarkCurrentSession(sessions []domain.Session, sessionID, family uuid.UUID) {
	for i := range sessions {
		sessions[i].Current = false
	}
	if sessionID != uuid.Nil {
		for i := range sessions {
			if sessions[i].ID == sessionID {
				sessions[i].Current = true
				return
			}
		}
	}
	if family != uuid.Nil {
		for i := range sessions {
			if sessions[i].TokenFamily == family {
				sessions[i].Current = true
				return
			}
		}
	}
}

// IsCurrentSession reports whether sess is the one the caller's access token
// belongs to (same id, or same token family).
func IsCurrentSession(sess *domain.Session, sessionID, family uuid.UUID) bool {
	if sess == nil {
		return false
	}
	return (sessionID != uuid.Nil && sess.ID == sessionID) || (family != uuid.Nil && sess.TokenFamily == family)
}

// RevokeSession signs one of the user's sessions out. Only the access tokens
// minted from that sign-in (its token family) are cut off; revoking a session
// on one device used to invalidate the access tokens of every device.
func (s *AuthService) RevokeSession(ctx context.Context, userID, sessionID uuid.UUID) error {
	return s.revokeSessionFamily(ctx, userID, sessionID)
}

// revokeSessionFamily revokes the user's session and publishes the
// revocation of its token family.
func (s *AuthService) revokeSessionFamily(ctx context.Context, userID, sessionID uuid.UUID) error {
	sess, err := s.sessionRepo.GetByIDForUser(ctx, userID, sessionID)
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil // not this user's session: nothing to revoke
		}
		return err
	}
	if err := s.sessionRepo.RevokeByFamily(ctx, sess.TokenFamily); err != nil {
		return err
	}
	s.markFamiliesRevoked(ctx, sess.TokenFamily)
	return nil
}

func (s *AuthService) GetSession(ctx context.Context, userID, sessionID uuid.UUID) (*domain.Session, error) {
	return s.sessionRepo.GetByIDForUser(ctx, userID, sessionID)
}

func (s *AuthService) RevokeAllSessions(ctx context.Context, userID uuid.UUID) (int, error) {
	count, err := s.sessionRepo.RevokeAllCount(ctx, userID)
	if err != nil {
		return 0, err
	}
	if s.revocationCache != nil && count > 0 {
		s.revocationCache.MarkRevoked(ctx, userID)
	}
	s.accessChanged(ctx, auth.AccessChange{UserID: userID})
	return count, nil
}

// Logout revokes the session chain (token family) behind the given refresh
// token and returns the revoked session for auditing. Unknown tokens are a
// successful no-op so logout stays idempotent and reveals nothing about token
// validity.
func (s *AuthService) Logout(ctx context.Context, refreshToken string) (*domain.Session, error) {
	session, err := s.sessionRepo.GetByTokenHash(ctx, auth.HashToken(refreshToken))
	if err != nil {
		if errors.Is(err, postgres.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if err := s.sessionRepo.RevokeByFamily(ctx, session.TokenFamily); err != nil {
		return nil, err
	}
	// Only this device's access tokens: signing out on one device used to
	// invalidate the access tokens of every other device as well.
	s.markFamiliesRevoked(ctx, session.TokenFamily)
	return session, nil
}

func (s *AuthService) ForgotPassword(ctx context.Context, input domain.ForgotPasswordInput) error {
	input.Email = domain.NormalizeEmail(input.Email)
	user, err := s.userRepo.GetByEmail(ctx, input.Email)
	if err != nil {
		return nil // Don't reveal whether email exists
	}

	// Invalidate any existing tokens
	_ = s.resetRepo.InvalidateForUser(ctx, user.ID)

	// Generate and store hashed token
	rawToken := generateSecureToken(32)
	tokenHash := postgres.HashToken(rawToken)
	ttl := s.cfg.RuntimeDefaults().PasswordResetTTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	expiresAt := time.Now().Add(ttl)

	if err := s.resetRepo.Create(ctx, user.ID, tokenHash, expiresAt); err != nil {
		slog.Error("failed to store reset token", "error", err)
		return nil
	}

	resetURL := fmt.Sprintf("%s/reset-password?token=%s", s.cfg.Server.FrontendURL, rawToken)
	slog.Info("password reset requested", "user_id", user.ID)

	bgtask.Go("password-reset-email", func(ctx context.Context) {
		if err := s.mailer.SendContext(ctx, user.Email, "Reset your password", "password_reset.html", map[string]string{
			"ResetURL":  resetURL,
			"ExpiresIn": mailer.HumanDuration(ttl),
		}); err != nil {
			slog.Error("failed to send password reset email", "error", err, "user_id", user.ID)
		}
	})

	return nil
}

func (s *AuthService) ResetPassword(ctx context.Context, input domain.ResetPasswordInput) (uuid.UUID, string, error) {
	if input.Token == "" || input.NewPassword == "" {
		return uuid.Nil, "", fmt.Errorf("token and new_password are required")
	}

	if err := auth.ValidatePassword(input.NewPassword, s.cfg.PasswordPolicy()); err != nil {
		return uuid.Nil, "", err
	}

	tokenHash := postgres.HashToken(input.Token)
	resetToken, err := s.resetRepo.Consume(ctx, tokenHash)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("invalid or expired reset token")
	}

	user, err := s.userRepo.GetByID(ctx, resetToken.UserID)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("user not found")
	}

	hash, err := auth.HashPassword(input.NewPassword, s.cfg.PasswordPolicy())
	if err != nil {
		return uuid.Nil, "", err
	}

	now := time.Now()
	user.PasswordHash = &hash
	user.PasswordChangedAt = &now
	if err := s.userRepo.Update(ctx, user); err != nil {
		return uuid.Nil, "", err
	}
	// Revoke all sessions so stolen refresh tokens can't mint new access tokens
	// Resetting proves control of the address: lift the account-wide
	// sign-in lock so the owner is not kept out by an ongoing attack.
	if err := s.lockout.ResetAccount(ctx, user.Email); err != nil {
		slog.Warn("lockout reset after password reset failed", "error", err)
	}
	revokeErr := s.sessionRepo.RevokeAll(ctx, user.ID)
	// password_changed_at already cuts off every socket opened before now.
	s.accessChanged(ctx, auth.AccessChange{UserID: user.ID})
	return user.ID, user.Email, revokeErr
}

// SSOProviderResolver yields the effective configuration of an SSO provider,
// merged from the database and the config file. *auth.SSOManager satisfies it.
type SSOProviderResolver interface {
	GetProviderConfig(name string) (*domain.SSOProvider, error)
}

// SetSSOProviderResolver wires the SSO manager's merged provider view. Without
// it, provider settings are read from the database and the config file.
func (s *AuthService) SetSSOProviderResolver(r SSOProviderResolver) {
	s.ssoProviders = r
}

// resolveSSOProvider returns the effective configuration for a provider.
//
// allowed_domains and auto_provision used to be read with
// ssoProviderRepo.GetByName, which never finds a provider defined only in the
// config file, and any lookup error silently skipped the allowed-domains
// check. The merged view is used now, and every failure is fatal for the
// login: an unresolvable provider is never treated as "no restrictions".
func (s *AuthService) resolveSSOProvider(ctx context.Context, name string) (*domain.SSOProvider, error) {
	if s.ssoProviders != nil {
		p, err := s.ssoProviders.GetProviderConfig(name)
		if err != nil {
			return nil, err
		}
		c := *p // never alias the manager's live configuration
		return &c, nil
	}
	if s.ssoProviderRepo != nil {
		p, err := s.ssoProviderRepo.GetByName(ctx, name)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, postgres.ErrNotFound) {
			return nil, err
		}
	}
	if fc := s.cfg.SSO; fc.Provider != "" && fc.Provider == name {
		return &domain.SSOProvider{
			Name:            fc.Provider,
			ProviderType:    fc.Provider,
			AutoProvision:   fc.AutoProvision,
			DefaultOrgRole:  fc.DefaultOrgRole,
			DefaultTeamRole: fc.DefaultTeamRole,
			AllowedDomains:  fc.AllowedDomains,
			Enabled:         true,
		}, nil
	}
	return nil, fmt.Errorf("SSO provider %q is not configured", name)
}

func ssoEmailNotVerifiedError(provider string) error {
	return fmt.Errorf("this email address is not verified by %s, so it can't be used to sign in or create an account. Verify it with %s, or sign in to your existing account and link %s from your profile", provider, provider, provider)
}

func (s *AuthService) SSOLogin(ctx context.Context, result *domain.SSOCallbackResult, ip, userAgent string) (*domain.User, *domain.TokenPair, error) {
	ip = stripPort(ip)
	email := domain.NormalizeEmail(result.Email)

	// Validate email format using net/mail (consistent with Register)
	emailDomain, err := extractEmailDomain(email)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid email from SSO provider")
	}

	provCfg, err := s.resolveSSOProvider(ctx, result.Provider)
	if err != nil {
		slog.Error("SSO login refused: provider configuration unavailable", "provider", result.Provider, "error", err)
		return nil, nil, fmt.Errorf("SSO provider %s is not available", result.Provider)
	}

	// allowed_domains restricts who may sign in by the domain of their
	// address, which is only meaningful when the provider vouches for it.
	if provCfg.AllowedDomains != "" {
		if !result.EmailVerified {
			return nil, nil, ssoEmailNotVerifiedError(result.Provider)
		}
		if !isDomainAllowed(emailDomain, provCfg.AllowedDomains) {
			return nil, nil, fmt.Errorf("email domain %s is not allowed for SSO", emailDomain)
		}
	}

	isNew := false
	provisioned := false
	var user *domain.User

	// Look up identity via ssoIdentityRepo (matches by provider subject, not
	// by email).
	if s.ssoIdentityRepo != nil {
		identity, err := s.ssoIdentityRepo.GetByProviderSubject(ctx, result.Provider, result.Subject)
		if err == nil {
			// Identity found — update last_used_at and load user
			_ = s.ssoIdentityRepo.UpdateLastUsed(ctx, identity.ID)
			user, err = s.userRepo.GetByID(ctx, identity.UserID)
			if err != nil {
				return nil, nil, fmt.Errorf("load SSO user: %w", err)
			}
			// Check auth method lock for existing users
			if err := checkAuthMethodLock(user, "sso"); err != nil {
				return nil, nil, err
			}
			changed := false
			// Only a provider-verified assertion of this very address
			// verifies the local account. Marking it verified on any SSO
			// sign-in let a squatter link their own IdP account to an
			// unverified, pre-registered address, sign in once, and so make
			// that account eligible for automatic linking.
			if !user.EmailVerified && result.EmailVerified && email == domain.NormalizeEmail(user.Email) {
				user.EmailVerified = true
				changed = true
			}
			// Update legacy sso_provider field so admin UI shows correct auth method
			if user.SSOProvider == nil || *user.SSOProvider != result.Provider {
				user.SSOProvider = &result.Provider
				changed = true
			}
			if changed {
				if err := s.userRepo.Update(ctx, user); err != nil {
					slog.Warn("failed to update SSO user", "user_id", user.ID, "error", err)
				}
			}
		} else if !errors.Is(err, postgres.ErrNotFound) {
			return nil, nil, fmt.Errorf("look up SSO identity: %w", err)
		}
	}

	if user == nil {
		// Everything from here on matches the provider's assertion to an
		// account by email address — finding an existing account, matching an
		// invite, applying domain mappings, creating a user marked verified.
		// None of it is sound for an address the provider has not verified.
		if !result.EmailVerified {
			return nil, nil, ssoEmailNotVerifiedError(result.Provider)
		}

		existing, err := s.userRepo.GetByEmail(ctx, email)
		switch {
		case err == nil:
			if err := s.linkSSOToExistingAccount(ctx, existing, result, email); err != nil {
				return nil, nil, err
			}
			user = existing
		case errors.Is(err, postgres.ErrNotFound):
			isNew = true
			user, provisioned, err = s.provisionSSOUser(ctx, result, provCfg, email, emailDomain)
			if err != nil {
				return nil, nil, err
			}
		default:
			return nil, nil, fmt.Errorf("look up user by email: %w", err)
		}
	}

	// Auto-provision into org (users created through a domain mapping were
	// already provisioned inside that transaction).
	if isNew && !provisioned && s.orgRepo != nil && provCfg.AutoProvision {
		s.autoProvisionSSOFromProvider(ctx, user, provCfg)
		// Apply claim mappings
		if len(provCfg.ClaimMappings) > 0 && result.Claims != nil {
			s.applyClaimMappings(ctx, user.ID, result.Provider, result.Claims, provCfg.ClaimMappings)
		}
	}

	// ── Session limit check (interactive for SSO login) ──
	providerName := result.Provider
	proceed, limitErr := s.enforceSessionLimit(ctx, user, ip, userAgent, &providerName)
	if !proceed {
		return nil, nil, limitErr
	}

	tokenPair, err := s.createSession(ctx, s.sessionRepo, user, ip, userAgent, &providerName)
	if err != nil {
		return nil, nil, err
	}

	s.updateLastLoginAt(ctx, user)

	return user, tokenPair, nil
}

// linkSSOToExistingAccount attaches a provider identity to the local account
// that owns the same (provider-verified) email address.
//
// Account pre-hijacking: anyone can register a password account for an
// address they do not own. If such an account were linked automatically when
// the real owner later signed in with SSO, the squatter's password would
// keep working on an account the victim now uses. Automatic linking is
// therefore limited to accounts nobody else can hold a credential for:
//
//   - the local account has verified its email address, or
//   - it has no password and no SSO identity linked yet.
//
// Anything else is refused with an explanation; the owner can sign in to the
// account (or reset its password, which proves the address) and link the
// provider from the profile page.
func (s *AuthService) linkSSOToExistingAccount(ctx context.Context, user *domain.User, result *domain.SSOCallbackResult, email string) error {
	if err := checkAuthMethodLock(user, "sso"); err != nil {
		return err
	}

	safe := user.EmailVerified
	if !safe && user.PasswordHash == nil && s.ssoIdentityRepo != nil {
		identities, err := s.ssoIdentityRepo.ListByUser(ctx, user.ID)
		safe = err == nil && len(identities) == 0
	}
	if !safe {
		slog.Warn("SSO auto-link refused: existing account has not verified its email",
			"user_id", user.ID, "provider", result.Provider)
		return fmt.Errorf("an account with this email address already exists but its email address has not been verified, so %s can't be linked to it automatically. Sign in with your password (or reset it) and link %s from your profile", result.Provider, result.Provider)
	}

	if s.ssoIdentityRepo != nil {
		identity := &domain.SSOIdentity{
			ID:          uuid.New(),
			UserID:      user.ID,
			Provider:    result.Provider,
			Subject:     result.Subject,
			Email:       email,
			DisplayName: result.DisplayName,
			Metadata:    result.Claims,
		}
		if err := s.ssoIdentityRepo.Create(ctx, identity); err != nil && !errors.Is(err, postgres.ErrConflict) {
			return fmt.Errorf("link SSO identity: %w", err)
		}
	}

	user.EmailVerified = true
	user.SSOProvider = &result.Provider
	if err := s.userRepo.Update(ctx, user); err != nil {
		return fmt.Errorf("link SSO: %w", err)
	}
	return nil
}

// provisionSSOUser creates the account for a first-time SSO sign-in whose
// (verified) address matches no existing user. provisioned reports whether
// org/team memberships were already created (domain-mapping path).
func (s *AuthService) provisionSSOUser(ctx context.Context, result *domain.SSOCallbackResult, provCfg *domain.SSOProvider, email, emailDomain string) (user *domain.User, provisioned bool, err error) {
	// Invite-only mode enforcement for new SSO users
	if !s.cfg.RuntimeDefaults().AllowRegistration {
		// Step 1: domain mapping rules (bypass the invite requirement)
		if provCfg.ID != uuid.Nil && s.domainMappingRepo != nil {
			mappings, mapErr := s.domainMappingRepo.FindMatchingRules(ctx, provCfg.ID, emailDomain)
			if mapErr != nil {
				return nil, false, fmt.Errorf("domain mapping lookup failed: %w", mapErr)
			}
			if len(mappings) > 0 {
				u, provErr := s.createAndProvisionFromMappings(ctx, result, mappings)
				if provErr != nil {
					return nil, false, fmt.Errorf("domain mapping auto-provision failed: %w", provErr)
				}
				slog.Info("SSO domain mapping: auto-provisioned user",
					"email", email, "provider", result.Provider, "teams", len(mappings))
				return u, true, nil
			}
		}

		// Step 2: no domain mapping matched, require a pending invite
		if s.orgRepo == nil {
			slog.Info("invite-only SSO login rejected: no invite and no domain mapping",
				"email", email, "provider", result.Provider)
			return nil, false, fmt.Errorf("registration requires an invite")
		}
		// Every pending invite for the address counts, not just the newest:
		// an address may be invited to several orgs, each with its own
		// allowed sign-in methods. The account may be created when any of
		// them allows this provider; each invite's own methods are checked
		// again when it is accepted (see OrgService.AcceptInvite).
		invites, invErr := s.orgRepo.ListPendingInvitesByEmail(ctx, email)
		if invErr != nil || len(invites) == 0 {
			if invErr != nil {
				slog.Error("invite-only SSO login: pending invite lookup failed", "email", email, "error", invErr)
			}
			slog.Info("invite-only SSO login rejected: no pending invite and no domain mapping",
				"email", email, "provider", result.Provider)
			return nil, false, fmt.Errorf("registration requires an invite")
		}
		providerKey := "sso:" + result.Provider
		if _, ok := firstInviteAllowing(invites, providerKey); !ok {
			allowed := allowedMethodsOf(invites)
			slog.Info("invite-only SSO login rejected: SSO provider not allowed by any pending invite",
				"email", email, "provider", result.Provider, "invites", len(invites), "allowed_auth", allowed)
			return nil, false, fmt.Errorf("SSO provider %s is not allowed for this invite; allowed methods: %v",
				result.Provider, allowed)
		}
	}

	provider := result.Provider
	now := time.Now()
	user = &domain.User{
		ID: uuid.New(), Email: email, DisplayName: result.DisplayName,
		SSOProvider:   &provider,
		IsSystemAdmin: false, EmailVerified: true,
		PasswordChangedAt: &now,
	}

	// The user row and its identity are created together: an account whose
	// identity insert failed could never be signed in to by subject again.
	if s.pool == nil {
		if err := s.userRepo.Create(ctx, user); err != nil {
			return nil, false, fmt.Errorf("create SSO user: %w", err)
		}
		if s.ssoIdentityRepo != nil {
			if err := s.ssoIdentityRepo.Create(ctx, newSSOIdentity(user.ID, result, email)); err != nil && !errors.Is(err, postgres.ErrConflict) {
				return nil, false, fmt.Errorf("create SSO identity: %w", err)
			}
		}
		return user, false, nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)
	if err := s.userRepo.WithTx(tx).Create(ctx, user); err != nil {
		return nil, false, fmt.Errorf("create SSO user: %w", err)
	}
	if s.ssoIdentityRepo != nil {
		if err := s.ssoIdentityRepo.WithTx(tx).Create(ctx, newSSOIdentity(user.ID, result, email)); err != nil {
			return nil, false, fmt.Errorf("create SSO identity: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, fmt.Errorf("commit SSO user: %w", err)
	}
	return user, false, nil
}

func newSSOIdentity(userID uuid.UUID, result *domain.SSOCallbackResult, email string) *domain.SSOIdentity {
	return &domain.SSOIdentity{
		ID:          uuid.New(),
		UserID:      userID,
		Provider:    result.Provider,
		Subject:     result.Subject,
		Email:       email,
		DisplayName: result.DisplayName,
		Metadata:    result.Claims,
	}
}

func (s *AuthService) autoProvisionSSOFromProvider(ctx context.Context, user *domain.User, provCfg *domain.SSOProvider) {
	orgs, _, err := s.orgRepo.ListAll(ctx, 1, 1)
	if err != nil || len(orgs) == 0 {
		return
	}
	role := provCfg.DefaultOrgRole
	if role == "" {
		role = "member"
	}
	if err := s.orgRepo.CreateMembership(ctx, &domain.OrgMembership{
		ID: uuid.New(), UserID: user.ID, OrgID: orgs[0].ID, Role: role,
	}); err != nil {
		slog.Warn("SSO auto-provision: failed to add user to org", "user_id", user.ID, "org_id", orgs[0].ID, "error", err)
		return
	}
	slog.Info("SSO auto-provisioned user into org", "user", user.Email, "org", orgs[0].Name, "role", role)

	// Assign to default team if configured
	if provCfg.DefaultTeamID != nil && s.teamRepo != nil {
		teamRole := provCfg.DefaultTeamRole
		if teamRole == "" {
			teamRole = "member"
		}
		if err := s.teamRepo.CreateMembership(ctx, &domain.TeamMembership{
			ID:     uuid.New(),
			UserID: user.ID,
			TeamID: *provCfg.DefaultTeamID,
			Role:   teamRole,
		}); err != nil {
			slog.Warn("SSO auto-provision: failed to add user to default team", "user_id", user.ID, "team_id", provCfg.DefaultTeamID.String(), "error", err)
			return
		}
		slog.Info("SSO auto-provisioned user into default team", "user", user.Email, "team_id", provCfg.DefaultTeamID.String(), "role", teamRole)
	}
}

func (s *AuthService) VerifyEmail(ctx context.Context, token string) (uuid.UUID, string, error) {
	tokenHash := postgres.HashToken(token)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	emailVerifyRepoTx := postgres.NewEmailVerificationRepo(tx)

	vt, err := emailVerifyRepoTx.Consume(ctx, tokenHash)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("invalid or expired verification link")
	}

	userRepoTx := s.userRepo.WithTx(tx)
	user, err := userRepoTx.GetByID(ctx, vt.UserID)
	if err != nil {
		return uuid.Nil, "", err
	}

	if !user.EmailVerified {
		user.EmailVerified = true
		if err := userRepoTx.Update(ctx, user); err != nil {
			return uuid.Nil, "", err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, "", fmt.Errorf("commit: %w", err)
	}

	// Invalidate remaining tokens outside transaction (best-effort)
	_ = s.emailVerifyRepo.InvalidateForUser(ctx, vt.UserID)

	return user.ID, user.Email, nil
}

// generateSecureToken creates a cryptographically random hex token.
func generateSecureToken(bytes int) string {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// ListAllUsers is a page of the platform user list (system admins only; the
// route checks it), with the size of each of its filters.
func (s *AuthService) ListAllUsers(ctx context.Context, opts postgres.UserListOpts) ([]postgres.AdminUser, int, postgres.UserListCounts, error) {
	return s.userRepo.List(ctx, opts)
}

// DeleteUser is a system admin's deletion of another account. It runs the
// same guarded flow as self-deletion (deleteUserAccount).
func (s *AuthService) DeleteUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := s.userRepo.GetByID(ctx, userID); err != nil {
		return err
	}
	return s.deleteUserAccount(ctx, userID)
}

// resolveSessionLimit returns the effective max sessions for a user.
// Uses the per-user override if set, otherwise falls back to the platform default.
func (s *AuthService) resolveSessionLimit(user *domain.User) int {
	if user.MaxSessions != nil && *user.MaxSessions >= 1 {
		return *user.MaxSessions
	}
	limit := s.cfg.RuntimeDefaults().MaxSessionsPerUser
	if limit <= 0 {
		return 5 // safety fallback
	}
	return limit
}

// extractEmailDomain parses an email address and returns the domain part,
// normalized to lowercase. Uses net/mail.ParseAddress for robust parsing.
func extractEmailDomain(email string) (string, error) {
	addr, err := mail.ParseAddress(email)
	if err != nil {
		return "", fmt.Errorf("invalid email: %w", err)
	}
	parts := strings.SplitN(addr.Address, "@", 2)
	if len(parts) != 2 {
		return "", fmt.Errorf("invalid email format")
	}
	return strings.ToLower(parts[1]), nil
}

// isDomainAllowed checks whether an email domain is in a comma-separated allowlist.
func isDomainAllowed(emailDomain, allowedDomains string) bool {
	for _, d := range strings.Split(allowedDomains, ",") {
		if strings.TrimSpace(strings.ToLower(d)) == emailDomain {
			return true
		}
	}
	return false
}

// enforceSessionLimit checks whether the user has reached their session limit.
// If the limit is reached and a pendingLoginStore is available, it returns a
// SessionLimitError for interactive resolution. Otherwise it auto-revokes the
// oldest sessions to make room.
// Returns (true, nil) if the caller should proceed to create a session,
// or (false, err) if a SessionLimitError or other error should be returned.
func (s *AuthService) enforceSessionLimit(ctx context.Context, user *domain.User, ip, userAgent string, ssoProviderName *string) (proceed bool, err error) {
	limit := s.resolveSessionLimit(user)
	activeCount, countErr := s.sessionRepo.CountActiveByUser(ctx, user.ID)
	if countErr != nil {
		slog.Warn("failed to count active sessions for limit check",
			"user_id", user.ID, "error", countErr)
		return true, nil // best-effort: allow login on count failure
	}

	if activeCount < limit {
		return true, nil
	}

	// Limit reached — try interactive conflict resolution
	if s.pendingLoginStore != nil {
		sessions, listErr := s.sessionRepo.ListByUser(ctx, user.ID)
		if listErr != nil {
			return false, fmt.Errorf("failed to list sessions: %w", listErr)
		}
		pendingToken, storeErr := s.pendingLoginStore.Store(ctx, auth.PendingLogin{
			UserID:          user.ID,
			IP:              ip,
			UserAgent:       userAgent,
			SSOProviderName: ssoProviderName,
			BindingHash:     loginBindingFrom(ctx).Hash,
		})
		if storeErr != nil {
			// Redis unavailable — fall back to auto-revoking oldest session
			slog.Warn("pending login store failed, falling back to auto-revoke",
				"user_id", user.ID, "error", storeErr)
		} else {
			return false, &SessionLimitError{
				PendingToken: pendingToken,
				Sessions:     sessions,
				Limit:        limit,
			}
		}
	}

	// Auto-revoke oldest sessions to make room
	families, revokeErr := s.sessionRepo.RevokeOldestExceedingFamilies(ctx, user.ID, limit-1)
	if revokeErr != nil {
		slog.Warn("auto-revoke failed",
			"user_id", user.ID, "limit", limit, "error", revokeErr)
	} else if len(families) > 0 {
		slog.Info("revoked excess sessions due to session limit",
			"user_id", user.ID, "revoked", len(families), "limit", limit)
		s.markFamiliesRevoked(ctx, families...)
	}

	return true, nil
}

// updateLastLoginAt updates the user's last_login_at timestamp (best-effort).
func (s *AuthService) updateLastLoginAt(ctx context.Context, user *domain.User) {
	now := time.Now()
	user.LastLoginAt = &now
	if err := s.userRepo.Update(ctx, user); err != nil {
		slog.Warn("failed to update last_login_at", "user_id", user.ID, "error", err)
	}
}

func (s *AuthService) createSession(ctx context.Context, repo *postgres.SessionRepo, user *domain.User, ip, userAgent string, ssoProviderName *string) (*domain.TokenPair, error) {
	ip = stripPort(ip)
	sessionID, family := uuid.New(), uuid.New()
	accessToken, err := s.tokens.GenerateFamilyAccessToken(user.ID, user.Email, user.IsSystemAdmin, sessionID, family)
	if err != nil {
		return nil, err
	}

	rawRefresh, refreshHash, err := s.tokens.GenerateRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}

	// ── Session limit enforcement (best-effort) ──
	limit := s.resolveSessionLimit(user)
	activeCount, countErr := repo.CountActiveByUser(ctx, user.ID)
	if countErr != nil {
		slog.Warn("failed to count active sessions for limit enforcement",
			"user_id", user.ID, "error", countErr)
	} else if activeCount >= limit {
		families, revokeErr := repo.RevokeOldestExceedingFamilies(ctx, user.ID, limit-1)
		if revokeErr != nil {
			slog.Warn("failed to revoke excess sessions",
				"user_id", user.ID, "limit", limit, "error", revokeErr)
		} else if len(families) > 0 {
			slog.Info("revoked excess sessions due to session limit",
				"user_id", user.ID, "revoked", len(families), "limit", limit)
			s.markFamiliesRevoked(ctx, families...)
		}
	}

	var ipPtr, uaPtr *string
	if ip != "" {
		ipPtr = &ip
	}
	if userAgent != "" {
		uaPtr = &userAgent
	}

	now := time.Now()
	session := &domain.Session{
		ID:               sessionID,
		UserID:           user.ID,
		RefreshTokenHash: refreshHash,
		TokenFamily:      family,
		IPAddress:        ipPtr,
		UserAgent:        uaPtr,
		SSOProviderName:  ssoProviderName,
		AuthenticatedAt:  &now, // a new session is a sign-in
		ExpiresAt:        now.Add(s.tokens.RefreshTTL()),
	}

	if err := repo.Create(ctx, session); err != nil {
		return nil, err
	}

	return &domain.TokenPair{
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
		ExpiresIn:    int64(s.tokens.AccessTTL().Seconds()),
	}, nil
}

// createSessionDirect creates a session without any session limit enforcement.
// Used by Login() (under-limit path) and ResolveLogin() after the caller has
// already verified there is room for a new session. ssoProviderName records
// how the user authenticated (nil for password); it must survive the
// session-limit detour, or an SSO-locked user is signed out at the first
// refresh because the session looks like a password session.
func (s *AuthService) createSessionDirect(ctx context.Context, repo *postgres.SessionRepo, user *domain.User, ip, userAgent string, ssoProviderName *string) (*domain.TokenPair, error) {
	ip = stripPort(ip)
	sessionID, family := uuid.New(), uuid.New()
	accessToken, err := s.tokens.GenerateFamilyAccessToken(user.ID, user.Email, user.IsSystemAdmin, sessionID, family)
	if err != nil {
		return nil, err
	}

	rawRefresh, refreshHash, err := s.tokens.GenerateRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("generate refresh token: %w", err)
	}

	var ipPtr, uaPtr *string
	if ip != "" {
		ipPtr = &ip
	}
	if userAgent != "" {
		uaPtr = &userAgent
	}

	now := time.Now()
	session := &domain.Session{
		ID:               sessionID,
		UserID:           user.ID,
		RefreshTokenHash: refreshHash,
		TokenFamily:      family,
		IPAddress:        ipPtr,
		UserAgent:        uaPtr,
		SSOProviderName:  ssoProviderName,
		AuthenticatedAt:  &now, // a new session is a sign-in
		ExpiresAt:        now.Add(s.tokens.RefreshTTL()),
	}

	if err := repo.Create(ctx, session); err != nil {
		return nil, err
	}

	return &domain.TokenPair{
		AccessToken:  accessToken,
		RefreshToken: rawRefresh,
		ExpiresIn:    int64(s.tokens.AccessTTL().Seconds()),
	}, nil
}

// LinkSSOIdentity links an SSO identity to an existing user.
func (s *AuthService) LinkSSOIdentity(ctx context.Context, userID uuid.UUID, result *domain.SSOCallbackResult) error {
	if s.ssoIdentityRepo == nil {
		return fmt.Errorf("SSO identity repository not configured")
	}

	// Check identity not already linked to another user
	existing, err := s.ssoIdentityRepo.GetByProviderSubject(ctx, result.Provider, result.Subject)
	if err == nil && existing.UserID != userID {
		return fmt.Errorf("this SSO identity is already linked to another account")
	}

	// Check user doesn't already have this provider linked
	_, err = s.ssoIdentityRepo.GetByUserAndProvider(ctx, userID, result.Provider)
	if err == nil {
		return fmt.Errorf("you already have a %s account linked", result.Provider)
	}

	identity := &domain.SSOIdentity{
		ID:          uuid.New(),
		UserID:      userID,
		Provider:    result.Provider,
		Subject:     result.Subject,
		Email:       domain.NormalizeEmail(result.Email),
		DisplayName: result.DisplayName,
		Metadata:    result.Claims,
	}
	if err := s.ssoIdentityRepo.Create(ctx, identity); err != nil {
		if errors.Is(err, postgres.ErrConflict) {
			return fmt.Errorf("this SSO identity is already linked to another account")
		}
		return fmt.Errorf("link SSO identity: %w", err)
	}
	return nil
}

// UnlinkSSOIdentity removes an SSO identity from a user.
func (s *AuthService) UnlinkSSOIdentity(ctx context.Context, userID uuid.UUID, provider string) error {
	if s.ssoIdentityRepo == nil {
		return fmt.Errorf("SSO identity repository not configured")
	}

	// Check user has a password set
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("user not found")
	}
	if user.PasswordHash == nil {
		return fmt.Errorf("you must set a password before unlinking SSO")
	}

	// Check user-level auth method lock
	if user.AuthMethodLock != nil && *user.AuthMethodLock == "sso" {
		return fmt.Errorf("cannot unlink SSO: account is locked to SSO login only")
	}

	// Check enforce_sso is not enabled
	var enforced bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM organizations o JOIN org_memberships m ON m.org_id = o.id
			WHERE m.user_id = $1 AND (o.settings->>'enforce_sso')::boolean = true
		)`, userID).Scan(&enforced); err == nil && enforced {
		return fmt.Errorf("SSO is required by your organization")
	}

	return s.ssoIdentityRepo.Delete(ctx, userID, provider)
}

// GetSSOIdentities returns all SSO identities for a user.
func (s *AuthService) GetSSOIdentities(ctx context.Context, userID uuid.UUID) ([]domain.SSOIdentity, error) {
	if s.ssoIdentityRepo == nil {
		return nil, nil
	}
	return s.ssoIdentityRepo.ListByUser(ctx, userID)
}

// applyClaimMappings maps IdP group claims to org roles and team memberships.
func (s *AuthService) applyClaimMappings(ctx context.Context, userID uuid.UUID, provider string, claims map[string]any, mappings []domain.ClaimMapping) {
	for _, mapping := range mappings {
		claimVal, ok := claims[mapping.ClaimName]
		if !ok {
			continue
		}

		// Check if claim value matches (supports string or []string)
		matched := false
		switch v := claimVal.(type) {
		case string:
			matched = v == mapping.ClaimValue
		case []any:
			for _, item := range v {
				if str, ok := item.(string); ok && str == mapping.ClaimValue {
					matched = true
					break
				}
			}
		}

		if !matched {
			continue
		}

		// Apply org role
		if mapping.OrgRole != "" && s.orgRepo != nil {
			orgs, _, err := s.orgRepo.ListAll(ctx, 1, 1)
			if err == nil && len(orgs) > 0 {
				if err := s.orgRepo.UpdateMemberRole(ctx, userID, orgs[0].ID, mapping.OrgRole); err != nil {
					slog.Warn("failed to apply claim mapping org role", "user_id", userID, "org_id", orgs[0].ID, "role", mapping.OrgRole, "error", err)
				}
			}
		}

		// Apply team membership
		if mapping.TeamID != "" && mapping.TeamRole != "" && s.teamRepo != nil {
			teamID, err := uuid.Parse(mapping.TeamID)
			if err == nil {
				teamRole := mapping.TeamRole
				if teamRole == "" {
					teamRole = "member"
				}
				if err := s.teamRepo.CreateMembership(ctx, &domain.TeamMembership{
					ID:     uuid.New(),
					UserID: userID,
					TeamID: teamID,
					Role:   teamRole,
				}); err != nil {
					slog.Warn("failed to apply claim mapping team membership", "user_id", userID, "team_id", mapping.TeamID, "error", err)
				}
			}
		}
	}
}

// firstInviteAllowing returns the first invite whose allowed_auth permits
// method.
func firstInviteAllowing(invites []domain.Invite, method string) (domain.Invite, bool) {
	for _, inv := range invites {
		if isAuthMethodAllowed(inv.AllowedAuth, method) {
			return inv, true
		}
	}
	return domain.Invite{}, false
}

// allowedMethodsOf lists the distinct sign-in methods the invites allow, for
// error messages.
func allowedMethodsOf(invites []domain.Invite) []string {
	seen := map[string]bool{}
	var out []string
	for _, inv := range invites {
		methods := inv.AllowedAuth
		if len(methods) == 0 {
			methods = []string{"any"}
		}
		for _, m := range methods {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

// isAuthMethodAllowed checks whether a given auth method is permitted by the invite's allowed_auth list.
// It returns true if allowedAuth contains "any" or the specific method string.
func isAuthMethodAllowed(allowedAuth []string, method string) bool {
	if len(allowedAuth) == 0 {
		return true // empty defaults to "any"
	}
	for _, a := range allowedAuth {
		if a == "any" || a == method {
			return true
		}
	}
	return false
}

// createAndProvisionFromMappings creates a new user from SSO callback data and provisions
// org membership + team memberships based on ALL matching domain mapping rules.
// The org_role is taken from the first mapping rule. Team memberships are created for
// all matching rules; archived teams are skipped with a warning log.
// All operations run inside a single transaction for atomicity.
func (s *AuthService) createAndProvisionFromMappings(ctx context.Context, result *domain.SSOCallbackResult, mappings []domain.SSODomainMapping) (*domain.User, error) {
	email := domain.NormalizeEmail(result.Email)
	provider := result.Provider

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	// Every write below goes through the transaction. The identity and the
	// memberships used to be written with the pool-bound repositories while
	// the user row was still uncommitted inside tx, so their foreign keys
	// failed — and the errors were discarded, leaving a user with no
	// identity and no team.
	userRepoTx := s.userRepo.WithTx(tx)

	user := &domain.User{
		ID:                uuid.New(),
		Email:             email,
		DisplayName:       result.DisplayName,
		SSOProvider:       &provider,
		IsSystemAdmin:     false,
		EmailVerified:     true,
		PasswordChangedAt: func() *time.Time { t := time.Now(); return &t }(),
	}

	if err := userRepoTx.Create(ctx, user); err != nil {
		return nil, fmt.Errorf("create domain-mapped SSO user: %w", err)
	}

	if s.ssoIdentityRepo != nil {
		if err := s.ssoIdentityRepo.WithTx(tx).Create(ctx, newSSOIdentity(user.ID, result, email)); err != nil {
			return nil, fmt.Errorf("create SSO identity: %w", err)
		}
	}

	// Use org_role from the first mapping
	orgRole := mappings[0].OrgRole
	if orgRole == "" {
		orgRole = "member"
	}

	// Find the org to provision into (first org, same as existing auto-provision logic)
	if s.orgRepo != nil {
		orgRepoTx := s.orgRepo.WithTx(tx)
		orgs, _, err := orgRepoTx.ListAll(ctx, 1, 1)
		if err != nil {
			return nil, fmt.Errorf("list organizations: %w", err)
		}
		if len(orgs) > 0 {
			if err := orgRepoTx.CreateMembership(ctx, &domain.OrgMembership{
				ID: uuid.New(), UserID: user.ID, OrgID: orgs[0].ID, Role: orgRole,
			}); err != nil {
				return nil, fmt.Errorf("create org membership: %w", err)
			}
			slog.Info("domain mapping: provisioned user into org",
				"user", email, "org", orgs[0].Name, "role", orgRole)
		}
	}

	// Create team memberships for ALL matching rules
	if s.teamRepo != nil {
		teamRepoTx := s.teamRepo.WithTx(tx)
		for _, m := range mappings {
			team, err := teamRepoTx.GetByID(ctx, m.TeamID)
			if err != nil {
				if errors.Is(err, postgres.ErrNotFound) {
					slog.Warn("domain mapping: team not found, skipping",
						"team_id", m.TeamID, "user", email)
					continue
				}
				return nil, fmt.Errorf("load mapped team %s: %w", m.TeamID, err)
			}
			if team.IsArchived {
				slog.Warn("domain mapping: team is archived, skipping",
					"team_id", m.TeamID, "team_name", team.Name, "user", email)
				continue
			}
			teamRole := m.TeamRole
			if teamRole == "" {
				teamRole = "member"
			}
			if err := teamRepoTx.CreateMembership(ctx, &domain.TeamMembership{
				ID: uuid.New(), UserID: user.ID, TeamID: m.TeamID, Role: teamRole,
			}); err != nil {
				return nil, fmt.Errorf("create team membership for %s: %w", m.TeamID, err)
			}
			slog.Info("domain mapping: provisioned user into team",
				"user", email, "team", team.Name, "role", teamRole)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit domain mapping provisioning: %w", err)
	}

	return user, nil
}

// GetPendingSessions returns the active sessions for a pending login token without consuming it.
// Used by the SSO conflict flow to fetch session list for display in the frontend.
func (s *AuthService) GetPendingSessions(ctx context.Context, token string) ([]domain.Session, int, error) {
	pending, err := s.pendingLoginStore.Peek(ctx, token)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid or expired pending login token")
	}
	// Listing reveals the account's devices and addresses: only to the
	// browser the login started in. Listing never yields a session, so an
	// unbound (API-client) token may be listed by its holder.
	if pending.BindingHash != "" && !auth.BindingMatches(pending.BindingHash, loginBindingFrom(ctx).Hash) {
		return nil, 0, ErrLoginBindingMismatch
	}
	user, err := s.userRepo.GetByID(ctx, pending.UserID)
	if err != nil {
		return nil, 0, fmt.Errorf("user not found")
	}
	sessions, err := s.sessionRepo.ListByUser(ctx, pending.UserID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list sessions")
	}
	limit := s.resolveSessionLimit(user)
	return sessions, limit, nil
}

// ErrInvalidCredentials is the single answer for every failed password
// sign-in, whether or not the address has an account.
var ErrInvalidCredentials = errors.New("invalid email or password")

// LockedError means password attempts for the account are refused from this
// client for RetryAfter (see auth.Lockout). Sign-in and the password
// re-verification of sensitive actions share it.
type LockedError struct {
	RetryAfter time.Duration
}

func (e *LockedError) Error() string {
	return fmt.Sprintf("too many failed password attempts, retry after %s", e.RetryAfter.Round(time.Second))
}

// LockTrippedError is a wrong password that set a lockout: the per-IP lock
// for the address, or (AccountWide) the account-wide one. Only the attempt
// that set the lock gets it, so the handler audits each lock once. It is
// still a wrong password: errors.Is(err, ErrInvalidCredentials) holds and
// the answer is the usual 401; later attempts get LockedError (423).
type LockTrippedError struct {
	RetryAfter  time.Duration
	AccountWide bool
}

func (e *LockTrippedError) Error() string        { return ErrInvalidCredentials.Error() }
func (e *LockTrippedError) Is(target error) bool { return target == ErrInvalidCredentials }

// loginCheckPassword and loginDummyCheckPassword are the password checks
// Login uses; variables so tests can count them.
var (
	loginCheckPassword      = auth.CheckPassword
	loginDummyCheckPassword = auth.DummyCheckPassword
)

// SessionLimitError is returned by Login() when the session limit is reached
// and the user needs to choose which session to revoke.
type SessionLimitError struct {
	PendingToken string           `json:"pending_token"`
	Sessions     []domain.Session `json:"sessions"`
	Limit        int              `json:"limit"`
}

func (e *SessionLimitError) Error() string {
	return "session limit reached"
}

// checkAuthMethodLock returns an error if the user's auth method lock
// does not permit the given method ("password" or "sso").
// Returns nil if the lock is nil (any method allowed) or matches the method.
func checkAuthMethodLock(user *domain.User, method string) error {
	if user.AuthMethodLock == nil {
		return nil
	}
	lock := *user.AuthMethodLock
	if lock == method {
		return nil
	}
	switch lock {
	case "sso":
		return fmt.Errorf("account is locked to SSO login only")
	case "password":
		return fmt.Errorf("account is locked to password login only")
	default:
		return fmt.Errorf("account has unknown auth method lock: %s", lock)
	}
}

// checkSessionAuthMethodLock verifies that a session's auth method matches
// the user's auth method lock. Returns an error if there is a mismatch.
func checkSessionAuthMethodLock(user *domain.User, session *domain.Session) error {
	if user.AuthMethodLock == nil {
		return nil
	}
	lock := *user.AuthMethodLock
	sessionIsSSO := session.SSOProviderName != nil

	if lock == "sso" && !sessionIsSSO {
		return fmt.Errorf("session does not match auth method lock")
	}
	if lock == "password" && sessionIsSSO {
		return fmt.Errorf("session does not match auth method lock")
	}
	return nil
}

// MigrateToSSO migrates a user to SSO-only authentication.
// It verifies the user has a linked SSO identity, clears the password hash,
// sets auth_method_lock to "sso", and revokes all sessions.
func (s *AuthService) MigrateToSSO(ctx context.Context, userID uuid.UUID) (*domain.User, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("user not found")
	}

	// Verify user has at least one SSO identity
	if s.ssoIdentityRepo == nil {
		return nil, fmt.Errorf("SSO identity repository not configured")
	}
	identities, err := s.ssoIdentityRepo.ListByUser(ctx, userID)
	if err != nil || len(identities) == 0 {
		return nil, fmt.Errorf("user has no linked SSO identity; link one before migrating")
	}

	// Clear password hash
	user.PasswordHash = nil

	// Set lock
	lock := "sso"
	user.AuthMethodLock = &lock

	if err := s.userRepo.Update(ctx, user); err != nil {
		return nil, err
	}

	// Revoke all sessions — forces re-login via SSO. The access tokens
	// already issued are cut off too: nothing else about the account changes
	// that would invalidate them.
	_ = s.sessionRepo.RevokeAll(ctx, userID)
	if s.revocationCache != nil {
		s.revocationCache.MarkRevoked(ctx, userID)
	}
	s.accessChanged(ctx, auth.AccessChange{UserID: userID})

	slog.Info("user migrated to SSO-only auth",
		"user_id", userID, "email", user.Email,
		"sso_identities", len(identities))

	return user, nil
}

// MigrateToPassword migrates a user to password-only authentication.
// It validates and hashes the new password, sets auth_method_lock to "password",
// updates password_changed_at, and revokes all sessions.
func (s *AuthService) MigrateToPassword(ctx context.Context, userID uuid.UUID, newPassword string) (*domain.User, error) {
	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("user not found")
	}

	// Validate password against policy
	if err := auth.ValidatePassword(newPassword, s.cfg.PasswordPolicy()); err != nil {
		return nil, err
	}

	// Hash and set password
	hash, err := auth.HashPassword(newPassword, s.cfg.PasswordPolicy())
	if err != nil {
		return nil, err
	}

	now := time.Now()
	user.PasswordHash = &hash
	user.PasswordChangedAt = &now

	// Set lock
	lock := "password"
	user.AuthMethodLock = &lock

	if err := s.userRepo.Update(ctx, user); err != nil {
		return nil, err
	}

	// Revoke all sessions — forces re-login via password
	_ = s.sessionRepo.RevokeAll(ctx, userID)
	s.accessChanged(ctx, auth.AccessChange{UserID: userID})

	slog.Info("user migrated to password-only auth",
		"user_id", userID, "email", user.Email)

	return user, nil
}

// SetAuthMethodLock sets or clears the auth method lock for a user.
// Valid values are nil (any method), "sso", or "password".
// Validates that the user has the required credentials for the chosen lock
// to prevent unrecoverable lockout.
func (s *AuthService) SetAuthMethodLock(ctx context.Context, userID uuid.UUID, lock *string) (*domain.User, error) {
	if lock != nil && *lock != "sso" && *lock != "password" {
		return nil, fmt.Errorf("invalid auth_method_lock value: must be null, \"sso\", or \"password\"")
	}

	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("user not found")
	}

	// Validate the user can actually authenticate with the chosen method
	if lock != nil {
		switch *lock {
		case "sso":
			if s.ssoIdentityRepo == nil {
				return nil, fmt.Errorf("cannot lock to SSO: SSO identity repository not configured")
			}
			identities, err := s.ssoIdentityRepo.ListByUser(ctx, userID)
			if err != nil || len(identities) == 0 {
				return nil, fmt.Errorf("cannot lock to SSO: user has no linked SSO identity")
			}
		case "password":
			if user.PasswordHash == nil {
				return nil, fmt.Errorf("cannot lock to password: user has no password set")
			}
		}
	}

	user.AuthMethodLock = lock

	if err := s.userRepo.Update(ctx, user); err != nil {
		return nil, err
	}

	slog.Info("auth method lock changed",
		"user_id", userID, "email", user.Email, "lock", lock)

	return user, nil
}

// EmailNotVerifiedError is returned when security.require_email_verification
// is on and the account has not confirmed its address. It is distinct from a
// credential failure so the UI can offer to resend the verification mail —
// and it is only ever returned after the password has already been checked.
type EmailNotVerifiedError struct{ Email string }

func (e *EmailNotVerifiedError) Error() string {
	return "email address not verified"
}
