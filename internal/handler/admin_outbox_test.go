package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/redistest"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// outboxServer mounts the outbox admin routes as the API does, behind
// RequireSystemAdmin, for a caller who is or is not a system admin.
func outboxServer(t *testing.T, pool *pgxpool.Pool, admin bool) http.Handler {
	t.Helper()
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			uc := &auth.UserContext{UserID: uuid.New(), IsSystemAdmin: admin, AuthMethod: auth.AuthMethodJWT}
			next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, uc)))
		})
	})
	NewOutboxHandler(postgres.NewOutboxRepo(pool)).Routes(r.With(auth.RequireSystemAdmin))
	return r
}

func outboxCall(t *testing.T, h http.Handler, method, path string, out any) int {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if out != nil && w.Code < 300 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: decode %s: %v", method, path, w.Body.String(), err)
		}
	}
	return w.Code
}

func insertOutboxRow(t *testing.T, pool *pgxpool.Pool, status string, orgID *uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	now := time.Now()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO event_outbox (id, event, aggregate_id, org_id, payload, pending, status, attempts, next_attempt_at, last_error, created_at)
		 VALUES ($1, 'email.received', $2, $3, '{}'::jsonb, '{webhook,realtime}', $4, 12, $5, 'redis: connection refused', $5)`,
		id, uuid.New(), orgID, status, now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM event_outbox WHERE id = $1`, id) })
	return id
}

func TestIntegration_AdminOutbox(t *testing.T) {
	pool := handlerTestPool(t)
	// Counts and the dead list cover every row; keep other tests' sweeps
	// and claims away while this one counts.
	sweeplock.Exclusive(t, pool)
	captured := installCapture(t)
	ctx := context.Background()

	orgID := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO organizations (id, name, slug, settings) VALUES ($1, 'Outbox Org', $2, '{}'::jsonb)`,
		orgID, "outbox-"+orgID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, orgID) })
	dead := insertOutboxRow(t, pool, postgres.OutboxDead, &orgID)
	dead2 := insertOutboxRow(t, pool, postgres.OutboxDead, nil)
	pending := insertOutboxRow(t, pool, postgres.OutboxPending, &orgID)

	srv := outboxServer(t, pool, true)

	// Not a system admin: every route is refused.
	other := outboxServer(t, pool, false)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/admin/outbox"},
		{http.MethodGet, "/admin/outbox/dead"},
		{http.MethodPost, "/admin/outbox/" + dead.String() + "/retry"},
		{http.MethodDelete, "/admin/outbox/" + dead.String()},
	} {
		if code := outboxCall(t, other, c.method, c.path, nil); code != http.StatusForbidden {
			t.Fatalf("%s %s as a non-admin: %d, want 403", c.method, c.path, code)
		}
	}

	var counts postgres.OutboxCounts
	if code := outboxCall(t, srv, http.MethodGet, "/admin/outbox", &counts); code != http.StatusOK {
		t.Fatalf("summary: %d", code)
	}
	if counts.Dead < 2 || counts.Pending < 1 || counts.Overdue < 1 {
		t.Fatalf("counts %+v: want the two dead rows and the overdue pending one", counts)
	}

	// The health view carries the same counts.
	health := &AdminHandler{pool: pool, rdb: redistest.Client(t)}
	w := httptest.NewRecorder()
	health.Health(w, httptest.NewRequest(http.MethodGet, "/admin/health", nil))
	var hv struct {
		EventOutbox *postgres.OutboxCounts `json:"event_outbox"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &hv); err != nil || hv.EventOutbox == nil || hv.EventOutbox.Dead < 2 {
		t.Fatalf("health %d %s: %v", w.Code, w.Body.String(), err)
	}

	var list struct {
		Data []struct {
			ID        uuid.UUID `json:"id"`
			Event     string    `json:"event"`
			OrgName   *string   `json:"org_name"`
			Pending   []string  `json:"pending"`
			Attempts  int       `json:"attempts"`
			LastError *string   `json:"last_error"`
			Status    string    `json:"status"`
		} `json:"data"`
		Total   int `json:"total"`
		PerPage int `json:"per_page"`
	}
	if code := outboxCall(t, srv, http.MethodGet, "/admin/outbox/dead?per_page=100", &list); code != http.StatusOK {
		t.Fatalf("dead list: %d", code)
	}
	seen := map[uuid.UUID]bool{}
	for _, d := range list.Data {
		seen[d.ID] = true
		if d.Status != postgres.OutboxDead {
			t.Fatalf("listed a %s row", d.Status)
		}
		if d.ID == dead && (d.OrgName == nil || *d.OrgName != "Outbox Org" || len(d.Pending) != 2 || d.Attempts != 12 ||
			d.LastError == nil || *d.LastError != "redis: connection refused") {
			t.Fatalf("dead row %+v", d)
		}
	}
	if !seen[dead] || !seen[dead2] || seen[pending] || list.Total < 2 {
		t.Fatalf("dead list %+v", list)
	}

	// Bad ids, unknown ids and rows that are not dead.
	if code := outboxCall(t, srv, http.MethodPost, "/admin/outbox/nope/retry", nil); code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", code)
	}
	if code := outboxCall(t, srv, http.MethodPost, "/admin/outbox/"+uuid.NewString()+"/retry", nil); code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", code)
	}
	if code := outboxCall(t, srv, http.MethodDelete, "/admin/outbox/"+pending.String(), nil); code != http.StatusConflict {
		t.Fatalf("discard a pending row: %d", code)
	}
	if captured.count("admin.outbox_event_discarded") != 0 {
		t.Fatal("a refused discard was audited")
	}

	// Retry: pending again, due now, attempts reset; audited.
	var retried postgres.OutboxEvent
	if code := outboxCall(t, srv, http.MethodPost, "/admin/outbox/"+dead.String()+"/retry", &retried); code != http.StatusOK {
		t.Fatalf("retry: %d", code)
	}
	if retried.Status != postgres.OutboxPending || retried.Attempts != 0 || time.Since(retried.NextAttemptAt) > time.Minute {
		t.Fatalf("retried row %+v", retried)
	}
	if a := captured.find("admin.outbox_event_retried"); a == nil || a.resourceID != dead || a.meta["org_id"] != orgID.String() {
		t.Fatalf("retry audit %+v", a)
	}
	if code := outboxCall(t, srv, http.MethodPost, "/admin/outbox/"+dead.String()+"/retry", nil); code != http.StatusConflict {
		t.Fatalf("retrying a row that is pending again: %d", code)
	}

	// Discard: gone; audited with what was given up.
	if code := outboxCall(t, srv, http.MethodDelete, "/admin/outbox/"+dead2.String(), nil); code != http.StatusNoContent {
		t.Fatalf("discard: %d", code)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM event_outbox WHERE id = $1`, dead2).Scan(&n); err != nil || n != 0 {
		t.Fatalf("discarded row still stored: %d, %v", n, err)
	}
	if a := captured.find("admin.outbox_event_discarded"); a == nil || a.resourceID != dead2 || a.meta["last_error"] != "redis: connection refused" {
		t.Fatalf("discard audit %+v", a)
	}
	if code := outboxCall(t, srv, http.MethodDelete, "/admin/outbox/"+dead2.String(), nil); code != http.StatusNotFound {
		t.Fatalf("discarding twice: %d", code)
	}
}
