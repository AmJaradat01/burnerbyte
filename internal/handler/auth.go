package handler

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/clientip"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

type AuthHandler struct {
	svc      *service.AuthService
	sso      *auth.SSOManager
	cfg      *config.Config
	ssoState *auth.SSOStateStore
	// optionalAuth identifies the caller on public routes that answer
	// differently for a signed-in user (sso-status) without requiring it.
	optionalAuth func(http.Handler) http.Handler
}

// SetOptionalAuth installs the middleware that identifies a signed-in caller
// on public routes (see SSOStatus). Call it before PublicRoutes.
func (h *AuthHandler) SetOptionalAuth(mw func(http.Handler) http.Handler) {
	h.optionalAuth = mw
}

func NewAuthHandler(svc *service.AuthService, sso *auth.SSOManager, cfg *config.Config, ssoState *auth.SSOStateStore) *AuthHandler {
	return &AuthHandler{svc: svc, sso: sso, cfg: cfg, ssoState: ssoState}
}

func (h *AuthHandler) PublicRoutes(r chi.Router, rl *middleware.RateLimiter) {
	// Endpoints that issue or act on the httpOnly refresh cookie are guarded
	// by an Origin check. Under the default SameSite=Lax the browser withholds
	// the cookie on cross-site POSTs anyway; the check is what covers
	// auth_cookie.same_site = "none". Login, register, conflict resolution
	// and the SSO code exchange all set that cookie, so a cross-site form
	// could otherwise sign the victim's browser in to an attacker's account
	// (login CSRF). Non-browser clients send no Origin and are unaffected.
	sameOrigin := middleware.SameOrigin(h.cfg.CORS.AllowedOrigins)

	r.With(rl.RegisterLimiter, sameOrigin).Post("/auth/register", h.Register)
	r.With(rl.LoginLimiter, sameOrigin).Post("/auth/login", h.Login)
	r.With(rl.LoginLimiter, sameOrigin).Post("/auth/login/resolve", h.ResolveLogin)
	r.With(rl.LoginLimiter).Get("/auth/login/pending-sessions", h.GetPendingSessions)
	r.With(rl.SessionLimiter, sameOrigin).Post("/auth/refresh", h.Refresh)
	r.With(rl.SessionLimiter, sameOrigin).Post("/auth/logout", h.Logout)
	r.With(rl.ForgotPasswordLimiter).Post("/auth/forgot-password", h.ForgotPassword)
	r.With(rl.TokenLimiter).Post("/auth/reset-password", h.ResetPassword)
	r.With(rl.TokenLimiter).Get("/auth/verify-email/{token}", h.VerifyEmail)
	r.With(rl.SSOLimiter).Get("/auth/sso/{provider}", h.SSORedirect)
	r.With(rl.SSOLimiter).Get("/auth/sso/{provider}/callback", h.SSOCallback)
	r.With(rl.SSOLimiter, sameOrigin).Post("/auth/sso/exchange", h.SSOExchange)
	r.With(rl.VerificationResendLimiter).Post("/auth/resend-verification", h.ResendVerification)
	if h.optionalAuth != nil {
		r.With(rl.PublicLimiter, h.optionalAuth).Get("/auth/sso-status", h.SSOStatus)
	} else {
		r.With(rl.PublicLimiter).Get("/auth/sso-status", h.SSOStatus)
	}
}

func (h *AuthHandler) AuthenticatedRoutes(r chi.Router, rl *middleware.RateLimiter) {
	r.Get("/auth/me", h.GetMe)
	r.Patch("/auth/me", h.UpdateProfile)
	r.Put("/auth/me/password", h.ChangePassword)
	r.Delete("/auth/me", h.DeleteAccount)
	r.Get("/auth/sessions", h.ListSessions)
	r.Delete("/auth/sessions/{sessionId}", h.RevokeSession)
	r.Delete("/auth/sessions", h.RevokeAllSessions)
	r.Get("/auth/datetime-settings", h.GetDateTimeSettings)
	r.Get("/auth/me/sso", h.ListSSOIdentities)
	r.Delete("/auth/me/sso/{provider}", h.UnlinkSSO)
	r.With(rl.SSOLimiter).Post("/auth/sso/{provider}/link", h.SSOLinkStart)
	r.With(rl.SSOLimiter).Post("/auth/sso/{provider}/reauth", h.SSOReauthStart)
}

func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var input struct {
		domain.CreateUserInput
		UseCookie bool `json:"use_cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if !h.cfg.RuntimeDefaults().AllowRegistration && input.InviteToken == "" {
		writeError(w, http.StatusForbidden, "public registration is disabled")
		return
	}

	if input.Email == "" || input.Password == "" || input.DisplayName == "" {
		writeError(w, http.StatusBadRequest, "email, password, and display_name are required")
		return
	}

	user, tokens, err := h.svc.Register(r.Context(), input.CreateUserInput)
	if err != nil {
		if errors.Is(err, service.ErrRegistrationPendingVerification) {
			// The address already has an account. Answer exactly as for a
			// new account awaiting verification (the owner gets an email
			// saying someone tried to register), so registration does not
			// reveal which addresses have accounts.
			auditRecordEnhanced(r, uuid.Nil, "user.register_existing_address", "user", uuid.Nil, input.Email, map[string]any{
				"email": domain.NormalizeEmail(input.Email), "ip_address": clientip.From(r),
			})
			writeRegistrationPending(w)
			return
		}
		writeServiceError(w, err)
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "user.registered", "user", user.ID, user.Email, map[string]any{"email": user.Email, "display_name": user.DisplayName, "ip_address": clientip.From(r), "verification_required": tokens == nil})
	if tokens == nil {
		// security.require_email_verification is on: no session until the
		// address is confirmed.
		writeRegistrationPending(w)
		return
	}
	if input.UseCookie {
		setRefreshCookie(w, r, h.cfg, tokens.RefreshToken)
		tokens = stripRefreshToken(tokens)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":                  user,
		"tokens":                tokens,
		"verification_required": false,
	})
}

// writeRegistrationPending is the single response for "check your inbox":
// a new account awaiting verification and an address that already has an
// account get byte-for-byte the same answer. No user object is returned,
// since there is none to return in the second case.
func writeRegistrationPending(w http.ResponseWriter) {
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":                  nil,
		"tokens":                nil,
		"verification_required": true,
		"code":                  "email_unverified",
		"message":               "check your inbox: if this address can be registered, we've sent a link to verify it before you sign in",
	})
}

// ResendVerification mails a new verification link. The answer is the same
// whether or not the address has an account, is already verified, or is
// inside the per-address cooldown.
func (h *AuthHandler) ResendVerification(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || strings.TrimSpace(input.Email) == "" {
		writeError(w, http.StatusBadRequest, "email is required")
		return
	}
	if err := h.svc.ResendVerification(r.Context(), input.Email); err != nil {
		slog.Warn("resend verification failed", "error", err)
	}
	auditRecordEnhanced(r, uuid.Nil, "user.verification_resend_requested", "user", uuid.Nil, input.Email, map[string]any{
		"email": domain.NormalizeEmail(input.Email), "ip_address": clientip.From(r),
	})
	writeJSON(w, http.StatusOK, map[string]string{
		"message": "if this address has an account that still needs verifying, a new link is on its way",
	})
}

func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		domain.LoginInput
		UseCookie bool `json:"use_cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if input.Email == "" || input.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password are required")
		return
	}

	// A browser login that hits the session limit continues with a pending
	// token; bind it to this browser (see setLoginBinding). The cookie is
	// only set if the conflict actually happens.
	ctx := r.Context()
	bindingValue := ""
	if input.UseCookie {
		value, hash, err := newLoginBinding()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		bindingValue = value
		ctx = service.WithLoginBinding(ctx, service.LoginBinding{Hash: hash, CookieMode: true})
	}

	user, tokens, err := h.svc.Login(ctx, input.LoginInput, clientip.From(r), r.UserAgent())
	if err != nil {
		// user.locked is recorded once per lock, by the wrong password that
		// set it (which still answers 401); attempts refused while it lasts
		// are recorded as failed logins with reason account_locked.
		var trippedErr *service.LockTrippedError
		if errors.As(err, &trippedErr) {
			scope := "ip"
			if trippedErr.AccountWide {
				scope = "account"
			}
			auditRecordEnhanced(r, uuid.Nil, "user.locked", "user", uuid.Nil, input.Email, map[string]any{"email": input.Email, "ip_address": clientip.From(r), "lockout_duration": trippedErr.RetryAfter.String(), "scope": scope})
		}
		var lockedErr *service.LockedError
		if errors.As(err, &lockedErr) {
			auditRecordEnhanced(r, uuid.Nil, "user.login_failed", "user", uuid.Nil, input.Email, map[string]any{"email": input.Email, "ip_address": clientip.From(r), "reason": "account_locked"})
			writeLocked(w, lockedErr)
			return
		}
		var limitErr *service.SessionLimitError
		if errors.As(err, &limitErr) {
			auditRecordEnhanced(r, uuid.Nil, "user.login_session_conflict", "user", uuid.Nil, input.Email, map[string]any{
				"email":           input.Email,
				"active_sessions": len(limitErr.Sessions),
				"limit":           limitErr.Limit,
			})
			if bindingValue != "" {
				setLoginBinding(w, r, h.cfg, bindingValue)
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":         "session limit reached",
				"code":          "session_limit",
				"pending_token": limitErr.PendingToken,
				"sessions":      limitErr.Sessions,
				"limit":         limitErr.Limit,
			})
			return
		}
		var unverified *service.EmailNotVerifiedError
		if errors.As(err, &unverified) {
			auditRecordEnhanced(r, uuid.Nil, "user.login_failed", "user", uuid.Nil, input.Email, map[string]any{
				"email": input.Email, "ip_address": clientip.From(r), "reason": "email_unverified",
			})
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error": "verify your email address before signing in",
				"code":  "email_unverified",
			})
			return
		}
		msg := err.Error()
		var reason string
		switch {
		case errors.Is(err, service.ErrInvalidCredentials):
			reason = "invalid_credentials"
		case strings.Contains(msg, "SSO login required"):
			// Only reachable with the correct password.
			reason = "sso_enforced"
		case strings.Contains(msg, "locked to"):
			reason = "auth_method_locked"
		default:
			slog.Error("login failed", "error", err)
			writeError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		auditRecordEnhanced(r, uuid.Nil, "user.login_failed", "user", uuid.Nil, input.Email, map[string]any{"email": input.Email, "ip_address": clientip.From(r), "reason": reason})
		writeError(w, http.StatusUnauthorized, msg)
		return
	}

	if input.UseCookie && tokens != nil {
		setRefreshCookie(w, r, h.cfg, tokens.RefreshToken)
		tokens = stripRefreshToken(tokens)
	}
	auditRecordEnhanced(r, uuid.Nil, "user.login", "user", user.ID, user.Email, map[string]any{"email": user.Email, "user_agent": r.Header.Get("User-Agent"), "ip_address": clientip.From(r), "login_method": "password"})
	writeJSON(w, http.StatusOK, map[string]any{
		"user":   user,
		"tokens": tokens,
	})
}

func (h *AuthHandler) ResolveLogin(w http.ResponseWriter, r *http.Request) {
	var input struct {
		domain.ResolveLoginInput
		UseCookie bool `json:"use_cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if input.PendingToken == "" || input.RevokeSessionID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "pending_token and revoke_session_id are required")
		return
	}

	ctx := service.WithLoginBinding(r.Context(), service.LoginBinding{
		Hash: presentedLoginBinding(r, h.cfg), CookieMode: input.UseCookie,
	})
	user, tokens, err := h.svc.ResolveLogin(ctx, input.ResolveLoginInput, clientip.From(r), r.UserAgent())
	if err != nil {
		if errors.Is(err, service.ErrLoginBindingMismatch) {
			auditRecordEnhanced(r, uuid.Nil, "user.login_binding_mismatch", "user", uuid.Nil, "", map[string]any{
				"flow": "session_conflict", "ip_address": clientip.From(r),
			})
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error(), "code": "login_binding_mismatch"})
			return
		}
		var limitErr *service.SessionLimitError
		if errors.As(err, &limitErr) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":         "session limit reached",
				"code":          "session_limit",
				"pending_token": limitErr.PendingToken,
				"sessions":      limitErr.Sessions,
				"limit":         limitErr.Limit,
			})
			return
		}
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	if input.UseCookie && tokens != nil {
		setRefreshCookie(w, r, h.cfg, tokens.RefreshToken)
		tokens = stripRefreshToken(tokens)
	}
	clearLoginBinding(w, r, h.cfg)
	auditRecordEnhanced(r, uuid.Nil, "user.login", "user", user.ID, user.Email, map[string]any{
		"email":             user.Email,
		"login_method":      "password",
		"resolved_conflict": true,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"user":   user,
		"tokens": tokens,
	})
}

func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	var input struct {
		domain.RefreshInput
		UseCookie bool `json:"use_cookie"`
	}
	// An empty body is valid in cookie mode, so only reject malformed JSON.
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	refreshToken, cookieMode := refreshRequestToken(r, input.RefreshToken, input.UseCookie)
	if refreshToken == "" {
		writeError(w, http.StatusUnauthorized, "missing refresh token")
		return
	}

	tokens, err := h.svc.Refresh(r.Context(), refreshToken, clientip.From(r), r.UserAgent())
	if err != nil {
		if cookieMode {
			// The cookie is dead (expired, revoked, or reused); expire it so
			// the browser stops replaying it.
			clearRefreshCookie(w, r, h.cfg)
		}
		var unverified *service.EmailNotVerifiedError
		if errors.As(err, &unverified) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": "verify your email address before signing in",
				"code":  "email_unverified",
			})
			return
		}
		if errors.Is(err, service.ErrRefreshTokenReused) {
			auditRecordEnhanced(r, uuid.Nil, "session.refresh_reuse_detected", "session", uuid.Nil, "", map[string]any{"ip_address": clientip.From(r)})
		}
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}

	if cookieMode {
		// A refresh answered within the reuse grace window (two tabs sending
		// the same cookie) may carry no refresh token: the concurrent request
		// that rotated it has already set the successor cookie, which must
		// not be overwritten or cleared here.
		if tokens.RefreshToken != "" {
			setRefreshCookie(w, r, h.cfg, tokens.RefreshToken)
		}
		tokens = stripRefreshToken(tokens)
	}
	writeJSON(w, http.StatusOK, tokens)
}

// Logout revokes the session chain identified by the refresh token (body or
// cookie) and expires the cookie. It is deliberately public and idempotent:
// signing out must work even when the access token is long gone, and an
// unknown token reveals nothing.
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	var input struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	refreshToken, _ := refreshRequestToken(r, input.RefreshToken, false)
	if refreshToken != "" {
		if session, err := h.svc.Logout(r.Context(), refreshToken); err == nil && session != nil {
			email := ""
			if u, err := h.svc.GetMe(r.Context(), session.UserID); err == nil && u != nil {
				email = u.Email
			}
			auditRecordEnhanced(r, uuid.Nil, "user.logout", "user", session.UserID, email, map[string]any{"email": email, "session_id": session.ID.String(), "ip_address": clientip.From(r)})
		}
	}

	clearRefreshCookie(w, r, h.cfg)
	writeJSON(w, http.StatusOK, map[string]string{"message": "logged out"})
}

func (h *AuthHandler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var input domain.ForgotPasswordInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Always return 200 to not reveal email existence
	if err := h.svc.ForgotPassword(r.Context(), input); err != nil {
		slog.Warn("forgot password failed", "email", input.Email, "error", err)
	}
	auditRecordEnhanced(r, uuid.Nil, "user.forgot_password", "user", uuid.Nil, input.Email, map[string]any{"email": input.Email})
	writeJSON(w, http.StatusOK, map[string]string{"message": "if the email exists, a reset link has been sent"})
}

func (h *AuthHandler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var input domain.ResetPasswordInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	userID, userEmail, err := h.svc.ResetPassword(r.Context(), input)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "user.password_reset", "user", userID, userEmail, map[string]any{"method": "token", "email": userEmail})
	writeJSON(w, http.StatusOK, map[string]string{"message": "password reset successful"})
}

func (h *AuthHandler) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	if token == "" {
		writeError(w, http.StatusBadRequest, "missing verification token")
		return
	}

	userID, userEmail, err := h.svc.VerifyEmail(r.Context(), token)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid or expired verification link")
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "user.email_verified", "user", userID, userEmail, map[string]any{"email": userEmail})
	writeJSON(w, http.StatusOK, map[string]string{"message": "email verified"})
}

func (h *AuthHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	user, err := h.svc.GetMe(r.Context(), uc.UserID)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func (h *AuthHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	if rejectAPIKey(w, r) {
		return
	}
	uc := auth.GetUser(r.Context())
	var input domain.UpdateProfileInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Fetch before state for diff
	beforeUser, _ := h.svc.GetMe(r.Context(), uc.UserID)

	user, err := h.svc.UpdateProfile(r.Context(), uc.UserID, input)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	meta := map[string]any{}
	if beforeUser != nil {
		before := map[string]any{"display_name": beforeUser.DisplayName, "timezone": beforeUser.Timezone, "date_format": beforeUser.DateFormat, "time_format": beforeUser.TimeFormat}
		after := map[string]any{"display_name": user.DisplayName, "timezone": user.Timezone, "date_format": user.DateFormat, "time_format": user.TimeFormat}
		meta["before"] = before
		meta["after"] = after
	}
	auditRecordEnhanced(r, uuid.Nil, "user.profile_updated", "user", uc.UserID, uc.Email, meta)
	writeJSON(w, http.StatusOK, user)
}

func (h *AuthHandler) GetDateTimeSettings(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	user, err := h.svc.GetMe(r.Context(), uc.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load user")
		return
	}
	tz := h.cfg.RuntimeDefaults().Timezone
	if tz == "" {
		tz = "UTC"
	}
	df := h.cfg.RuntimeDefaults().DateFormat
	if df == "" {
		df = "YYYY-MM-DD"
	}
	tf := h.cfg.RuntimeDefaults().TimeFormat
	if tf == "" {
		tf = "24h"
	}
	if user.Timezone != nil && *user.Timezone != "" {
		tz = *user.Timezone
	}
	if user.DateFormat != nil && *user.DateFormat != "" {
		df = *user.DateFormat
	}
	if user.TimeFormat != nil && *user.TimeFormat != "" {
		tf = *user.TimeFormat
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"timezone":    tz,
		"date_format": df,
		"time_format": tf,
	})
}

func (h *AuthHandler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	if rejectAPIKey(w, r) {
		return
	}
	uc := auth.GetUser(r.Context())

	// Block password changes when the user's organization enforces SSO
	if h.svc.IsPasswordChangeBlocked(r.Context(), uc.UserID) {
		writeError(w, http.StatusForbidden, "password changes are disabled when SSO is enforced")
		return
	}

	var input struct {
		domain.ChangePasswordInput
		UseCookie bool `json:"use_cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Every other session is revoked; the caller's own session (identified by
	// the access token's sid claim) is kept. The password change invalidates
	// all access tokens minted before it, so a fresh one is returned and the
	// caller stays signed in.
	tokens, err := h.svc.ChangePassword(r.Context(), uc.UserID, input.ChangePasswordInput, uc.SessionID, clientip.From(r), r.UserAgent())
	if err != nil {
		var lockedErr *service.LockedError
		if errors.As(err, &lockedErr) {
			auditReauthLocked(r, uc, "password_change", lockedErr)
			writeLocked(w, lockedErr)
			return
		}
		if reauthSessionRevoked(w, r, uc, "password_change", err) {
			return
		}
		writeServiceError(w, err)
		return
	}
	currentKept := tokens != nil && tokens.RefreshToken == ""
	if !currentKept && tokens != nil && input.UseCookie {
		// No current session could be kept, so a new one was created.
		setRefreshCookie(w, r, h.cfg, tokens.RefreshToken)
		tokens = stripRefreshToken(tokens)
	}

	auditRecordEnhanced(r, uuid.Nil, "user.password_changed", "user", uc.UserID, uc.Email, map[string]any{
		"email": uc.Email, "sessions_revoked": true, "current_session_kept": currentKept,
	})
	writeJSON(w, http.StatusOK, map[string]any{"message": "password changed", "tokens": tokens})
}

func (h *AuthHandler) DeleteAccount(w http.ResponseWriter, r *http.Request) {
	if rejectAPIKey(w, r) {
		return
	}
	uc := auth.GetUser(r.Context())
	var input domain.DeleteAccountInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Fetch user before deletion for display_name
	displayName := ""
	if user, err := h.svc.GetMe(r.Context(), uc.UserID); err == nil && user != nil {
		displayName = user.DisplayName
	}

	if err := h.svc.DeleteAccount(r.Context(), uc.UserID, uc.SessionID, input, clientip.From(r)); err != nil {
		var lockedErr *service.LockedError
		var blockedErr *service.AccountDeletionBlockedError
		switch {
		case reauthSessionRevoked(w, r, uc, "account_delete", err):
		case errors.Is(err, service.ErrPasswordRequired), errors.Is(err, service.ErrIncorrectPassword), errors.Is(err, service.ErrDeleteEmailMismatch):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, service.ErrReauthRequired):
			writeReauthRequired(w, err, h.cfg.Security.ReauthWindow())
		case errors.As(err, &lockedErr):
			auditReauthLocked(r, uc, "account_delete", lockedErr)
			writeLocked(w, lockedErr)
		case errors.As(err, &blockedErr):
			writeDeletionBlocked(w, blockedErr)
		default:
			writeServiceError(w, err)
		}
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "user.account_deleted", "user", uc.UserID, uc.Email, map[string]any{"email": uc.Email, "display_name": displayName})
	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	sessions, err := h.svc.ListSessions(r.Context(), uc.UserID, uc.SessionID, uc.TokenFamily)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list sessions")
		return
	}
	if sessions == nil {
		sessions = []domain.Session{}
	}
	writeJSON(w, http.StatusOK, sessions)
}

func (h *AuthHandler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	if rejectAPIKey(w, r) {
		return
	}
	uc := auth.GetUser(r.Context())
	sessionID, err := uuid.Parse(chi.URLParam(r, "sessionId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid session ID")
		return
	}

	// Fetch session details before revocation for audit
	sessionIP := ""
	sessionUA := ""
	current := false
	if sess, err := h.svc.GetSession(r.Context(), uc.UserID, sessionID); err == nil && sess != nil {
		current = service.IsCurrentSession(sess, uc.SessionID, uc.TokenFamily)
		if sess.IPAddress != nil {
			sessionIP = *sess.IPAddress
		}
		if sess.UserAgent != nil {
			sessionUA = *sess.UserAgent
		}
	}

	if err := h.svc.RevokeSession(r.Context(), uc.UserID, sessionID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke session")
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "session.revoked", "session", sessionID, uc.Email, map[string]any{"session_id": sessionID.String(), "session_ip": sessionIP, "session_user_agent": sessionUA, "current": current})
	if current {
		// Revoking the session this request came from signs this browser
		// out: its refresh cookie is dead, so drop it rather than leave the
		// client to find out on its next refresh.
		clearRefreshCookie(w, r, h.cfg)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) RevokeAllSessions(w http.ResponseWriter, r *http.Request) {
	if rejectAPIKey(w, r) {
		return
	}
	uc := auth.GetUser(r.Context())
	count, err := h.svc.RevokeAllSessions(r.Context(), uc.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke sessions")
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "session.revoked_all", "session", uc.UserID, uc.Email, map[string]any{"email": uc.Email, "revoked_count": count})
	// The caller's own session is among the revoked, so its cookie is dead too.
	clearRefreshCookie(w, r, h.cfg)
	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) SSOStatus(w http.ResponseWriter, r *http.Request) {
	enabled := h.sso.IsConfigured()
	providers := h.sso.ListProviders()

	resp := map[string]any{
		"enabled":            enabled,
		"allow_registration": h.cfg.RuntimeDefaults().AllowRegistration,
		"providers":          providers,
	}

	// enforce_sso is about the caller: true when an organization the signed-in
	// user belongs to enforces SSO, which is exactly when the server refuses
	// their password sign-in and password changes. It used to reflect
	// whichever organization happened to be first on the platform, so on a
	// multi-org instance users saw another org's policy. A visitor who is not
	// signed in has no organization to answer for: false (the server still
	// refuses a password sign-in that SSO enforcement rules out).
	enforce := false
	if uc := auth.GetUser(r.Context()); uc != nil && !uc.IsAPIKey() {
		enforce = h.svc.IsPasswordChangeBlocked(r.Context(), uc.UserID)
	}
	resp["enforce_sso"] = enforce

	resp["password_policy"] = map[string]any{
		"min_length":        h.cfg.PasswordPolicy().MinLength,
		"require_uppercase": h.cfg.PasswordPolicy().RequireUppercase,
		"require_lowercase": h.cfg.PasswordPolicy().RequireLowercase,
		"require_number":    h.cfg.PasswordPolicy().RequireNumber,
		"require_special":   h.cfg.PasswordPolicy().RequireSpecial,
	}
	writeJSON(w, http.StatusOK, resp)
}

// SSORedirect starts an SSO sign-in by navigating the browser to the
// provider. It is a public route, so it only ever starts a login: linking
// needs an authenticated caller and goes through SSOLinkStart.
func (h *AuthHandler) SSORedirect(w http.ResponseWriter, r *http.Request) {
	providerName := chi.URLParam(r, "provider")
	if !h.sso.IsProviderConfigured(providerName) {
		writeError(w, http.StatusNotFound, "SSO provider not configured")
		return
	}
	if r.URL.Query().Get("intent") == "link" {
		// A top-level navigation carries no bearer token, so the link
		// intent could never be tied to an account here; the old flow
		// silently fell through to "sign in before linking".
		writeError(w, http.StatusBadRequest, "linking an SSO account must be started with POST /api/v1/auth/sso/{provider}/link")
		return
	}
	redirectURL, ok := h.startSSO(w, r, providerName, auth.SSOStateData{Intent: auth.SSOIntentLogin})
	if !ok {
		return
	}
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

// SSOLinkStart begins linking an SSO identity to the signed-in account.
//
// The profile page used to navigate to GET /auth/sso/{provider}?intent=link.
// A navigation sends no Authorization header, so the public redirect handler
// never saw a user and every link attempt failed. This authenticated endpoint
// records the link intent against the caller's own user ID server-side, sets
// the state cookies (the client calls it with credentials), and returns the
// provider URL for the client to navigate to.
func (h *AuthHandler) SSOLinkStart(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	if uc == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	providerName := chi.URLParam(r, "provider")
	if !h.sso.IsProviderConfigured(providerName) {
		writeError(w, http.StatusNotFound, "SSO provider not configured")
		return
	}
	redirectURL, ok := h.startSSO(w, r, providerName, auth.SSOStateData{Intent: auth.SSOIntentLink, UserID: uc.UserID.String()})
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"redirect_url": redirectURL})
}

// SSOReauthStart begins a re-authentication with an identity provider the
// caller has linked. Accounts without a password confirm irreversible
// actions (deleting the account) with a recent sign-in instead; this lets
// them refresh their current session's sign-in time without signing in
// again from scratch. The provider is asked to authenticate the user anew
// (prompt=login, max_age=0), and the callback only accepts an identity that
// is already linked to the caller.
func (h *AuthHandler) SSOReauthStart(w http.ResponseWriter, r *http.Request) {
	if rejectAPIKey(w, r) {
		return
	}
	uc := auth.GetUser(r.Context())
	if uc == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if uc.SessionID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "this session cannot be re-authenticated; sign out and sign in again")
		return
	}
	providerName := chi.URLParam(r, "provider")
	if !h.sso.IsProviderConfigured(providerName) {
		writeError(w, http.StatusNotFound, "SSO provider not configured")
		return
	}
	// The page to come back to is optional and limited to the app's own
	// pages that ask for a re-authentication; it is kept with the state
	// record, so the callback never takes a destination from the client.
	var input struct {
		ReturnTo string `json:"return_to"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	returnTo, valid := reauthReturnPath(input.ReturnTo)
	if !valid {
		writeError(w, http.StatusBadRequest, "return_to must be one of: "+strings.Join(reauthReturnPaths, ", "))
		return
	}
	if !h.svc.HasSSOIdentity(r.Context(), uc.UserID, providerName) {
		writeError(w, http.StatusBadRequest, "no "+providerName+" account is linked to your profile")
		return
	}
	redirectURL, ok := h.startSSO(w, r, providerName, auth.SSOStateData{
		Intent: auth.SSOIntentReauth, UserID: uc.UserID.String(), SessionID: uc.SessionID.String(),
		ReturnTo: returnTo,
	})
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"redirect_url": redirectURL})
}

// reauthReturnPaths are the app pages an SSO re-authentication may send the
// browser back to, each matched exactly as written: no prefix, no other
// query and no fragment, so the redirect can only ever land on one of these
// pages of the app. The first is the default. Settings pages are named the
// way the settings page itself addresses them, /settings?section=<key>: the
// General section (the organization's danger zone), Storage (where the
// platform owner confirms storage changes) and Stored files.
var reauthReturnPaths = []string{
	"/profile/delete",
	"/settings?section=general",
	"/settings?section=storage",
	"/settings?section=files",
}

// reauthLegacyReturnPaths are the settings return paths 1.30.0 pages sent,
// still accepted and rewritten to the section style above: a
// re-authentication started from a 1.30.0 page (a tab opened before the
// upgrade, or a state recorded by a 1.30.0 server and completed by this one)
// still comes back to the right section. They are never sent back as given;
// /settings/storage stays a page of the web app only to forward old links.
// Remove these in 1.31.0.
var reauthLegacyReturnPaths = map[string]string{
	"/settings":         "/settings?section=general",
	"/settings/storage": "/settings?section=storage",
}

// reauthReturnPath resolves a requested return_to to the page to come back
// to: empty means the default, a listed path itself, a 1.30.0 path its
// current form; anything else is refused (ok == false).
func reauthReturnPath(requested string) (string, bool) {
	if requested == "" {
		return reauthReturnPaths[0], true
	}
	if slices.Contains(reauthReturnPaths, requested) {
		return requested, true
	}
	if current, ok := reauthLegacyReturnPaths[requested]; ok {
		return current, true
	}
	return "", false
}

// startSSO generates a state value, records its intent (with the PKCE
// verifier and nonce) server-side, sets the state and origin cookies and
// returns the provider's authorization URL. On failure it writes the error
// response and returns ok == false.
func (h *AuthHandler) startSSO(w http.ResponseWriter, r *http.Request, providerName string, data auth.SSOStateData) (string, bool) {
	state, err := h.sso.GenerateState()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate state")
		return "", false
	}
	flow, err := auth.NewSSOFlow(data.Intent == auth.SSOIntentReauth)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate state")
		return "", false
	}

	origin := h.ssoOrigin(r)
	scheme := "http"
	if clientip.IsHTTPSFrom(r) {
		scheme = "https"
	}

	// The intent is recorded server-side against the random state value. The
	// cookie carries only that opaque value, so a client that can write the
	// cookie still cannot choose which account a link targets.
	data.Origin = origin
	data.CodeVerifier = flow.CodeVerifier
	data.Nonce = flow.Nonce
	if err := h.ssoState.Store(r.Context(), state, data); err != nil {
		slog.Error("failed to store SSO state", "error", err, "provider", providerName)
		writeError(w, http.StatusInternalServerError, "failed to start SSO")
		return "", false
	}

	redirectURL, err := h.sso.RedirectURL(r.Context(), providerName, state, flow)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return "", false
	}

	http.SetCookie(w, &http.Cookie{
		Name: "sso_state", Value: state, Path: "/", MaxAge: 600,
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: scheme == "https",
	})
	http.SetCookie(w, &http.Cookie{
		Name: "sso_origin", Value: origin, Path: "/", MaxAge: 600,
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: scheme == "https",
	})
	return redirectURL, true
}

// ssoOrigin determines the frontend origin the callback redirects back to:
// the request's Origin (or Referer) when it is an allowed CORS origin,
// otherwise the configured frontend URL.
func (h *AuthHandler) ssoOrigin(r *http.Request) string {
	origin := r.Header.Get("Origin")
	if origin == "" {
		if ref := r.Header.Get("Referer"); ref != "" {
			if u, err := url.Parse(ref); err == nil {
				origin = u.Scheme + "://" + u.Host
			}
		}
	}
	for _, allowed := range h.cfg.CORS.AllowedOrigins {
		if origin != "" && origin == allowed {
			return origin
		}
	}
	return h.cfg.Server.FrontendURL
}

func (h *AuthHandler) SSOCallback(w http.ResponseWriter, r *http.Request) {
	providerName := chi.URLParam(r, "provider")
	if !h.sso.IsProviderConfigured(providerName) {
		writeError(w, http.StatusNotFound, "SSO provider not configured")
		return
	}
	cookie, err := r.Cookie("sso_state")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing state cookie")
		return
	}

	// The cookie must echo the state the provider returned; constant-time so
	// the comparison leaks nothing about the expected value.
	stateParam := r.URL.Query().Get("state")
	if stateParam == "" || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(stateParam)) != 1 {
		writeError(w, http.StatusBadRequest, "invalid state parameter")
		return
	}

	// Clear state cookie
	http.SetCookie(w, &http.Cookie{Name: "sso_state", Path: "/", MaxAge: -1})

	// The intent and the link target come from the server's own record, not
	// from anything the client held. Consuming deletes it, so a callback
	// cannot be replayed.
	stateData, err := h.ssoState.Consume(r.Context(), stateParam)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid or expired state")
		return
	}
	intent := stateData.Intent
	linkUserID := stateData.UserID

	// Read and clear origin cookie
	frontendURL := h.cfg.Server.FrontendURL
	if oc, err := r.Cookie("sso_origin"); err == nil && oc.Value != "" {
		// Accept origin if it matches any allowed CORS origin or the configured frontend URL
		validOrigin := oc.Value == h.cfg.Server.FrontendURL
		if !validOrigin {
			for _, allowed := range h.cfg.CORS.AllowedOrigins {
				if oc.Value == allowed {
					validOrigin = true
					break
				}
			}
		}
		if validOrigin {
			frontendURL = oc.Value
		}
	}
	http.SetCookie(w, &http.Cookie{Name: "sso_origin", Path: "/", MaxAge: -1})

	result, err := h.sso.HandleCallback(r.Context(), providerName, r, stateData.Flow())
	if err != nil {
		auditRecordEnhanced(r, uuid.Nil, "user.sso_login_failed", "user", uuid.Nil, "", map[string]any{
			"provider": providerName, "reason": err.Error(), "ip_address": clientip.From(r),
		})
		// The browser is sitting on this callback URL, so send it back to the
		// SPA login page (which surfaces #error) rather than rendering raw JSON.
		// The provider-side detail stays in the audit log, not the response.
		redirectSSOLoginError(w, r, frontendURL, "could not verify the sign-in response. Please try again.")
		return
	}

	// Re-authentication for an action that needs a recent sign-in.
	if intent == auth.SSOIntentReauth {
		h.finishSSOReauth(w, r, frontendURL, providerName, stateData, result)
		return
	}

	// Handle link intent
	if intent == auth.SSOIntentLink && linkUserID != "" {
		userID, parseErr := uuid.Parse(linkUserID)
		if parseErr != nil {
			slog.Warn("invalid linkUserID in SSO callback state", "linkUserID", linkUserID, "provider", providerName, "ip", clientip.From(r))
			writeError(w, http.StatusBadRequest, "invalid user ID in link intent")
			return
		}
		if err := h.svc.LinkSSOIdentity(r.Context(), userID, result); err != nil {
			// A failed link (e.g. the identity is already bound to another
			// account) is security-relevant, so record it and send the browser
			// back to the profile page with a curated message rather than JSON.
			auditRecordEnhanced(r, userID, "user.sso_link_failed", "user", userID, result.Email, map[string]any{
				"provider": providerName, "subject": result.Subject, "reason": err.Error(),
			})
			http.Redirect(w, r, frontendURL+"/profile?sso_error="+url.QueryEscape(ssoLinkErrorMessage(err)), http.StatusFound)
			return
		}
		auditRecordEnhanced(r, uuid.Nil, "user.sso_linked", "user", userID, result.Email, map[string]any{
			"provider": providerName, "subject": result.Subject,
		})
		http.Redirect(w, r, frontendURL+"/profile?sso_linked="+providerName, http.StatusFound)
		return
	}

	// Default: login intent. Whatever this sign-in hands back to the browser
	// (a one-time code, or a pending token on a session conflict) is bound to
	// this browser through the login-binding cookie.
	bindingValue, bindingHash, err := newLoginBinding()
	if err != nil {
		redirectSSOLoginError(w, r, frontendURL, "we couldn't complete the sign-in. Please try again.")
		return
	}
	ctx := service.WithLoginBinding(r.Context(), service.LoginBinding{Hash: bindingHash, CookieMode: true})
	user, tokens, err := h.svc.SSOLogin(ctx, result, clientip.From(r), r.UserAgent())
	if err != nil {
		var limitErr *service.SessionLimitError
		if errors.As(err, &limitErr) {
			auditRecordEnhanced(r, uuid.Nil, "user.login_session_conflict", "user", uuid.Nil, result.Email, map[string]any{
				"email": result.Email, "provider": providerName, "active_sessions": len(limitErr.Sessions), "limit": limitErr.Limit,
			})
			setLoginBinding(w, r, h.cfg, bindingValue)
			// Redirect to login page with session conflict data in hash fragment
			http.Redirect(w, r, fmt.Sprintf("%s/login#session_conflict=true&pending_token=%s&limit=%d",
				frontendURL,
				url.QueryEscape(limitErr.PendingToken),
				limitErr.Limit), http.StatusFound)
			return
		}
		auditRecordEnhanced(r, uuid.Nil, "user.sso_login_failed", "user", uuid.Nil, result.Email, map[string]any{
			"provider": providerName, "reason": err.Error(), "email": result.Email,
		})
		// Send the browser back to the login page with an actionable message for
		// known rejections (unverified email, auth-method lock, invite required);
		// anything else collapses to a generic message so internal errors aren't
		// leaked into the URL.
		redirectSSOLoginError(w, r, frontendURL, ssoLoginErrorMessage(err))
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "user.sso_login", "user", user.ID, user.Email, map[string]any{
		"email": user.Email, "provider": providerName, "subject": result.Subject, "is_new_user": user.CreatedAt.After(time.Now().Add(-10 * time.Second)),
	})

	code := uuid.New().String()
	if err := h.svc.StoreSSOCode(r.Context(), code, tokens, user.ID, bindingHash); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store SSO code")
		return
	}
	setLoginBinding(w, r, h.cfg, bindingValue)

	http.Redirect(w, r, fmt.Sprintf("%s/login?sso_code=%s",
		frontendURL,
		url.QueryEscape(code)), http.StatusFound)
}

// finishSSOReauth completes an SSO re-authentication started by
// SSOReauthStart and sends the browser back to the page that asked for it
// (the return_to recorded with the state, re-checked against the allowlist).
func (h *AuthHandler) finishSSOReauth(w http.ResponseWriter, r *http.Request, frontendURL, providerName string, stateData *auth.SSOStateData, result *domain.SSOCallbackResult) {
	returnTo, valid := reauthReturnPath(stateData.ReturnTo)
	if !valid {
		returnTo = reauthReturnPaths[0]
	}
	back := frontendURL + returnTo
	if strings.Contains(returnTo, "?") {
		back += "&"
	} else {
		back += "?"
	}
	userID, err1 := uuid.Parse(stateData.UserID)
	sessionID, err2 := uuid.Parse(stateData.SessionID)
	if err1 != nil || err2 != nil {
		http.Redirect(w, r, back+"reauth_error="+url.QueryEscape("we couldn't confirm your identity. Please try again."), http.StatusFound)
		return
	}
	if err := h.svc.ConfirmSSOReauth(r.Context(), userID, sessionID, result); err != nil {
		auditRecordEnhanced(r, uuid.Nil, "user.sso_reauth_failed", "user", userID, result.Email, map[string]any{
			"provider": providerName, "reason": err.Error(), "ip_address": clientip.From(r),
		})
		http.Redirect(w, r, back+"reauth_error="+url.QueryEscape(ssoReauthErrorMessage(err)), http.StatusFound)
		return
	}
	auditRecordEnhanced(r, uuid.Nil, "user.sso_reauthenticated", "user", userID, result.Email, map[string]any{
		"provider": providerName, "session_id": sessionID.String(),
	})
	http.Redirect(w, r, back+"reauth=ok", http.StatusFound)
}

// ssoReauthErrorMessage maps a ConfirmSSOReauth error to a user-facing one.
func ssoReauthErrorMessage(err error) string {
	switch {
	case errors.Is(err, service.ErrReauthWrongIdentity):
		return "you signed in with a different account than the one linked to your profile."
	case errors.Is(err, service.ErrReauthNotFresh):
		return "your identity provider did not ask you to sign in again. Please try again."
	case errors.Is(err, service.ErrReauthSessionGone):
		return "your session has ended. Sign in again, then retry."
	default:
		return "we couldn't confirm your identity. Please try again."
	}
}

// redirectSSOLoginError sends the browser back to the SPA login page with the
// message in the URL fragment (#error=...). The login page reads it and shows a
// toast. A fragment is used rather than a query param so the message is not sent
// to the server on the follow-up navigation and does not leak via Referer.
func redirectSSOLoginError(w http.ResponseWriter, r *http.Request, frontendURL, message string) {
	http.Redirect(w, r, frontendURL+"/login#error="+url.QueryEscape(message), http.StatusFound)
}

// ssoLoginErrorMessage maps an SSOLogin error to a user-facing message. Known
// rejections the user can act on are passed through verbatim; everything else
// (wrapped database/provider errors) collapses to a generic message so internal
// detail is never rendered in the browser. This mirrors the string-matching
// convention used by writeServiceError.
func ssoLoginErrorMessage(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "is not verified by"),
		strings.Contains(msg, "has not been verified"),
		strings.Contains(msg, "is not allowed for SSO"),
		strings.Contains(msg, "is not available"),
		strings.Contains(msg, "requires an invite"),
		strings.Contains(msg, "is not allowed for this invite"),
		strings.Contains(msg, "locked to SSO"),
		strings.Contains(msg, "locked to password"):
		return msg
	default:
		return "we couldn't complete the sign-in. Please try again or contact your administrator."
	}
}

// ssoLinkErrorMessage maps a LinkSSOIdentity error to a user-facing message for
// the profile linking flow, passing through the actionable cases and hiding
// wrapped internal errors behind a generic message.
func ssoLinkErrorMessage(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "already linked to another account"),
		strings.Contains(msg, "already have a"),
		strings.Contains(msg, "locked to"):
		return msg
	default:
		return "we couldn't link this account. Please try again."
	}
}

func (h *AuthHandler) GetPendingSessions(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
		writeError(w, http.StatusBadRequest, "token is required")
		return
	}
	ctx := service.WithLoginBinding(r.Context(), service.LoginBinding{Hash: presentedLoginBinding(r, h.cfg)})
	sessions, limit, err := h.svc.GetPendingSessions(ctx, token)
	if err != nil {
		if errors.Is(err, service.ErrLoginBindingMismatch) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error(), "code": "login_binding_mismatch"})
			return
		}
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions": sessions,
		"limit":    limit,
	})
}

func (h *AuthHandler) SSOExchange(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code      string `json:"code"`
		UseCookie bool   `json:"use_cookie"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Code == "" {
		writeError(w, http.StatusBadRequest, "code is required")
		return
	}
	// The code is redeemable only by the browser that completed the SSO
	// callback (login-binding cookie), so a code planted in someone else's
	// browser cannot sign them in to the wrong account.
	data, err := h.svc.ExchangeSSOCode(r.Context(), body.Code, presentedLoginBinding(r, h.cfg))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid or expired code")
		return
	}
	clearLoginBinding(w, r, h.cfg)
	resp := map[string]string{
		"access_token": data.AccessToken,
		"user_id":      data.UserID,
	}
	if body.UseCookie {
		setRefreshCookie(w, r, h.cfg, data.RefreshToken)
	} else {
		resp["refresh_token"] = data.RefreshToken
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *AuthHandler) ListSSOIdentities(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	identities, err := h.svc.GetSSOIdentities(r.Context(), uc.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list SSO identities")
		return
	}
	if identities == nil {
		identities = []domain.SSOIdentity{}
	}
	writeJSON(w, http.StatusOK, identities)
}

func (h *AuthHandler) UnlinkSSO(w http.ResponseWriter, r *http.Request) {
	if rejectAPIKey(w, r) {
		return
	}
	uc := auth.GetUser(r.Context())
	provider := chi.URLParam(r, "provider")
	if provider == "" {
		writeError(w, http.StatusBadRequest, "provider is required")
		return
	}

	if err := h.svc.UnlinkSSOIdentity(r.Context(), uc.UserID, provider); err != nil {
		writeServiceError(w, err)
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "user.sso_unlinked", "user", uc.UserID, uc.Email, map[string]any{
		"provider": provider,
	})
	w.WriteHeader(http.StatusNoContent)
}

// Shared JSON helpers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	code := "error"
	switch status {
	case http.StatusBadRequest:
		code = "validation_error"
	case http.StatusUnauthorized:
		code = "unauthenticated"
	case http.StatusForbidden:
		code = "forbidden"
	case http.StatusNotFound:
		code = "not_found"
	case http.StatusConflict:
		code = "conflict"
	case http.StatusTooManyRequests:
		code = "rate_limited"
	case http.StatusInternalServerError:
		code = "internal_error"
	}
	writeJSON(w, status, map[string]string{"error": msg, "code": code})
}

// writeLocked answers a password attempt refused by the lockout: 423 with
// code "locked", a Retry-After header and the same delay in seconds as
// retry_after. Sign-in and the password re-verification of sensitive actions
// answer alike, so neither says more than the other.
func writeLocked(w http.ResponseWriter, err *service.LockedError) {
	secs := int(math.Ceil(err.RetryAfter.Seconds()))
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusLocked, map[string]any{
		"error":       err.Error(),
		"code":        "locked",
		"retry_after": secs,
	})
}

// auditReauthLocked records a password re-verification refused by the
// lockout. action names what the caller was confirming.
func auditReauthLocked(r *http.Request, uc *auth.UserContext, action string, err *service.LockedError) {
	auditRecordEnhanced(r, uuid.Nil, "user.reauth_locked", "user", uc.UserID, uc.Email, map[string]any{
		"email": uc.Email, "ip_address": clientip.From(r), "action": action,
		"lockout_duration": err.RetryAfter.String(),
	})
}

// reauthSessionRevoked handles the re-verification answers that end the
// session, all with 401 and code "session_revoked_reauth", which tells the
// client to sign out rather than try to refresh:
//
//   - service.ErrReauthSessionRevoked: this request was the
//     security.reauth_max_failures-th wrong password in a row on the session
//     and signed it out. It records user.reauth_session_revoked, once per
//     revocation.
//   - service.ErrReauthAttemptsExhausted: the session has used up its
//     attempts; the password was not checked. Not audited again.
//   - service.ErrReauthSessionSignedOut: the password was right, but the
//     session was signed out while it was being checked; nothing was done.
//
// action names what the caller was confirming. It reports whether err was
// one of these.
func reauthSessionRevoked(w http.ResponseWriter, r *http.Request, uc *auth.UserContext, action string, err error) bool {
	switch {
	case errors.Is(err, service.ErrReauthSessionRevoked):
		auditRecordEnhanced(r, uuid.Nil, "user.reauth_session_revoked", "user", uc.UserID, uc.Email, map[string]any{
			"email": uc.Email, "ip_address": clientip.From(r), "action": action,
			"session_id": uc.SessionID.String(),
		})
	case errors.Is(err, service.ErrReauthAttemptsExhausted), errors.Is(err, service.ErrReauthSessionSignedOut):
	default:
		return false
	}
	writeJSON(w, http.StatusUnauthorized, map[string]string{
		"error": err.Error(),
		"code":  "session_revoked_reauth",
	})
	return true
}

// writeDeletionBlocked answers an account deletion refused because the
// account still holds a role nobody else does: 409 with code
// "account_deletion_blocked" and the organizations, teams and system-admin
// role to hand over first.
func writeDeletionBlocked(w http.ResponseWriter, err *service.AccountDeletionBlockedError) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":    err.Error(),
		"code":     "account_deletion_blocked",
		"blockers": err.Blockers,
	})
}

// writeReauthRequired answers an irreversible action whose caller has no
// password and has not signed in recently on this session: 403 with code
// "reauth_required" and the window (in seconds) within which a sign-in or an
// SSO re-authentication counts as recent.
func writeReauthRequired(w http.ResponseWriter, err error, window time.Duration) {
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":           err.Error(),
		"code":            "reauth_required",
		"max_age_seconds": int(window / time.Second),
	})
}
