package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The wizard's connection tests answer anyone before setup completes, so they
// refuse private addresses. The refusal carries code "private_address" and a
// message that says the settings are still saved, so the wizard can show it as
// "not tested" instead of as a failed connection to a correct host.
func TestIntegration_SetupConnectionTests_PrivateAddressIsNotTested(t *testing.T) {
	pool := handlerTestPool(t)
	reopenSetup(t, pool)
	h := newSetupTestHandler(t, pool)

	cases := []struct {
		name    string
		handler http.HandlerFunc
		body    map[string]any
	}{
		{"smtp", h.TestSMTP, map[string]any{"host": "127.0.0.1", "port": 25}},
		{"storage", h.TestStorage, map[string]any{"endpoint": "127.0.0.1:9000", "bucket": "burnerbyte"}},
		{"storage hostname", h.TestStorage, map[string]any{"endpoint": "localhost:9000", "bucket": "burnerbyte"}},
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
			if resp.Error != privateAddressMessage {
				t.Errorf("error = %q", resp.Error)
			}
		})
	}
}
