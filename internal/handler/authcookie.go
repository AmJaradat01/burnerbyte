package handler

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/clientip"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// Browser clients opt into cookie mode (use_cookie: true on the auth
// endpoints) to keep the refresh token out of JavaScript reach: it is stored
// only in this httpOnly cookie and omitted from JSON responses. API clients
// that never send the flag keep receiving the token in the body as before.
const (
	// refreshCookieName carries no __Host- prefix on purpose: self-hosted
	// deployments commonly run on plain-HTTP LAN addresses where the prefix's
	// mandatory Secure attribute would make browsers drop the cookie.
	refreshCookieName = "bb_refresh_token"
	// refreshCookiePath scopes the cookie to the auth endpoints so it is not
	// attached to regular API traffic.
	refreshCookiePath = "/api/v1/auth"
)

// requestIsHTTPS reports whether the client connection is HTTPS, looking
// through a TLS-terminating proxy. The forwarded header is believed only
// when the peer is a configured trusted proxy — reading it from any caller
// let a client ask for its own refresh cookie to be issued without Secure.
func requestIsHTTPS(r *http.Request) bool {
	return clientip.IsHTTPSFrom(r)
}

// refreshCookieSameSite maps the configured policy to a SameSite mode and
// reports whether Secure must be forced: browsers reject SameSite=None
// cookies without it. "none" is the only mode that works when the API and
// frontend are served from unrelated domains.
func refreshCookieSameSite(cfg *config.Config) (http.SameSite, bool) {
	switch cfg.AuthCookie.SameSite {
	case "strict":
		return http.SameSiteStrictMode, false
	case "none":
		return http.SameSiteNoneMode, true
	default:
		return http.SameSiteLaxMode, false
	}
}

// setRefreshCookie stores the rotated refresh token for cookie-mode clients.
// The lifetime mirrors the refresh-token TTL so the cookie and the session it
// carries expire together.
func setRefreshCookie(w http.ResponseWriter, r *http.Request, cfg *config.Config, token string) {
	sameSite, forceSecure := refreshCookieSameSite(cfg)
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    token,
		Path:     refreshCookiePath,
		MaxAge:   int(cfg.JWT.RefreshTTL / time.Second),
		HttpOnly: true,
		SameSite: sameSite,
		Secure:   forceSecure || requestIsHTTPS(r),
	})
}

// clearRefreshCookie expires the refresh cookie. Attributes must match the
// ones used when setting it, or browsers keep the original cookie.
func clearRefreshCookie(w http.ResponseWriter, r *http.Request, cfg *config.Config) {
	sameSite, forceSecure := refreshCookieSameSite(cfg)
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     refreshCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: sameSite,
		Secure:   forceSecure || requestIsHTTPS(r),
	})
}

// refreshRequestToken returns the refresh token for the request and whether
// the response should operate in cookie mode. A body token takes precedence so
// legacy clients migrate cleanly: their stored token is consumed once and the
// rotated one lands in the cookie (when they ask for it via use_cookie).
// Without a body token, the httpOnly cookie implies cookie mode.
func refreshRequestToken(r *http.Request, bodyToken string, useCookie bool) (token string, cookieMode bool) {
	if bodyToken != "" {
		return bodyToken, useCookie
	}
	if c, err := r.Cookie(refreshCookieName); err == nil && c.Value != "" {
		return c.Value, true
	}
	return "", useCookie
}

// stripRefreshToken returns a copy of tokens without the refresh token, for
// cookie-mode responses where it travels only via Set-Cookie.
func stripRefreshToken(tokens *domain.TokenPair) *domain.TokenPair {
	if tokens == nil {
		return nil
	}
	stripped := *tokens
	stripped.RefreshToken = ""
	return &stripped
}

// Login-binding cookie.
//
// Some sign-ins finish in a second request: the SSO callback hands the
// browser a one-time code (/login?sso_code=...) that the login page then
// exchanges, and a sign-in that hits the session limit hands it a pending
// token (also put in a /login#...pending_token= link by the SSO callback).
// Whoever holds such a value could have it redeemed by someone else's
// browser — completing SSO for their own account, stopping at the redirect
// and sending the link to a victim signs the victim in to the attacker's
// account (login CSRF), and in a temp-mail product the attacker then reads
// whatever mail the victim's new inboxes receive.
//
// So every hand-off is bound to the browser it is issued to: a random value
// goes into this httpOnly cookie and only its hash is stored with the code or
// pending token, and redeeming requires the same cookie. Over HTTPS the
// cookie carries the __Host- prefix, which a sibling subdomain cannot set, so
// an attacker cannot plant their own binding in the victim's browser either.
const (
	loginBindingCookieName       = "bb_login_binding"
	loginBindingCookieNameSecure = "__Host-bb_login_binding"
	// loginBindingTTL covers the pending-login (5m) and SSO-code (60s)
	// lifetimes with room for the user to pick a session to sign out.
	loginBindingTTL = 10 * time.Minute
)

// loginBindingCookie returns the cookie name, path and attributes for the
// request's scheme.
func loginBindingCookie(r *http.Request, cfg *config.Config) (name, path string, sameSite http.SameSite, secure bool) {
	sameSite, forceSecure := refreshCookieSameSite(cfg)
	secure = forceSecure || requestIsHTTPS(r)
	if secure {
		// __Host- requires Secure, Path=/ and no Domain.
		return loginBindingCookieNameSecure, "/", sameSite, true
	}
	return loginBindingCookieName, refreshCookiePath, sameSite, false
}

// newLoginBinding generates a binding value and returns it with its hash.
func newLoginBinding() (value, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	value = hex.EncodeToString(b)
	return value, auth.HashToken(value), nil
}

// setLoginBinding stores a binding value in the browser.
func setLoginBinding(w http.ResponseWriter, r *http.Request, cfg *config.Config, value string) {
	name, path, sameSite, secure := loginBindingCookie(r, cfg)
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   int(loginBindingTTL / time.Second),
		HttpOnly: true,
		SameSite: sameSite,
		Secure:   secure,
	})
}

// clearLoginBinding expires the binding once the hand-off is redeemed.
func clearLoginBinding(w http.ResponseWriter, r *http.Request, cfg *config.Config) {
	name, path, sameSite, secure := loginBindingCookie(r, cfg)
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     path,
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: sameSite,
		Secure:   secure,
	})
}

// presentedLoginBinding returns the hash of the binding cookie the request
// carries, or "" without one. Over HTTPS only the __Host- cookie counts.
func presentedLoginBinding(r *http.Request, cfg *config.Config) string {
	name, _, _, _ := loginBindingCookie(r, cfg)
	c, err := r.Cookie(name)
	if err != nil || c.Value == "" {
		return ""
	}
	return auth.HashToken(c.Value)
}
