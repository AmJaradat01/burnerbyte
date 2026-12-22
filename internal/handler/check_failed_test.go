package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

var errCheckTimedOut = fmt.Errorf("%w: get membership: %w", rbac.ErrCheckFailed, context.DeadlineExceeded)

// A check that could not be completed is answered 500, without its cause;
// denials keep their 403 and their reason.
func TestWriteCheckError(t *testing.T) {
	rec := httptest.NewRecorder()
	writeCheckError(rec, errCheckTimedOut)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "deadline") {
		t.Fatalf("failed check: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writeCheckError(rec, rbac.ErrInsufficientTeam)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), rbac.ErrInsufficientTeam.Error()) {
		t.Fatalf("denial: %d %s", rec.Code, rec.Body.String())
	}

	// The service layer passes the same error through; writeServiceError
	// must not echo it as a 400 validation message.
	rec = httptest.NewRecorder()
	writeServiceError(rec, errCheckTimedOut)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("writeServiceError: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writeServiceError(rec, service.ErrTeamPermission)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("writeServiceError on a denial: %d", rec.Code)
	}
}

type stubInboxGetter struct{ err error }

func (s stubInboxGetter) AuthorizeInboxStream(context.Context, uuid.UUID, uuid.UUID) (*domain.Inbox, error) {
	return nil, s.err
}

// The inbox stream's upgrade keeps 403 and 404 for denials, and no longer
// turns a failed check into "inbox not found".
func TestInboxWSUpgradeStatus(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want int
	}{
		"role lost":      {service.ErrTeamPermission, http.StatusForbidden},
		"inbox gone":     {fmt.Errorf("lookup: %w", postgres.ErrNotFound), http.StatusNotFound},
		"check failed":   {errCheckTimedOut, http.StatusInternalServerError},
		"database error": {errors.New("conn closed"), http.StatusInternalServerError},
	} {
		h := NewWSHandler(nil, stubInboxGetter{c.err}, nil, nil)
		req := httptest.NewRequest(http.MethodGet, "/ws/inboxes/x", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("inboxId", uuid.NewString())
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
		ctx = context.WithValue(ctx, auth.UserContextKey, &auth.UserContext{UserID: uuid.New()})
		rec := httptest.NewRecorder()
		h.InboxWS(rec, req.WithContext(ctx))
		if rec.Code != c.want {
			t.Errorf("%s: status %d, want %d", name, rec.Code, c.want)
		}
		if c.want == http.StatusInternalServerError && strings.Contains(rec.Body.String(), "deadline") {
			t.Errorf("%s: cause leaked: %s", name, rec.Body.String())
		}
	}
}
