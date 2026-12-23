package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// 40 concurrent wrong sign-ins from one IP: the attempts are counted before
// the password is checked, so exactly max_attempts are checked (401) and the
// rest are refused (423 with retry_after). user.locked is recorded once, for
// the attempt that set the lock; the refusals are failed logins.
func TestLogin_ConcurrentWrongPasswordsLockOnce(t *testing.T) {
	pool := handlerTestPool(t)
	_, h := newProtectedAuth(t, pool)
	_, email, password := registerUser(t, h)
	cap := installCapture(t)

	const n = 40
	codes := make([]int, n)
	bodies := make([]map[string]any, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body, _ := json.Marshal(map[string]any{"email": email, "password": "wrong-password"})
			req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(body))
			req.RemoteAddr = "198.51.100.20:4000"
			rec := httptest.NewRecorder()
			<-start
			h.Login(rec, req)
			codes[i] = rec.Code
			_ = json.Unmarshal(rec.Body.Bytes(), &bodies[i])
		}(i)
	}
	close(start)
	wg.Wait()

	var unauthorized, locked int
	for i, c := range codes {
		switch c {
		case http.StatusUnauthorized:
			unauthorized++
		case http.StatusLocked:
			locked++
			if bodies[i]["code"] != "locked" || bodies[i]["retry_after"] == nil {
				t.Fatalf("423 body %v", bodies[i])
			}
		default:
			t.Fatalf("status %d", c)
		}
	}
	if unauthorized != protectionMaxAttempts || locked != n-protectionMaxAttempts {
		t.Fatalf("%d checked (401), %d refused (423); want %d and %d", unauthorized, locked, protectionMaxAttempts, n-protectionMaxAttempts)
	}
	if got := cap.count("user.locked"); got != 1 {
		t.Fatalf("%d user.locked audit entries, want 1", got)
	}
	if got := cap.count("user.login_failed"); got != n {
		t.Fatalf("%d user.login_failed audit entries, want %d", got, n)
	}

	// The right password from another IP still signs in, and clears that
	// IP's counter as before.
	body, _ := json.Marshal(map[string]any{"email": email, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(body))
	req.RemoteAddr = fmt.Sprintf("198.51.100.%d:4000", 21)
	rec := httptest.NewRecorder()
	h.Login(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("right password from another IP: %d %s", rec.Code, rec.Body.String())
	}
}
