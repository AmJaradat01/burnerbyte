package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

type bindingFixture struct {
	h       *AuthHandler
	svc     *service.AuthService
	codes   *auth.SSOCodeStore
	pending *auth.PendingLoginStore
}

func newBindingFixture(t *testing.T) *bindingFixture {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := &config.Config{}
	cfg.Server.FrontendURL = "https://app.example.com"
	codes := auth.NewSSOCodeStore(rdb, time.Minute)
	pending := auth.NewPendingLoginStore(rdb, 5*time.Minute)
	svc := service.NewAuthService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		nil, nil, nil, cfg, nil, pending, codes)
	return &bindingFixture{h: NewAuthHandler(svc, nil, cfg, nil), svc: svc, codes: codes, pending: pending}
}

func bindingCookieFrom(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if strings.HasSuffix(c.Name, "bb_login_binding") {
			return c
		}
	}
	return nil
}

func TestLoginBindingCookie_HostPrefixOverHTTPS(t *testing.T) {
	cfg := &config.Config{}
	plain := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/auth/sso/okta/callback", nil)
	if name, path, _, secure := loginBindingCookie(plain, cfg); name != loginBindingCookieName || path != refreshCookiePath || secure {
		t.Fatalf("plain http: got %s %s secure=%v", name, path, secure)
	}

	tls := httptest.NewRequest(http.MethodGet, "https://api.example.com/api/v1/auth/sso/okta/callback", nil)
	name, path, _, secure := loginBindingCookie(tls, cfg)
	if name != loginBindingCookieNameSecure || path != "/" || !secure {
		t.Fatalf("https: got %s %s secure=%v", name, path, secure)
	}

	// Over HTTPS a cookie without the __Host- prefix (which a sibling
	// subdomain could have planted) is not accepted as the binding.
	tls.AddCookie(&http.Cookie{Name: loginBindingCookieName, Value: "planted"})
	if got := presentedLoginBinding(tls, cfg); got != "" {
		t.Fatalf("unprefixed cookie accepted over https: %q", got)
	}

	rec := httptest.NewRecorder()
	setLoginBinding(rec, tls, cfg, "v")
	c := bindingCookieFrom(t, rec)
	if c == nil || !c.HttpOnly || !c.Secure || c.Domain != "" || c.Path != "/" {
		t.Fatalf("unexpected binding cookie %+v", c)
	}
}

func TestSSOExchange_RequiresTheBrowserBinding(t *testing.T) {
	ctx := context.Background()
	value, hash, err := newLoginBinding()
	if err != nil {
		t.Fatal(err)
	}

	exchange := func(f *bindingFixture, code, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/auth/sso/exchange", strings.NewReader(`{"code":"`+code+`"}`))
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: loginBindingCookieName, Value: cookie})
		}
		rec := httptest.NewRecorder()
		f.h.SSOExchange(rec, req)
		return rec
	}

	for name, cookie := range map[string]string{"no cookie": "", "another browser's cookie": "someone-else"} {
		t.Run(name, func(t *testing.T) {
			f := newBindingFixture(t)
			if err := f.codes.Store(ctx, "code1", "acc", "ref", uuid.New(), hash); err != nil {
				t.Fatal(err)
			}
			if rec := exchange(f, "code1", cookie); rec.Code != http.StatusUnauthorized {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			// The attempt burns the code: it cannot be retried with the
			// right cookie by whoever planted it either.
			if rec := exchange(f, "code1", value); rec.Code != http.StatusUnauthorized {
				t.Fatalf("code reusable after a failed exchange: %d", rec.Code)
			}
		})
	}

	t.Run("an unbound code is never redeemable", func(t *testing.T) {
		f := newBindingFixture(t)
		if err := f.codes.Store(ctx, "code2", "acc", "ref", uuid.New(), ""); err != nil {
			t.Fatal(err)
		}
		if rec := exchange(f, "code2", value); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status %d", rec.Code)
		}
	})

	t.Run("the binding browser redeems it and the cookie is cleared", func(t *testing.T) {
		f := newBindingFixture(t)
		uid := uuid.New()
		if err := f.codes.Store(ctx, "code3", "acc", "ref", uid, hash); err != nil {
			t.Fatal(err)
		}
		rec := exchange(f, "code3", value)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		var body map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["access_token"] != "acc" || body["user_id"] != uid.String() {
			t.Fatalf("unexpected body %v", body)
		}
		if c := bindingCookieFrom(t, rec); c == nil || c.MaxAge >= 0 {
			t.Fatalf("binding cookie not cleared: %+v", c)
		}
	})
}

func TestPendingLogin_RequiresTheBrowserBinding(t *testing.T) {
	ctx := context.Background()
	value, hash, err := newLoginBinding()
	if err != nil {
		t.Fatal(err)
	}

	resolve := func(f *bindingFixture, token, cookie string, useCookie bool) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{
			"pending_token": token, "revoke_session_id": uuid.New(), "use_cookie": useCookie,
		})
		req := httptest.NewRequest(http.MethodPost, "/auth/login/resolve", strings.NewReader(string(body)))
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: loginBindingCookieName, Value: cookie})
		}
		rec := httptest.NewRecorder()
		f.h.ResolveLogin(rec, req)
		return rec
	}
	list := func(f *bindingFixture, token, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/auth/login/pending-sessions?token="+token, nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: loginBindingCookieName, Value: cookie})
		}
		rec := httptest.NewRecorder()
		f.h.GetPendingSessions(rec, req)
		return rec
	}
	mismatch := func(t *testing.T, rec *httptest.ResponseRecorder) {
		t.Helper()
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusUnauthorized || body["code"] != "login_binding_mismatch" {
			t.Fatalf("want 401 login_binding_mismatch, got %d %s", rec.Code, rec.Body.String())
		}
	}

	f := newBindingFixture(t)
	bound, err := f.pending.Store(ctx, auth.PendingLogin{UserID: uuid.New(), IP: "10.0.0.1", BindingHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	unbound, err := f.pending.Store(ctx, auth.PendingLogin{UserID: uuid.New(), IP: "10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("a bound token without its cookie is refused and left for its owner", func(t *testing.T) {
		mismatch(t, resolve(f, bound, "", true))
		mismatch(t, resolve(f, bound, "someone-else", false))
		mismatch(t, list(f, bound, ""))
		mismatch(t, list(f, bound, "someone-else"))
		if _, err := f.pending.Peek(ctx, bound); err != nil {
			t.Fatalf("a refused attempt consumed the token: %v", err)
		}
	})

	t.Run("an unbound token never becomes a cookie session", func(t *testing.T) {
		mismatch(t, resolve(f, unbound, value, true))
		if _, err := f.pending.Peek(ctx, unbound); err != nil {
			t.Fatalf("a refused attempt consumed the token: %v", err)
		}
	})
}

// The SSO code a callback hands to the login page must be stored with the
// binding hash the callback put in the browser.
func TestStoreSSOCode_RecordsBinding(t *testing.T) {
	f := newBindingFixture(t)
	ctx := context.Background()
	if err := f.svc.StoreSSOCode(ctx, "c", &domain.TokenPair{AccessToken: "a", RefreshToken: "r"}, uuid.New(), "h"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ExchangeSSOCode(ctx, "c", "other"); err == nil {
		t.Fatal("exchanged with the wrong binding")
	}
}
