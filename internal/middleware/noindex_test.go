package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestNoIndex(t *testing.T) {
	r := chi.NewRouter()
	r.Use(NoIndex)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/docs", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html></html>")) })
		r.Get("/attachments/{id}/download", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("file"))
		})
		r.Post("/auth/login", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		})
	})

	cases := []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/healthz", http.StatusOK},
		{http.MethodGet, "/api/v1/docs", http.StatusOK},
		{http.MethodGet, "/api/v1/attachments/a1/download?sig=x", http.StatusOK},
		{http.MethodPost, "/api/v1/auth/login", http.StatusUnauthorized},
		// The router's own answers carry it too.
		{http.MethodGet, "/nowhere", http.StatusNotFound},
		{http.MethodDelete, "/healthz", http.StatusMethodNotAllowed},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.status {
			t.Errorf("%s %s: status %d, want %d", c.method, c.path, rec.Code, c.status)
		}
		if got := rec.Header().Get("X-Robots-Tag"); got != NoIndexValue {
			t.Errorf("%s %s: X-Robots-Tag = %q, want %q", c.method, c.path, got, NoIndexValue)
		}
	}
}
