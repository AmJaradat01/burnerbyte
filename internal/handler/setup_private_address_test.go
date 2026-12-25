package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// The wizard's connection tests answer anyone before setup completes, so they
// refuse private addresses. The refusal carries code "private_address". For
// the mail relay the message says the settings are still saved, so the
// wizard can show it as "not tested"; a storage provider is only ever saved
// after a passing test, so its message points at the bundled storage and
// security.storage_allowed_cidrs instead.
func TestIntegration_SetupConnectionTests_PrivateAddressIsNotTested(t *testing.T) {
	pool := handlerTestPool(t)
	// Reopening setup is global, as for the other setup tests; the owner
	// it restores afterwards is guarded by ownertest's lock.
	sweeplock.Shared(t, pool)
	reopenSetup(t, pool)
	h := newSetupTestHandler(t, pool)

	cases := []struct {
		name    string
		handler http.HandlerFunc
		body    map[string]any
		msg     string
	}{
		{"smtp", h.TestSMTP, map[string]any{"host": "127.0.0.1", "port": 25}, privateAddressMessage},
		{"storage", h.TestStorage, map[string]any{"endpoint": "127.0.0.1:9000", "bucket": "burnerbyte", "access_key": "a", "secret_key": "s"}, storagePrivateAddressMessage},
		{"storage hostname", h.TestStorage, map[string]any{"endpoint": "localhost:9000", "bucket": "burnerbyte", "access_key": "a", "secret_key": "s"}, storagePrivateAddressMessage},
		{"s3 metadata endpoint", h.TestStorage, map[string]any{"kind": "s3", "config": map[string]any{
			"endpoint": "http://169.254.169.254", "region": "us-east-1", "bucket": "burnerbyte", "access_key_id": "a"},
			"secret": map[string]any{"secret_access_key": "s"}}, storagePrivateAddressMessage},
		{"gcs loopback emulator", h.TestStorage, map[string]any{"kind": "gcs", "config": map[string]any{
			"endpoint": "http://127.0.0.1:4443", "bucket": "burnerbyte", "auth_mode": "none"}}, storagePrivateAddressMessage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.body)
			rec := httptest.NewRecorder()
			tc.handler(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (%s)", rec.Code, rec.Body.String())
			}
			var resp struct {
				Code  string `json:"code"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if resp.Code != "private_address" {
				t.Errorf("code = %q, want private_address", resp.Code)
			}
			if resp.Error != tc.msg {
				t.Errorf("error = %q", resp.Error)
			}
		})
	}
}
