package handler

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

var errGaveUp = fmt.Errorf("the data being changed kept changing while the operation ran; try again: %w", service.ErrConcurrentChanges)

// An operation that gave up because concurrent requests kept changing its
// data answers 409 with code concurrent_changes, not the 400 a plain error
// fell through to, nor a 500.
func TestConcurrentChangesIs409(t *testing.T) {
	rec := httptest.NewRecorder()
	writeServiceError(rec, errGaveUp)
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["code"] != "concurrent_changes" {
		t.Fatalf("writeServiceError: %d %s", rec.Code, rec.Body.String())
	}

	installCapture(t)
	installOwnerRBAC(t)
	uc := &auth.UserContext{UserID: uuid.New(), AuthMethod: auth.AuthMethodJWT, SessionID: uuid.New()}
	for name, c := range map[string]struct {
		err  error
		want int
	}{
		"gave up":   {errGaveUp, http.StatusConflict},
		"not found": {fmt.Errorf("lookup: %w", postgres.ErrNotFound), http.StatusNotFound},
		"other":     {errors.New("conn reset"), http.StatusInternalServerError},
	} {
		h := &OrgHandler{deleter: &stubOrgDeleter{err: c.err}, identity: &stubIdentity{password: "pw"}, reauthWindow: 5 * time.Minute}
		rec := httptest.NewRecorder()
		h.DeleteOrg(rec, deleteOrgReq(uuid.New(), `{"password":"pw"}`, uc))
		if rec.Code != c.want {
			t.Fatalf("DELETE /orgs/{id}, %s: status %d, want %d (%s)", name, rec.Code, c.want, rec.Body.String())
		}
		if c.want == http.StatusConflict && decodeBody(t, rec)["code"] != "concurrent_changes" {
			t.Fatalf("DELETE /orgs/{id}: body %s", rec.Body.String())
		}
	}
}
