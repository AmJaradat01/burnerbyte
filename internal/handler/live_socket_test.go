package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
)

// One origin rule for every socket, compared case-insensitively.
func TestOriginChecker_SharedAndCaseInsensitive(t *testing.T) {
	check := originChecker([]string{"https://App.example.com"})
	for origin, want := range map[string]bool{
		"":                             true,
		"https://app.example.com":      true,
		"HTTPS://APP.EXAMPLE.COM":      true,
		"http://app.example.com":       false,
		"https://app.example.com:8443": false,
		"https://evil.example.com":     false,
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if got := check(r); got != want {
			t.Errorf("origin %q: got %v, want %v", origin, got, want)
		}
	}
	// The socket handlers build their upgrader from it.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Origin", "https://app.example.com")
	if u := newSocketUpgrader([]string{"https://App.example.com"}); !u.CheckOrigin(r) {
		t.Error("upgrader does not use the shared origin check")
	}
}

// fakeRevalidator answers with whatever the test sets.
type fakeRevalidator struct {
	mu    sync.Mutex
	err   error
	admin bool
	calls int
}

func (f *fakeRevalidator) set(err error, admin bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err, f.admin = err, admin
}

func (f *fakeRevalidator) Revalidate(_ context.Context, uc *auth.UserContext) (*auth.UserContext, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, time.Time{}, f.err
	}
	fresh := *uc
	fresh.IsSystemAdmin = f.admin
	return &fresh, time.Time{}, nil
}

func dialWS(t *testing.T, srv *httptest.Server, path string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+path, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// expectClose reads until the server closes the socket and returns the code.
func expectClose(t *testing.T, conn *websocket.Conn, within time.Duration) int {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(within))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		var ce *websocket.CloseError
		if errors.As(err, &ce) {
			return ce.Code
		}
		t.Fatalf("socket not closed with a close frame: %v", err)
		return 0
	}
}

func withUser(uc *auth.UserContext, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h(w, r.WithContext(context.WithValue(r.Context(), auth.UserContextKey, uc)))
	}
}

func TestLiveSocketGuard_ClosesOnAnnouncedRevocation(t *testing.T) {
	rv := &fakeRevalidator{}
	reg := realtime.NewAccessRegistry()
	guard := NewLiveSocketGuard(rv, reg, time.Hour) // only the push can close it
	uc := &auth.UserContext{UserID: uuid.New(), TokenFamily: uuid.New(), AuthMethod: auth.AuthMethodWSTicket}
	h := NewNotifWSHandler(realtime.NewNotifHub(), []string{"*"}, guard)
	srv := httptest.NewServer(withUser(uc, h.NotificationsWS))
	t.Cleanup(srv.Close)

	conn := dialWS(t, srv, "/")
	waitFor(t, func() bool { return reg.Len() == 1 })

	// An unrelated change re-validates nothing.
	reg.Notify(auth.AccessChange{UserID: uuid.New()})
	rv.set(&auth.RevokedError{Reason: "session revoked"}, false)
	reg.Notify(auth.AccessChange{Family: uc.TokenFamily})
	if code := expectClose(t, conn, 5*time.Second); code != closeAuthRevoked {
		t.Fatalf("close code %d, want %d", code, closeAuthRevoked)
	}
	waitFor(t, func() bool { return reg.Len() == 0 })
}

func TestLiveSocketGuard_PeriodicCheckClosesWithoutAnnouncement(t *testing.T) {
	rv := &fakeRevalidator{admin: true}
	guard := NewLiveSocketGuard(rv, nil, 50*time.Millisecond)
	uc := &auth.UserContext{UserID: uuid.New(), IsSystemAdmin: true, AuthMethod: auth.AuthMethodWSTicket}
	h := NewAdminWSHandler(realtime.NewAdminHub(), []string{"*"}, guard)
	srv := httptest.NewServer(withUser(uc, h.AdminStatsWS))
	t.Cleanup(srv.Close)

	conn := dialWS(t, srv, "/")
	time.Sleep(200 * time.Millisecond) // several checks pass while still an admin
	rv.set(nil, false)                 // demoted
	if code := expectClose(t, conn, 5*time.Second); code != closeForbidden {
		t.Fatalf("close code %d, want %d", code, closeForbidden)
	}
}

// A check that cannot complete keeps the socket open for a while, then
// closes it with 1013 rather than trusting it indefinitely.
func TestLiveSocketGuard_UnverifiableSocketIsEventuallyClosed(t *testing.T) {
	rv := &fakeRevalidator{}
	rv.set(errors.New("database unreachable"), false)
	guard := NewLiveSocketGuard(rv, nil, 40*time.Millisecond)
	uc := &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodWSTicket}
	h := NewNotifWSHandler(realtime.NewNotifHub(), []string{"*"}, guard)
	srv := httptest.NewServer(withUser(uc, h.NotificationsWS))
	t.Cleanup(srv.Close)

	conn := dialWS(t, srv, "/")
	start := time.Now()
	if code := expectClose(t, conn, 5*time.Second); code != websocket.CloseTryAgainLater {
		t.Fatalf("close code %d, want %d", code, websocket.CloseTryAgainLater)
	}
	if time.Since(start) < 100*time.Millisecond {
		t.Fatal("closed before the grace period")
	}
}

func TestInboxStreamVerdict(t *testing.T) {
	now := time.Now()
	live := &domain.Inbox{IsActive: true, ExpiresAt: now.Add(time.Hour)}
	cases := []struct {
		name  string
		inbox *domain.Inbox
		err   error
		code  int
	}{
		{"still allowed", live, nil, 0},
		{"role lost", nil, errors.New("forbidden: your team role does not allow this action"), closeForbidden},
		{"deleted or out of reach", nil, postgres.ErrNotFound, closeNotFound},
		{"expired", &domain.Inbox{IsActive: true, ExpiresAt: now.Add(-time.Second)}, nil, closeGone},
		{"deactivated", &domain.Inbox{IsActive: false, ExpiresAt: now.Add(time.Hour)}, nil, closeGone},
	}
	for _, c := range cases {
		v, err := inboxStreamVerdict(c.inbox, c.err, now)
		if err != nil {
			t.Fatalf("%s: unexpected error %v", c.name, err)
		}
		if (v == nil) != (c.code == 0) || (v != nil && v.code != c.code) {
			t.Errorf("%s: verdict %+v, want code %d", c.name, v, c.code)
		}
	}
	if _, err := inboxStreamVerdict(nil, errors.New("connection refused"), now); err == nil {
		t.Error("an unexpected error must be reported as undecided, not as a close")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
