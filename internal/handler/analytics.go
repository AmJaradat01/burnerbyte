package handler

import (
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
)

type AnalyticsHandler struct {
	svc         *service.AnalyticsService
	defaultDays int
	// retention returns the configured retention window of the activity
	// rollups (0 = kept forever); custom ranges must lie inside it.
	retention func() time.Duration
	now       func() time.Time
}

// NewAnalyticsHandler builds the analytics handlers. retention may be nil
// (no retention limit).
func NewAnalyticsHandler(svc *service.AnalyticsService, defaultDays int, retention func() time.Duration) *AnalyticsHandler {
	if defaultDays <= 0 {
		defaultDays = 30
	}
	if retention == nil {
		retention = func() time.Duration { return 0 }
	}
	return &AnalyticsHandler{svc: svc, defaultDays: defaultDays, retention: retention, now: time.Now}
}

func (h *AnalyticsHandler) OrgAnalytics(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.analytics.view") {
		return
	}
	stats, err := h.svc.GetOrgAnalytics(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (h *AnalyticsHandler) OrgEmailsPerDay(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.analytics.view") {
		return
	}
	days := h.defaultDays
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v > 0 && v <= 365 {
		days = v
	}
	data, err := h.svc.GetOrgEmailsPerDay(r.Context(), orgID, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (h *AnalyticsHandler) OrgInsights(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.analytics.view") {
		return
	}
	days := h.defaultDays
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v > 0 && v <= 365 {
		days = v
	}
	inboxes, err := h.svc.GetOrgInboxesPerDay(r.Context(), orgID, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	peaks, err := h.svc.GetOrgPeakHours(r.Context(), orgID, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	breakdown, err := h.svc.GetOrgDomainBreakdown(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	storagePerDay, err := h.svc.GetOrgStoragePerDay(r.Context(), orgID, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"inboxes_per_day":  inboxes,
		"peak_hours":       peaks,
		"domain_breakdown": breakdown,
		"storage_per_day":  storagePerDay,
	})
}

func (h *AnalyticsHandler) OrgDomainTimeSeries(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return
	}
	if checkOrgPermission(w, r, orgID, "org.analytics.view") {
		return
	}
	domainName := r.URL.Query().Get("domain")
	if domainName == "" {
		writeError(w, http.StatusBadRequest, "domain query parameter required")
		return
	}
	exists, err := h.svc.OrgHasDomain(r.Context(), orgID, domainName)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	if !exists {
		writeJSON(w, http.StatusOK, map[string]any{"data": []any{}, "domain": domainName})
		return
	}
	days := h.defaultDays
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v > 0 && v <= 365 {
		days = v
	}
	data, err := h.svc.GetOrgDomainTimeSeries(r.Context(), orgID, domainName, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "domain": domainName})
}

func (h *AnalyticsHandler) TeamAnalytics(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.analytics.view") {
		return
	}
	stats, err := h.svc.GetTeamAnalytics(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (h *AnalyticsHandler) TeamEmailsPerDay(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.analytics.view") {
		return
	}
	days := h.defaultDays
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v > 0 && v <= 365 {
		days = v
	}
	data, err := h.svc.GetTeamEmailsPerDay(r.Context(), teamID, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (h *AnalyticsHandler) TeamInsights(w http.ResponseWriter, r *http.Request) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id")
		return
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.analytics.view") {
		return
	}
	days := h.defaultDays
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v > 0 && v <= 365 {
		days = v
	}
	inboxes, err := h.svc.GetTeamInboxesPerDay(r.Context(), teamID, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	storage, err := h.svc.GetTeamStoragePerDay(r.Context(), teamID, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"inboxes_per_day": inboxes,
		"storage_per_day": storage,
	})
}

// parseActivityRange reads range, from, to and tz from the query string and
// resolves them at the handler's clock. It writes a 400 and returns false on
// a request the range view cannot serve.
func (h *AnalyticsHandler) parseActivityRange(w http.ResponseWriter, r *http.Request) (service.ResolvedRange, bool) {
	q := r.URL.Query()
	rr, err := service.ResolveRange(service.RangeQuery{
		Preset: q.Get("range"),
		From:   q.Get("from"),
		To:     q.Get("to"),
		TZ:     q.Get("tz"),
	}, h.now().Truncate(time.Second), service.EffectiveActivityRetention(h.retention()))
	if err != nil {
		if re, ok := service.IsRangeError(err); ok {
			writeError(w, http.StatusBadRequest, re.Msg)
			return service.ResolvedRange{}, false
		}
		writeError(w, http.StatusInternalServerError, "failed")
		return service.ResolvedRange{}, false
	}
	return rr, true
}

// activityRange loads the range view and writes the error response itself
// when it fails.
func (h *AnalyticsHandler) activityRange(w http.ResponseWriter, r *http.Request, owner postgres.ActivityOwner, id uuid.UUID, rr service.ResolvedRange) (*domain.ActivityRange, bool) {
	out, err := h.svc.ActivityRange(r.Context(), owner, id, rr)
	if err != nil {
		if errors.Is(err, service.ErrUnknownTimeZone) {
			writeError(w, http.StatusBadRequest, "unknown time zone \""+rr.TZ+"\"")
			return nil, false
		}
		slog.Error("analytics range failed", "error", err)
		writeError(w, http.StatusInternalServerError, "failed")
		return nil, false
	}
	return out, true
}

// OrgRange is GET /orgs/{orgId}/analytics/range: the org's metrics for a
// date range bucketed in the caller's time zone, compared with the previous
// period of the same length.
func (h *AnalyticsHandler) OrgRange(w http.ResponseWriter, r *http.Request) {
	orgID, ok := h.orgScope(w, r)
	if !ok {
		return
	}
	rr, ok := h.parseActivityRange(w, r)
	if !ok {
		return
	}
	if out, ok := h.activityRange(w, r, postgres.ActivityOrg, orgID, rr); ok {
		writeJSON(w, http.StatusOK, out)
	}
}

// TeamRange is GET /orgs/{orgId}/teams/{teamId}/analytics/range.
func (h *AnalyticsHandler) TeamRange(w http.ResponseWriter, r *http.Request) {
	teamID, ok := h.teamScope(w, r)
	if !ok {
		return
	}
	rr, ok := h.parseActivityRange(w, r)
	if !ok {
		return
	}
	if out, ok := h.activityRange(w, r, postgres.ActivityTeam, teamID, rr); ok {
		writeJSON(w, http.StatusOK, out)
	}
}

// OrgRangeExport is GET /orgs/{orgId}/analytics/range/export: the series of
// the range view as CSV, one row per bucket next to the matching bucket of
// the previous period. It takes the same parameters and permission as the
// view, whose figures it carries.
func (h *AnalyticsHandler) OrgRangeExport(w http.ResponseWriter, r *http.Request) {
	orgID, ok := h.orgScope(w, r)
	if !ok {
		return
	}
	h.exportRange(w, r, postgres.ActivityOrg, orgID)
}

// TeamRangeExport is GET /orgs/{orgId}/teams/{teamId}/analytics/range/export.
func (h *AnalyticsHandler) TeamRangeExport(w http.ResponseWriter, r *http.Request) {
	teamID, ok := h.teamScope(w, r)
	if !ok {
		return
	}
	h.exportRange(w, r, postgres.ActivityTeam, teamID)
}

func (h *AnalyticsHandler) orgScope(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return uuid.Nil, false
	}
	if checkOrgPermission(w, r, orgID, "org.analytics.view") {
		return uuid.Nil, false
	}
	return orgID, true
}

func (h *AnalyticsHandler) teamScope(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid org id")
		return uuid.Nil, false
	}
	teamID, err := uuid.Parse(chi.URLParam(r, "teamId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id")
		return uuid.Nil, false
	}
	if checkTeamPermission(w, r, orgID, teamID, "team.analytics.view") {
		return uuid.Nil, false
	}
	return teamID, true
}

func (h *AnalyticsHandler) exportRange(w http.ResponseWriter, r *http.Request, owner postgres.ActivityOwner, id uuid.UUID) {
	if f := r.URL.Query().Get("format"); f != "" && f != "csv" {
		writeError(w, http.StatusBadRequest, "format must be csv")
		return
	}
	rr, ok := h.parseActivityRange(w, r)
	if !ok {
		return
	}
	out, ok := h.activityRange(w, r, owner, id, rr)
	if !ok {
		return
	}

	filename := fmt.Sprintf("analytics_%s_%s_%s.csv", out.Scope,
		out.Range.From.Format("20060102"), out.Range.To.Add(-time.Nanosecond).Format("20060102"))
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)

	cw := csv.NewWriter(w)
	write := func(fields ...string) bool {
		if err := cw.Write(csvRow(fields...)); err != nil {
			slog.Warn("analytics export: writing CSV failed", "error", err)
			return false
		}
		return true
	}
	if !write("bucket_start", "emails_received", "inboxes_created", "storage_bytes",
		"previous_bucket_start", "previous_emails_received", "previous_inboxes_created", "previous_storage_bytes") {
		return
	}
	n := len(out.Series)
	if len(out.PreviousSeries) > n {
		n = len(out.PreviousSeries)
	}
	itoa := func(v int64) string { return strconv.FormatInt(v, 10) }
	for i := 0; i < n; i++ {
		row := make([]string, 8)
		if i < len(out.Series) {
			p := out.Series[i]
			row[0], row[1], row[2], row[3] = p.Start.Format(time.RFC3339), itoa(p.EmailsReceived), itoa(p.InboxesCreated), itoa(p.StorageBytes)
		}
		if i < len(out.PreviousSeries) {
			p := out.PreviousSeries[i]
			row[4], row[5], row[6], row[7] = p.Start.Format(time.RFC3339), itoa(p.EmailsReceived), itoa(p.InboxesCreated), itoa(p.StorageBytes)
		}
		if !write(row...) {
			return
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		slog.Warn("analytics export: writing CSV failed", "error", err)
	}
}
