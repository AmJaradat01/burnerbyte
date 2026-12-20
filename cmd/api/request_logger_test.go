package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The request log must never contain bearer secrets from the path or query.
func TestRequestLoggerRedactsSecrets(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	h := requestLogger(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	for _, target := range []string{
		"/api/v1/auth/verify-email/SECRETVERIFY",
		"/api/v1/invites/SECRETINVITE/accept",
		"/api/v1/auth/sso/okta/callback?code=SECRETCODE&state=SECRETSTATE",
		"/api/v1/ws/inboxes/1?ticket=SECRETTICKET",
		"/api/v1/auth/login/pending-sessions?token=SECRETPENDING",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}
	if strings.Contains(buf.String(), "SECRET") {
		t.Fatalf("request log leaked a secret:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "/api/v1/auth/sso/okta/callback") {
		t.Fatal("non-secret path should still be logged")
	}
}
