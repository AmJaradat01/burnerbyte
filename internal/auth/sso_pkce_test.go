package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// fakeOIDC is a minimal OpenID provider: discovery, JWKS and a token
// endpoint that enforces PKCE the way a real provider does.
type fakeOIDC struct {
	srv *httptest.Server
	key *rsa.PrivateKey

	mu        sync.Mutex
	challenge string // code_challenge sent with the authorization request
	nonce     string // nonce the ID token will carry
	authTime  time.Time
}

func newFakeOIDC(t *testing.T) *fakeOIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeOIDC{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.srv.URL,
			"authorization_endpoint":                f.srv.URL + "/authorize",
			"token_endpoint":                        f.srv.URL + "/token",
			"jwks_uri":                              f.srv.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		challenge, nonce, authTime := f.challenge, f.nonce, f.authTime
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if challenge != "" && base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"PKCE verification failed"}`))
			return
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss": f.srv.URL, "aud": "cid", "sub": "user-1",
			"email": "u@example.com", "email_verified": true, "name": "U",
			"nonce": nonce, "auth_time": authTime.Unix(),
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		})
		tok.Header["kid"] = "k1"
		signed, err := tok.SignedString(key)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "token_type": "Bearer", "expires_in": 3600, "id_token": signed,
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func newOIDCManager(t *testing.T, f *fakeOIDC) *SSOManager {
	t.Helper()
	mgr := NewSSOManager(&config.Config{}, nil)
	mgr.LoadProviders(context.Background(), []domain.SSOProvider{{
		Name: "okta", ProviderType: "oidc", ClientID: "cid", ClientSecret: "secret",
		RedirectURL: "https://api.example.com/api/v1/auth/sso/okta/callback",
		IssuerURL:   f.srv.URL, Enabled: true,
	}})
	if !mgr.IsProviderConfigured("okta") {
		t.Fatal("fake provider did not load")
	}
	return mgr
}

// authorize starts a sign-in and records what the provider would remember
// from the authorization request.
func (f *fakeOIDC) authorize(t *testing.T, mgr *SSOManager, flow SSOFlow) url.Values {
	t.Helper()
	raw, err := mgr.RedirectURL(context.Background(), "okta", "state-1", flow)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	f.mu.Lock()
	f.challenge, f.nonce, f.authTime = q.Get("code_challenge"), q.Get("nonce"), time.Now()
	f.mu.Unlock()
	return q
}

func callbackRequest() *http.Request {
	return httptest.NewRequest(http.MethodGet, "/auth/sso/okta/callback?code=abc&state=state-1", nil)
}

func TestOIDCFlow_SendsPKCEAndNonce(t *testing.T) {
	f := newFakeOIDC(t)
	mgr := newOIDCManager(t, f)

	flow, err := NewSSOFlow(false)
	if err != nil {
		t.Fatal(err)
	}
	q := f.authorize(t, mgr, flow)
	sum := sha256.Sum256([]byte(flow.CodeVerifier))
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatalf("missing or wrong PKCE challenge: %v", q)
	}
	if q.Get("nonce") == "" || q.Get("nonce") != flow.Nonce {
		t.Fatalf("nonce not sent: %v", q)
	}
	if strings.Contains(q.Encode(), flow.CodeVerifier) {
		t.Fatal("the PKCE verifier itself must never leave the server")
	}
	if q.Get("prompt") != "select_account" || q.Has("max_age") {
		t.Fatalf("plain sign-in must not force re-authentication: %v", q)
	}

	res, err := mgr.HandleCallback(context.Background(), "okta", callbackRequest(), flow)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	if res.Subject != "user-1" || res.Email != "u@example.com" || res.AuthTime == nil {
		t.Fatalf("unexpected result %+v", res)
	}
}

func TestOIDCFlow_RejectsWrongVerifier(t *testing.T) {
	f := newFakeOIDC(t)
	mgr := newOIDCManager(t, f)
	flow, _ := NewSSOFlow(false)
	f.authorize(t, mgr, flow)

	// An authorization code injected from another sign-in arrives with this
	// session's verifier, not the one its challenge was made from.
	other, _ := NewSSOFlow(false)
	other.Nonce = flow.Nonce
	if _, err := mgr.HandleCallback(context.Background(), "okta", callbackRequest(), other); err == nil {
		t.Fatal("token exchange succeeded with the wrong PKCE verifier")
	}
}

func TestOIDCFlow_RejectsNonceMismatch(t *testing.T) {
	f := newFakeOIDC(t)
	mgr := newOIDCManager(t, f)
	flow, _ := NewSSOFlow(false)
	f.authorize(t, mgr, flow)
	f.mu.Lock()
	f.nonce = "replayed-from-another-sign-in"
	f.mu.Unlock()

	if _, err := mgr.HandleCallback(context.Background(), "okta", callbackRequest(), flow); err == nil ||
		!strings.Contains(err.Error(), "nonce") {
		t.Fatalf("want nonce error, got %v", err)
	}
}

func TestOIDCFlow_ForceReauthAsksTheProviderToPromptAgain(t *testing.T) {
	f := newFakeOIDC(t)
	mgr := newOIDCManager(t, f)
	flow, _ := NewSSOFlow(true)
	q := f.authorize(t, mgr, flow)
	if q.Get("prompt") != "login" || q.Get("max_age") != "0" {
		t.Fatalf("re-authentication not forced: %v", q)
	}
}
