package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

func queryTimeoutPool(t *testing.T, opts database.PoolOptions) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := database.NewPool(context.Background(), dsn, opts)
	if err != nil {
		t.Skipf("integration test DB unavailable: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// sleepHandler runs pg_sleep(seconds) through db and answers as the API's
// handlers do: a 500 when the statement fails.
func sleepHandler(db *database.Router, seconds float64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := db.Exec(r.Context(), `SELECT pg_sleep($1)`, seconds); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"failed","code":"internal_error"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
}

func checkQueryTimeout(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d (%s), want 503", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("headers %v, want a Retry-After and a JSON body", rec.Header())
	}
	var body QueryTimeoutError
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	if body.Code != QueryTimeoutCode || body.Error == "" {
		t.Fatalf("body %+v, want code %s", body, QueryTimeoutCode)
	}
}

// A request whose statement runs past the pool's statement_timeout answers
// 503 query_timeout, not the handler's 500; one that fails otherwise keeps
// its 500.
func TestIntegration_QueryTimeoutAnswers503(t *testing.T) {
	main := queryTimeoutPool(t, database.PoolOptions{Name: "main", MaxConns: 2, StatementTimeout: time.Second})
	db := database.NewRouter(main, nil)

	rec := httptest.NewRecorder()
	QueryTimeouts(sleepHandler(db, 3)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/x", nil))
	checkQueryTimeout(t, rec)

	rec = httptest.NewRecorder()
	QueryTimeouts(sleepHandler(db, 0)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/x", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("fast request: %d", rec.Code)
	}

	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := db.Exec(r.Context(), `SELECT 1/0`); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	rec = httptest.NewRecorder()
	QueryTimeouts(failing).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/x", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("a failure that is not a timeout answered %d, want 500", rec.Code)
	}
}

// A report runs on the reports pool within its own deadline: it may run
// longer than the main pool's statement timeout, it answers 503 when it
// outlasts its deadline, and while the reports pool is taken, a report waits
// at most its deadline and other requests are answered at once.
func TestIntegration_ReportsDeadlineAndPool(t *testing.T) {
	main := queryTimeoutPool(t, database.PoolOptions{Name: "main", MaxConns: 2, StatementTimeout: time.Second})
	reports := queryTimeoutPool(t, database.PoolOptions{Name: "reports", MaxConns: 1, StatementTimeout: 5 * time.Second})
	db := database.NewRouter(main, reports)
	report := func(seconds float64, deadline time.Duration) http.Handler {
		return QueryTimeouts(Reports(deadline, time.Second)(sleepHandler(db, seconds)))
	}

	// Longer than the main pool allows, within the report's deadline.
	rec := httptest.NewRecorder()
	report(1.5, 4*time.Second).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/report", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("a 1.5s report under a 4s deadline: %d %s", rec.Code, rec.Body.String())
	}
	// Past its deadline.
	start := time.Now()
	rec = httptest.NewRecorder()
	report(3, 300*time.Millisecond).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/report", nil))
	checkQueryTimeout(t, rec)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the report was cancelled after %v, want about 300ms", took)
	}

	// The reports pool's only connection is taken by a long report.
	busy := make(chan *httptest.ResponseRecorder)
	go func() {
		rec := httptest.NewRecorder()
		report(1.2, 3*time.Second).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/report", nil))
		busy <- rec
	}()
	deadline := time.Now().Add(2 * time.Second)
	for reports.Stat().AcquiredConns() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// Ordinary requests are answered at once.
	for i := 0; i < 5; i++ {
		start := time.Now()
		rec := httptest.NewRecorder()
		QueryTimeouts(sleepHandler(db, 0)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/signin", nil))
		if rec.Code != http.StatusOK || time.Since(start) > 300*time.Millisecond {
			t.Fatalf("an ordinary request while the reports pool is busy: %d after %v", rec.Code, time.Since(start))
		}
	}
	// Another report waits for a reports connection only until its deadline.
	rec = httptest.NewRecorder()
	report(0, 300*time.Millisecond).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/report", nil))
	checkQueryTimeout(t, rec)
	if first := <-busy; first.Code != http.StatusOK {
		t.Fatalf("the long report: %d %s", first.Code, first.Body.String())
	}
}
