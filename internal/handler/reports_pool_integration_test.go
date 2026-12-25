package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

// The platform audit log is a report: with the reports pool taken, it
// answers 503 query_timeout once its deadline passes, while the same
// repository serves a request that is not a report from the main pool.
func TestIntegration_AuditReportOnExhaustedReportsPool(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	main, err := database.NewPool(ctx, dsn, database.PoolOptions{Name: "main", MaxConns: 2, StatementTimeout: 30 * time.Second})
	if err != nil {
		t.Skipf("integration test DB unavailable: %v", err)
	}
	t.Cleanup(main.Close)
	reports, err := database.NewPool(ctx, dsn, database.PoolOptions{Name: "reports", MaxConns: 1, StatementTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reports.Close)
	h := NewAuditHandler(service.NewAuditService(postgres.NewAuditRepo(database.NewRouter(main, reports))))

	asReport := middleware.QueryTimeouts(middleware.Reports(400*time.Millisecond, time.Second)(http.HandlerFunc(h.ListPlatform)))
	plain := middleware.QueryTimeouts(http.HandlerFunc(h.ListPlatform))

	// Free: the report is answered.
	rec := httptest.NewRecorder()
	asReport.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit?per_page=5", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("report with a free pool: %d %s", rec.Code, rec.Body.String())
	}

	conn, err := reports.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	start := time.Now()
	rec = httptest.NewRecorder()
	plain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit?per_page=5", nil))
	if rec.Code != http.StatusOK || time.Since(start) > 2*time.Second {
		t.Fatalf("not a report, with the reports pool taken: %d after %v", rec.Code, time.Since(start))
	}
	var page struct {
		Data       json.RawMessage `json:"data"`
		Pagination json.RawMessage `json:"pagination"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || page.Data == nil {
		t.Fatalf("not a report: body %s (%v)", rec.Body.String(), err)
	}

	rec = httptest.NewRecorder()
	asReport.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/audit?per_page=5", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("report with the pool taken: %d %s, want 503", rec.Code, rec.Body.String())
	}
	var body middleware.QueryTimeoutError
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != middleware.QueryTimeoutCode {
		t.Fatalf("body %s, want code %s", rec.Body.String(), middleware.QueryTimeoutCode)
	}
}
