package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/cfgsync"
	"github.com/amjaradat01/burnerbyte/internal/config"
	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/mailer"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

var startTime = time.Now()

type AdminHandler struct {
	analyticsSvc      *service.AnalyticsService
	orgSvc            *service.OrgService
	authSvc           *service.AuthService
	sysConfig         *postgres.SystemConfigRepo
	ssoProviderRepo   *postgres.SSOProviderRepo
	domainMappingRepo *postgres.SSODomainMappingRepo
	teamRepo          *postgres.TeamRepo
	ssoMgr            *auth.SSOManager
	encryptor         *appcrypto.Encryptor
	cfg               *config.Config
	pool              *pgxpool.Pool
	rdb               *redis.Client
	storageMgr        *storage.Manager
	bucket            string
	mailer            *mailer.Mailer
}

func NewAdminHandler(analyticsSvc *service.AnalyticsService, orgSvc *service.OrgService, authSvc *service.AuthService, sysConfig *postgres.SystemConfigRepo, ssoProviderRepo *postgres.SSOProviderRepo, domainMappingRepo *postgres.SSODomainMappingRepo, teamRepo *postgres.TeamRepo, ssoMgr *auth.SSOManager, encryptor *appcrypto.Encryptor, cfg *config.Config, pool *pgxpool.Pool, rdb *redis.Client, storageMgr *storage.Manager, bucket string, ml *mailer.Mailer) *AdminHandler {
	return &AdminHandler{analyticsSvc: analyticsSvc, orgSvc: orgSvc, authSvc: authSvc, sysConfig: sysConfig, ssoProviderRepo: ssoProviderRepo, domainMappingRepo: domainMappingRepo, teamRepo: teamRepo, ssoMgr: ssoMgr, encryptor: encryptor, cfg: cfg, pool: pool, rdb: rdb, storageMgr: storageMgr, bucket: bucket, mailer: ml}
}

func (h *AdminHandler) Stats(w http.ResponseWriter, r *http.Request) {
	// Fast path: try the Redis analytics cache written by the analytics worker.
	if h.rdb != nil {
		data, err := h.rdb.Get(r.Context(), "bb:analytics:system_stats").Bytes()
		if err == nil {
			var cached domain.SystemStats
			if json.Unmarshal(data, &cached) == nil {
				writeJSON(w, http.StatusOK, cached)
				return
			}
		}
	}

	// Cache miss or error: fall back to DB query.
	stats, err := h.analyticsSvc.GetSystemStats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (h *AdminHandler) ListOrgs(w http.ResponseWriter, r *http.Request) {
	page, perPage := parsePagination(r)
	orgs, total, err := h.orgSvc.ListAll(r.Context(), page, perPage)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed")
		return
	}
	writeJSON(w, http.StatusOK, paginatedResponse(orgs, total, page, perPage))
}

func (h *AdminHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	page, perPage := parsePagination(r)
	users, total, err := h.authSvc.ListAllUsers(r.Context(), page, perPage)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list users")
		return
	}
	writeJSON(w, http.StatusOK, paginatedResponse(users, total, page, perPage))
}

func (h *AdminHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	userID, err := uuid.Parse(chi.URLParam(r, "userId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}
	// Prevent self-deletion
	if userID == uc.UserID {
		writeError(w, http.StatusBadRequest, "cannot delete your own account from admin panel")
		return
	}

	// Fetch target user before delete for audit
	targetUser, _ := h.authSvc.GetMe(r.Context(), userID)
	targetEmail := ""
	targetDisplayName := ""
	if targetUser != nil {
		targetEmail = targetUser.Email
		targetDisplayName = targetUser.DisplayName
	}

	if err := h.authSvc.DeleteUser(r.Context(), userID); err != nil {
		var blockedErr *service.AccountDeletionBlockedError
		switch {
		case writeConcurrentChanges(w, err):
		case errors.As(err, &blockedErr):
			writeDeletionBlocked(w, blockedErr)
		case errors.Is(err, postgres.ErrNotFound):
			writeError(w, http.StatusNotFound, "user not found")
		default:
			writeInternalError(w, err)
		}
		return
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.user_deleted", "user", userID, targetEmail, map[string]any{"target_user_id": userID.String(), "email": targetEmail, "display_name": targetDisplayName})
	w.WriteHeader(http.StatusNoContent)
}

func (h *AdminHandler) Health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	type svcHealth struct {
		Status  string `json:"status"`
		Latency string `json:"latency"`
	}

	services := map[string]svcHealth{}

	check := func(name string, fn func() error) {
		t0 := time.Now()
		if err := fn(); err != nil {
			services[name] = svcHealth{Status: "error: " + err.Error(), Latency: time.Since(t0).Round(time.Microsecond).String()}
		} else {
			services[name] = svcHealth{Status: "ok", Latency: time.Since(t0).Round(time.Microsecond).String()}
		}
	}

	check("postgres", func() error { return h.pool.Ping(ctx) })
	check("redis", func() error { return h.rdb.Ping(ctx).Err() })
	if h.storageMgr != nil && h.storageMgr.IsS3() {
		check("storage", func() error {
			_, err := h.storageMgr.BucketExists(ctx, h.bucket)
			return err
		})
	}

	status := http.StatusOK
	for _, v := range services {
		if v.Status != "ok" {
			status = http.StatusServiceUnavailable
			break
		}
	}
	body := map[string]any{
		"services": services,
		"uptime":   time.Since(startTime).Round(time.Second).String(),
	}
	// The event outbox's backlog. It does not change the status: dead or
	// overdue events need attention, but every service is reachable.
	if h.pool != nil {
		if counts, err := postgres.NewOutboxRepo(h.pool).Counts(ctx, time.Now()); err == nil {
			body["event_outbox"] = counts
		} else {
			slog.Error("health: count outbox events", "error", err)
		}
	}
	writeJSON(w, status, body)
}

// TestSMTP verifies the currently-configured outbound mailer by opening a
// connection (and authenticating, if credentials are set). It is system-admin
// only and, unlike the unauthenticated setup endpoint, skips the private-IP
// guard: the operator is trusted and may legitimately point the mailer at an
// internal relay. It reads the live mailer config (h.mailer.Config()), so it
// reflects runtime edits made via UpdateMailerConfig, not just the boot value.
func (h *AdminHandler) TestSMTP(w http.ResponseWriter, r *http.Request) {
	m := h.mailer.Config()
	if m.Host == "" || m.Port == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"message": "no outbound SMTP is configured",
		})
		return
	}

	elapsed, err := smtpDialTest(m.Host, m.Port, m.Username, m.Password, m.TLS)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success":       false,
			"message":       err.Error(),
			"response_time": elapsed.String(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"message":       fmt.Sprintf("Connected to %s:%d successfully", m.Host, m.Port),
		"response_time": elapsed.String(),
	})
}

// GetMailerConfig returns the current outbound mailer config with the password
// masked. has_password tells the UI whether a secret is stored so it can leave
// the field blank and only send a new one on change.
func (h *AdminHandler) GetMailerConfig(w http.ResponseWriter, r *http.Request) {
	m := h.mailer.Config()
	writeJSON(w, http.StatusOK, map[string]any{
		"host":         m.Host,
		"port":         m.Port,
		"username":     m.Username,
		"from":         m.From,
		"tls":          m.TLS,
		"has_password": m.Password != "",
	})
}

// UpdateMailerConfig persists new outbound-mailer settings and hot-reloads the
// live mailer so the change takes effect without a restart (no other process
// sends mail, so no cross-process reload is needed). An empty password is
// treated as "unchanged" and the existing secret is preserved.
func (h *AdminHandler) UpdateMailerConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"`
		From     string `json:"from"`
		TLS      bool   `json:"tls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if in.Host == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	if in.Port <= 0 || in.Port > 65535 {
		writeError(w, http.StatusBadRequest, "port must be between 1 and 65535")
		return
	}
	if _, err := mail.ParseAddress(in.From); err != nil {
		writeError(w, http.StatusBadRequest, "a valid from address is required")
		return
	}

	cur := h.mailer.Config()
	password := in.Password
	if password == "" {
		password = cur.Password // unchanged
	}
	newCfg := config.MailerConfig{
		Host:     in.Host,
		Port:     in.Port,
		Username: in.Username,
		Password: password,
		From:     in.From,
		TLS:      in.TLS,
	}
	if err := h.sysConfig.Set(r.Context(), "mailer", newCfg); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save mailer config")
		return
	}
	h.mailer.Reconfigure(newCfg)
	auditRecordEnhanced(r, uuid.Nil, "admin.mailer_config_updated", "config", uuid.Nil, "mailer",
		map[string]any{"host": newCfg.Host, "port": newCfg.Port, "tls": newCfg.TLS})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// currentStorageConfig returns the persisted storage config, falling back to the
// boot-time (env/config-file) value when no row has been saved.
func (h *AdminHandler) currentStorageConfig(ctx context.Context) config.MinIOConfig {
	var sc config.MinIOConfig
	if err := h.sysConfig.Get(ctx, "storage", &sc); err != nil {
		return h.cfg.MinIO
	}
	return sc
}

// TestStorage verifies connectivity to the live object storage by checking the
// configured bucket exists. System-admin only.
func (h *AdminHandler) TestStorage(w http.ResponseWriter, r *http.Request) {
	if h.storageMgr == nil || !h.storageMgr.IsS3() {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": false,
			"message": "object storage is not configured (using local filesystem)",
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	start := time.Now()
	exists, err := h.storageMgr.BucketExists(ctx, h.bucket)
	elapsed := time.Since(start)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": err.Error(), "response_time": elapsed.String()})
		return
	}
	if !exists {
		writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": fmt.Sprintf("connected, but bucket %q does not exist", h.bucket), "response_time": elapsed.String()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": fmt.Sprintf("Connected; bucket %q is reachable", h.bucket), "response_time": elapsed.String()})
}

// GetStorageConfig returns the current object-storage settings with the secret
// key masked. The bucket is read-only at runtime (changing it would strand
// existing attachments), so the editor shows it but does not send changes.
func (h *AdminHandler) GetStorageConfig(w http.ResponseWriter, r *http.Request) {
	sc := h.currentStorageConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"endpoint":       sc.Endpoint,
		"access_key":     sc.AccessKey,
		"bucket":         sc.Bucket,
		"use_ssl":        sc.UseSSL,
		"has_secret_key": sc.SecretKey != "",
	})
}

// UpdateStorageConfig persists new object-storage settings and broadcasts a
// reload so every process (api + smtpd) rebuilds its storage client live. The
// new config is verified (connect + bucket) before it is saved, so bad
// credentials are rejected without disturbing the running backend. The bucket is
// preserved from the current config; an empty secret key keeps the stored one.
func (h *AdminHandler) UpdateStorageConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint  string `json:"endpoint"`
		AccessKey string `json:"access_key"`
		SecretKey string `json:"secret_key"`
		UseSSL    bool   `json:"use_ssl"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if in.Endpoint == "" {
		writeError(w, http.StatusBadRequest, "endpoint is required")
		return
	}
	if in.AccessKey == "" {
		writeError(w, http.StatusBadRequest, "access key is required")
		return
	}

	cur := h.currentStorageConfig(r.Context())
	if cur.Bucket == "" {
		writeError(w, http.StatusBadRequest, "no bucket configured; set BB_MINIO_BUCKET and restart before editing storage here")
		return
	}
	secret := in.SecretKey
	if secret == "" {
		secret = cur.SecretKey // unchanged
	}
	newCfg := config.MinIOConfig{
		Endpoint:  in.Endpoint,
		AccessKey: in.AccessKey,
		SecretKey: secret,
		Bucket:    cur.Bucket, // immutable at runtime
		UseSSL:    in.UseSSL,
	}

	// Verify before persisting: NewS3 connects and ensures the bucket. On
	// failure nothing is saved and the running backend is untouched.
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if _, err := storage.NewS3(ctx, newCfg); err != nil {
		writeError(w, http.StatusBadRequest, "could not connect to storage: "+err.Error())
		return
	}
	if err := h.sysConfig.Set(r.Context(), "storage", newCfg); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save storage config")
		return
	}
	// Broadcast: every process (including this one) reloads its storage client.
	if err := cfgsync.Publish(r.Context(), h.rdb, "storage"); err != nil {
		slog.Error("failed to publish storage reload", "error", err)
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.storage_config_updated", "config", uuid.Nil, "storage",
		map[string]any{"endpoint": newCfg.Endpoint, "bucket": newCfg.Bucket, "use_ssl": newCfg.UseSSL})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// adminUserUpdateRequest is the body of PATCH /admin/users/{userId}
// (AdminUserUpdate in openapi.json).
type adminUserUpdateRequest struct {
	DisplayName   *string `json:"display_name,omitempty"`
	IsSystemAdmin *bool   `json:"is_system_admin,omitempty"`
	EmailVerified *bool   `json:"email_verified,omitempty"`
	// Raw so an explicit null ("any method") can be told apart from an
	// absent field. With *string both decoded to nil and the lock could
	// never be cleared.
	AuthMethodLock json.RawMessage `json:"auth_method_lock,omitempty"`
	// The same for the optional overrides below: absent leaves the value
	// alone, null clears it (back to the platform default).
	MaxSessions json.RawMessage `json:"max_sessions,omitempty"`
	Timezone    json.RawMessage `json:"timezone,omitempty"`
	DateFormat  json.RawMessage `json:"date_format,omitempty"`
	TimeFormat  json.RawMessage `json:"time_format,omitempty"`
}

func (h *AdminHandler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	uc := auth.GetUser(r.Context())
	userID, err := uuid.Parse(chi.URLParam(r, "userId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}
	var input adminUserUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// Prevent removing your own admin status
	if input.IsSystemAdmin != nil && !*input.IsSystemAdmin && userID == uc.UserID {
		writeError(w, http.StatusBadRequest, "cannot remove your own system admin status")
		return
	}
	update := service.AdminUserUpdate{
		DisplayName:   input.DisplayName,
		IsSystemAdmin: input.IsSystemAdmin,
		EmailVerified: input.EmailVerified,
	}
	if update.MaxSessions, err = parseNullableInt(input.MaxSessions, "max_sessions"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, f := range []struct {
		raw  json.RawMessage
		name string
		dst  *service.Nullable[string]
	}{
		{input.Timezone, "timezone", &update.Timezone},
		{input.DateFormat, "date_format", &update.DateFormat},
		{input.TimeFormat, "time_format", &update.TimeFormat},
	} {
		if *f.dst, err = parseNullableString(f.raw, f.name); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	// Validate everything before the auth-method lock is applied, so a bad
	// field cannot leave the lock changed behind a 400.
	if err := update.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	lockSet, lock, err := parseAuthMethodLock(input.AuthMethodLock)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Fetch user before update for diff
	beforeUser, _ := h.authSvc.GetMe(r.Context(), userID)

	// The lock is applied first: it is the change that can be refused (no
	// password / no linked identity), and refusing it after the other fields
	// were saved left a half-applied update behind a 400.
	if lockSet {
		lockUser, lockErr := h.authSvc.SetAuthMethodLock(r.Context(), userID, lock)
		if lockErr != nil {
			writeError(w, http.StatusBadRequest, lockErr.Error())
			return
		}
		auditRecordEnhanced(r, uuid.Nil, "admin.auth_method_lock_changed", "user", userID, lockUser.Email, map[string]any{
			"auth_method_lock": authMethodLockLabel(lock),
		})
	}

	user, err := h.authSvc.AdminUpdateUser(r.Context(), userID, update)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrLastSystemAdmin):
			writeError(w, http.StatusConflict, "cannot remove the last system admin: make another user a system admin first")
		case errors.Is(err, postgres.ErrNotFound):
			writeError(w, http.StatusNotFound, "user not found")
		default:
			writeError(w, http.StatusInternalServerError, "failed to update user")
		}
		return
	}

	var lockMeta any
	if lockSet {
		lockMeta = authMethodLockLabel(lock)
	}
	meta := map[string]any{"email": user.Email, "display_name": input.DisplayName, "is_system_admin": input.IsSystemAdmin, "email_verified": input.EmailVerified, "auth_method_lock": lockMeta}
	if beforeUser != nil {
		meta["before"] = adminUserAuditView(beforeUser)
		meta["after"] = adminUserAuditView(user)
	}
	auditRecordEnhanced(r, uuid.Nil, "admin.user_updated", "user", userID, user.Email, meta)
	writeJSON(w, http.StatusOK, user)
}

// adminUserAuditView is the before/after snapshot recorded for an admin user
// edit.
func adminUserAuditView(u *domain.User) map[string]any {
	return map[string]any{
		"display_name": u.DisplayName, "is_system_admin": u.IsSystemAdmin, "email_verified": u.EmailVerified,
		"max_sessions": u.MaxSessions, "timezone": u.Timezone, "date_format": u.DateFormat, "time_format": u.TimeFormat,
	}
}

// parseNullableInt decodes an optional integer PATCH field: absent means no
// change, null clears the value.
func parseNullableInt(raw json.RawMessage, field string) (service.Nullable[int], error) {
	if len(raw) == 0 {
		return service.Nullable[int]{}, nil
	}
	if string(raw) == "null" {
		return service.Nullable[int]{Set: true}, nil
	}
	var v int
	if err := json.Unmarshal(raw, &v); err != nil {
		return service.Nullable[int]{}, fmt.Errorf("%s must be an integer or null", field)
	}
	return service.Nullable[int]{Set: true, Value: &v}, nil
}

// parseNullableString decodes an optional string PATCH field: absent means no
// change, null or "" clears the value.
func parseNullableString(raw json.RawMessage, field string) (service.Nullable[string], error) {
	if len(raw) == 0 {
		return service.Nullable[string]{}, nil
	}
	if string(raw) == "null" {
		return service.Nullable[string]{Set: true}, nil
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return service.Nullable[string]{}, fmt.Errorf("%s must be a string or null", field)
	}
	if v = strings.TrimSpace(v); v == "" {
		return service.Nullable[string]{Set: true}, nil
	}
	return service.Nullable[string]{Set: true, Value: &v}, nil
}

// parseAuthMethodLock decodes the auth_method_lock field of an admin user
// update. set is false when the field was absent. null, "", "none" and "any"
// clear the lock (lock == nil); "sso" and "password" set it.
func parseAuthMethodLock(raw json.RawMessage) (set bool, lock *string, err error) {
	if len(raw) == 0 {
		return false, nil, nil
	}
	if string(raw) == "null" {
		return true, nil, nil
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, nil, fmt.Errorf("auth_method_lock must be null, \"any\", \"sso\" or \"password\"")
	}
	switch v = strings.ToLower(strings.TrimSpace(v)); v {
	case "", "none", "any":
		return true, nil, nil
	case "sso", "password":
		return true, &v, nil
	default:
		return false, nil, fmt.Errorf("auth_method_lock must be null, \"any\", \"sso\" or \"password\"")
	}
}

func authMethodLockLabel(lock *string) string {
	if lock == nil {
		return "any"
	}
	return *lock
}

func (h *AdminHandler) MigrateAuth(w http.ResponseWriter, r *http.Request) {
	userID, err := uuid.Parse(chi.URLParam(r, "userId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID")
		return
	}
	var input struct {
		Target      string `json:"target"`
		NewPassword string `json:"new_password,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Fetch target user before migration for audit
	beforeUser, _ := h.authSvc.GetMe(r.Context(), userID)
	targetEmail := ""
	if beforeUser != nil {
		targetEmail = beforeUser.Email
	}

	var user *domain.User
	switch input.Target {
	case "sso":
		user, err = h.authSvc.MigrateToSSO(r.Context(), userID)
	case "password":
		if input.NewPassword == "" {
			writeError(w, http.StatusBadRequest, "new_password is required when migrating to password")
			return
		}
		user, err = h.authSvc.MigrateToPassword(r.Context(), userID, input.NewPassword)
	default:
		writeError(w, http.StatusBadRequest, "target must be \"sso\" or \"password\"")
		return
	}

	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "admin.auth_migrated", "user", userID, targetEmail, map[string]any{
		"target": input.Target, "email": targetEmail,
	})
	writeJSON(w, http.StatusOK, user)
}

type PlatformSettings struct {
	AllowRegistration    bool   `json:"allow_registration"`
	EmailVerification    bool   `json:"email_verification"`
	PasswordMinLength    int    `json:"password_min_length"`
	PasswordRequireUpper bool   `json:"password_require_upper"`
	PasswordRequireLower bool   `json:"password_require_lower"`
	PasswordRequireNum   bool   `json:"password_require_number"`
	PasswordRequireSpec  bool   `json:"password_require_special"`
	LockoutMaxAttempts   int    `json:"lockout_max_attempts"`
	LockoutDurationMins  int    `json:"lockout_duration_mins"`
	Timezone             string `json:"timezone"`
	DateFormat           string `json:"date_format"`
	TimeFormat           string `json:"time_format"`
	DefaultInboxTTL      string `json:"default_inbox_ttl"`
	MaxInboxTTL          string `json:"max_inbox_ttl"`
	MaxAttachmentSizeMB  int    `json:"max_attachment_size_mb"`
	MaxDomains           int    `json:"max_domains"`
	MaxTeams             int    `json:"max_teams"`
	MaxInboxesPerDomain  int    `json:"max_inboxes_per_domain"`
	MaxSessionsPerUser   int    `json:"max_sessions_per_user"`
	DemoEnabled          bool   `json:"demo_enabled"`
	DemoConfigured       bool   `json:"demo_configured"`
}

func (h *AdminHandler) GetPlatformSettings(w http.ResponseWriter, r *http.Request) {
	d := h.cfg.RuntimeDefaults()
	pw := h.cfg.PasswordPolicy()
	lk := h.cfg.LockoutPolicy()
	tz := d.Timezone
	df := d.DateFormat
	tf := d.TimeFormat
	ps := PlatformSettings{
		AllowRegistration:    d.AllowRegistration,
		EmailVerification:    h.cfg.EmailVerificationEnabled(),
		PasswordMinLength:    pw.MinLength,
		PasswordRequireUpper: pw.RequireUppercase,
		PasswordRequireLower: pw.RequireLowercase,
		PasswordRequireNum:   pw.RequireNumber,
		PasswordRequireSpec:  pw.RequireSpecial,
		LockoutMaxAttempts:   lk.MaxAttempts,
		LockoutDurationMins:  int(lk.Duration.Minutes()),
		DefaultInboxTTL:      d.DefaultInboxTTL.String(),
		MaxInboxTTL:          d.MaxInboxTTL.String(),
		MaxAttachmentSizeMB:  d.MaxAttachmentSizeMB,
		MaxDomains:           d.MaxDomains,
		MaxTeams:             d.MaxTeams,
		MaxInboxesPerDomain:  d.MaxInboxesPerDomain,
		MaxSessionsPerUser:   d.MaxSessionsPerUser,
		DemoEnabled:          h.cfg.DemoEnabled(),
		DemoConfigured:       h.cfg.DemoConfigured(),
	}
	if tz == "" {
		tz = "UTC"
	}
	if df == "" {
		df = "YYYY-MM-DD"
	}
	if tf == "" {
		tf = "24h"
	}
	if ps.DefaultInboxTTL == "0s" {
		ps.DefaultInboxTTL = ""
	}
	if ps.MaxInboxTTL == "0s" {
		ps.MaxInboxTTL = ""
	}
	ps.Timezone = tz
	ps.DateFormat = df
	ps.TimeFormat = tf
	writeJSON(w, http.StatusOK, ps)
}

func (h *AdminHandler) UpdatePlatformSettings(w http.ResponseWriter, r *http.Request) {
	var input PlatformSettings
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// ── Validate and clamp numeric settings ──
	if input.PasswordMinLength < 6 {
		input.PasswordMinLength = 6
	}
	if input.PasswordMinLength > 128 {
		writeError(w, http.StatusBadRequest, "password_min_length must not exceed 128")
		return
	}
	if input.LockoutMaxAttempts < 1 {
		input.LockoutMaxAttempts = 1
	}
	if input.LockoutMaxAttempts > 100 {
		writeError(w, http.StatusBadRequest, "lockout_max_attempts must not exceed 100")
		return
	}
	if input.LockoutDurationMins < 1 {
		input.LockoutDurationMins = 1
	}
	if input.LockoutDurationMins > 1440 {
		writeError(w, http.StatusBadRequest, "lockout_duration_mins must not exceed 1440 (24 hours)")
		return
	}
	if input.MaxSessionsPerUser < 1 || input.MaxSessionsPerUser > 100 {
		writeError(w, http.StatusBadRequest, "max_sessions_per_user must be between 1 and 100")
		return
	}
	if input.MaxAttachmentSizeMB < 0 || input.MaxAttachmentSizeMB > 100 {
		writeError(w, http.StatusBadRequest, "max_attachment_size_mb must be between 0 and 100")
		return
	}
	if input.MaxDomains < 0 || input.MaxDomains > 10000 {
		writeError(w, http.StatusBadRequest, "max_domains must be between 0 and 10000")
		return
	}
	if input.MaxTeams < 0 || input.MaxTeams > 10000 {
		writeError(w, http.StatusBadRequest, "max_teams must be between 0 and 10000")
		return
	}
	if input.MaxInboxesPerDomain < 0 || input.MaxInboxesPerDomain > 100000 {
		writeError(w, http.StatusBadRequest, "max_inboxes_per_domain must be between 0 and 100000")
		return
	}

	// Capture before state via synchronized snapshots
	pwBefore := h.cfg.PasswordPolicy()
	lkBefore := h.cfg.LockoutPolicy()
	dBefore := h.cfg.RuntimeDefaults()
	before := map[string]any{
		"allow_registration":       dBefore.AllowRegistration,
		"email_verification":       h.cfg.EmailVerificationEnabled(),
		"password_min_length":      pwBefore.MinLength,
		"password_require_upper":   pwBefore.RequireUppercase,
		"password_require_lower":   pwBefore.RequireLowercase,
		"password_require_number":  pwBefore.RequireNumber,
		"password_require_special": pwBefore.RequireSpecial,
		"lockout_max_attempts":     lkBefore.MaxAttempts,
		"lockout_duration_mins":    int(lkBefore.Duration.Minutes()),
		"max_sessions_per_user":    dBefore.MaxSessionsPerUser,
	}

	// Validate duration fields before any mutation
	var parsedDefaultTTL time.Duration
	var hasDefaultTTL bool
	if input.DefaultInboxTTL != "" {
		d, err := time.ParseDuration(input.DefaultInboxTTL)
		if err != nil || d < 0 || d > 365*24*time.Hour {
			writeError(w, http.StatusBadRequest, "default_inbox_ttl must be between 0 and 365 days")
			return
		}
		parsedDefaultTTL = d
		hasDefaultTTL = true
	}
	var parsedMaxTTL time.Duration
	var hasMaxTTL bool
	if input.MaxInboxTTL != "" {
		d, err := time.ParseDuration(input.MaxInboxTTL)
		if err != nil || d < 0 || d > 365*24*time.Hour {
			writeError(w, http.StatusBadRequest, "max_inbox_ttl must be between 0 and 365 days")
			return
		}
		parsedMaxTTL = d
		hasMaxTTL = true
	}

	if err := h.sysConfig.Set(r.Context(), "platform", input); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save")
		return
	}
	// Apply to running config under the shared config lock, so the services
	// that read these fields never observe a torn update.
	h.cfg.WriteLocked(func(c *config.Config) {
		c.Defaults.AllowRegistration = input.AllowRegistration
		c.EmailVerification.Enabled = input.EmailVerification
		c.Password.MinLength = input.PasswordMinLength
		c.Password.RequireUppercase = input.PasswordRequireUpper
		c.Password.RequireLowercase = input.PasswordRequireLower
		c.Password.RequireNumber = input.PasswordRequireNum
		c.Password.RequireSpecial = input.PasswordRequireSpec
		c.Lockout.MaxAttempts = input.LockoutMaxAttempts
		c.Lockout.Duration = time.Duration(input.LockoutDurationMins) * time.Minute
		c.Defaults.Timezone = input.Timezone
		c.Defaults.DateFormat = input.DateFormat
		c.Defaults.TimeFormat = input.TimeFormat
		if hasDefaultTTL {
			c.Defaults.DefaultInboxTTL = parsedDefaultTTL
		}
		if hasMaxTTL {
			c.Defaults.MaxInboxTTL = parsedMaxTTL
		}
		c.Defaults.MaxAttachmentSizeMB = input.MaxAttachmentSizeMB
		c.Defaults.MaxDomains = input.MaxDomains
		c.Defaults.MaxTeams = input.MaxTeams
		c.Defaults.MaxInboxesPerDomain = input.MaxInboxesPerDomain
		c.Defaults.MaxSessionsPerUser = input.MaxSessionsPerUser
		c.Demo.Enabled = input.DemoEnabled
	})

	after := map[string]any{
		"allow_registration":       input.AllowRegistration,
		"email_verification":       input.EmailVerification,
		"password_min_length":      input.PasswordMinLength,
		"password_require_upper":   input.PasswordRequireUpper,
		"password_require_lower":   input.PasswordRequireLower,
		"password_require_number":  input.PasswordRequireNum,
		"password_require_special": input.PasswordRequireSpec,
		"lockout_max_attempts":     input.LockoutMaxAttempts,
		"lockout_duration_mins":    input.LockoutDurationMins,
		"max_sessions_per_user":    input.MaxSessionsPerUser,
	}

	auditRecordEnhanced(r, uuid.Nil, "admin.platform_settings_updated", "platform", uuid.Nil, "platform", map[string]any{
		"allow_registration":    input.AllowRegistration,
		"email_verification":    input.EmailVerification,
		"password_min_length":   input.PasswordMinLength,
		"lockout_max_attempts":  input.LockoutMaxAttempts,
		"lockout_duration_mins": input.LockoutDurationMins,
		"before":                before,
		"after":                 after,
	})
	writeJSON(w, http.StatusOK, map[string]string{"message": "platform settings updated"})
}

// ── SSO Provider CRUD ──

func (h *AdminHandler) ListSSOProviders(w http.ResponseWriter, r *http.Request) {
	if h.ssoProviderRepo == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	providers, err := h.ssoProviderRepo.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list SSO providers")
		return
	}
	// Mask client secrets
	for i := range providers {
		providers[i].ClientSecret = "••••••••"
		providers[i].ClientSecretEncrypted = ""
	}
	if providers == nil {
		providers = []domain.SSOProvider{}
	}
	writeJSON(w, http.StatusOK, providers)
}

func (h *AdminHandler) CreateSSOProvider(w http.ResponseWriter, r *http.Request) {
	if h.ssoProviderRepo == nil {
		writeError(w, http.StatusInternalServerError, "SSO provider repository not configured")
		return
	}
	input, err := decodeSSOProviderRequest(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateSSOProvider(r.Context(), input, true, h.lookupTeam); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	input.ID = uuid.New()

	if err := h.ssoProviderRepo.Create(r.Context(), input); err != nil {
		if err.Error() == "conflict: resource already exists" {
			writeError(w, http.StatusConflict, "a provider with this name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create SSO provider")
		return
	}

	// Reload SSO Manager providers
	h.reloadSSOProviders(r.Context())

	auditRecordEnhanced(r, uuid.Nil, "admin.sso_provider_created", "sso_provider", input.ID, input.Name, map[string]any{
		"name": input.Name, "provider_type": input.ProviderType,
	})

	input.ClientSecret = "••••••••"
	input.ClientSecretEncrypted = ""
	writeJSON(w, http.StatusCreated, input)
}

func (h *AdminHandler) GetSSOProvider(w http.ResponseWriter, r *http.Request) {
	if h.ssoProviderRepo == nil {
		writeError(w, http.StatusNotFound, "SSO provider repository not configured")
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "providerId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid provider ID")
		return
	}
	provider, err := h.ssoProviderRepo.GetByID(r.Context(), providerID)
	if err != nil {
		writeError(w, http.StatusNotFound, "SSO provider not found")
		return
	}
	provider.ClientSecret = "••••••••"
	provider.ClientSecretEncrypted = ""
	writeJSON(w, http.StatusOK, provider)
}

func (h *AdminHandler) UpdateSSOProvider(w http.ResponseWriter, r *http.Request) {
	if h.ssoProviderRepo == nil {
		writeError(w, http.StatusInternalServerError, "SSO provider repository not configured")
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "providerId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid provider ID")
		return
	}

	existing, err := h.ssoProviderRepo.GetByID(r.Context(), providerID)
	if err != nil {
		writeError(w, http.StatusNotFound, "SSO provider not found")
		return
	}

	input, err := decodeSSOProviderRequest(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// The name keys every linked identity (users.sso_provider, the callback
	// URL); renaming would orphan them.
	if strings.TrimSpace(input.Name) == "" {
		input.Name = existing.Name
	}
	if strings.TrimSpace(input.Name) != existing.Name {
		writeError(w, http.StatusBadRequest, "provider name cannot be changed")
		return
	}
	if err := validateSSOProvider(r.Context(), input, false, h.lookupTeam); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	input.ID = providerID
	// If client_secret is masked, keep existing encrypted value
	if input.ClientSecret == "••••••••" || input.ClientSecret == "" {
		input.ClientSecret = ""
		input.ClientSecretEncrypted = existing.ClientSecretEncrypted
	}

	if err := h.ssoProviderRepo.Update(r.Context(), input); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update SSO provider")
		return
	}

	// Reload SSO Manager providers
	h.reloadSSOProviders(r.Context())

	auditRecordEnhanced(r, uuid.Nil, "admin.sso_config_updated", "sso_provider", providerID, input.Name, map[string]any{
		"name": input.Name, "provider_type": input.ProviderType,
	})

	input.ClientSecret = "••••••••"
	input.ClientSecretEncrypted = ""
	writeJSON(w, http.StatusOK, input)
}

func (h *AdminHandler) DeleteSSOProvider(w http.ResponseWriter, r *http.Request) {
	if h.ssoProviderRepo == nil {
		writeError(w, http.StatusInternalServerError, "SSO provider repository not configured")
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "providerId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid provider ID")
		return
	}

	provider, err := h.ssoProviderRepo.GetByID(r.Context(), providerID)
	if err != nil {
		writeError(w, http.StatusNotFound, "SSO provider not found")
		return
	}

	linkedCount, _ := h.ssoProviderRepo.CountLinkedUsers(r.Context(), provider.Name)

	if err := h.ssoProviderRepo.Delete(r.Context(), providerID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete SSO provider")
		return
	}

	// Reload SSO Manager providers
	h.reloadSSOProviders(r.Context())

	auditRecordEnhanced(r, uuid.Nil, "admin.sso_provider_deleted", "sso_provider", providerID, provider.Name, map[string]any{
		"name": provider.Name, "linked_user_count": linkedCount,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *AdminHandler) TestSSOConnection(w http.ResponseWriter, r *http.Request) {
	if h.ssoMgr == nil {
		writeError(w, http.StatusInternalServerError, "SSO manager not configured")
		return
	}
	input, err := decodeSSOProviderRequest(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	result, err := h.ssoMgr.TestConnection(r.Context(), *input)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "test connection failed")
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "admin.sso_test", "sso_provider", uuid.Nil, input.Name, map[string]any{
		"provider": input.Name, "success": result.Success, "endpoint": result.Endpoint,
	})

	writeJSON(w, http.StatusOK, result)
}

// lookupTeam resolves a team for SSO provider validation; nil when the
// handler has no team repository.
func (h *AdminHandler) lookupTeam(ctx context.Context, id uuid.UUID) (*domain.Team, error) {
	if h.teamRepo == nil {
		return nil, fmt.Errorf("team repository not configured")
	}
	return h.teamRepo.GetByID(ctx, id)
}

func (h *AdminHandler) reloadSSOProviders(ctx context.Context) {
	if h.ssoProviderRepo == nil || h.ssoMgr == nil {
		return
	}
	providers, err := h.ssoProviderRepo.ListEnabled(ctx)
	if err != nil {
		slog.Error("failed to reload SSO providers", "error", err)
		return
	}
	h.ssoMgr.LoadProviders(ctx, providers)
}

// ── SSO Domain Mapping CRUD ──

func (h *AdminHandler) ListDomainMappings(w http.ResponseWriter, r *http.Request) {
	if h.domainMappingRepo == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "providerId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid provider ID")
		return
	}
	mappings, err := h.domainMappingRepo.ListByProvider(r.Context(), providerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list domain mappings")
		return
	}
	if mappings == nil {
		mappings = []domain.SSODomainMapping{}
	}
	writeJSON(w, http.StatusOK, mappings)
}

func (h *AdminHandler) CreateDomainMapping(w http.ResponseWriter, r *http.Request) {
	if h.domainMappingRepo == nil {
		writeError(w, http.StatusInternalServerError, "domain mapping repository not configured")
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "providerId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid provider ID")
		return
	}
	var input domain.SSODomainMapping
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// Validate domain format
	input.Domain = strings.TrimSpace(strings.ToLower(input.Domain))
	if input.Domain == "" || !isValidDomainFormat(input.Domain) {
		writeError(w, http.StatusBadRequest, "invalid domain format")
		return
	}
	// Validate team exists and is not archived
	if h.teamRepo == nil {
		writeError(w, http.StatusInternalServerError, "team repository not configured")
		return
	}
	team, err := h.teamRepo.GetByID(r.Context(), input.TeamID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "team not found")
		return
	}
	if team.IsArchived {
		writeError(w, http.StatusBadRequest, "cannot map to an archived team")
		return
	}
	// Validate roles
	if input.OrgRole == "" {
		input.OrgRole = "member"
	}
	if input.TeamRole == "" {
		input.TeamRole = "member"
	}

	input.ID = uuid.New()
	input.ProviderID = providerID

	if err := h.domainMappingRepo.Create(r.Context(), &input); err != nil {
		if errors.Is(err, postgres.ErrConflict) {
			writeError(w, http.StatusConflict, "a domain mapping with this provider, domain, and team already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create domain mapping")
		return
	}

	// Enrich with team name
	input.TeamName = team.Name

	auditRecordEnhanced(r, uuid.Nil, "admin.domain_mapping_created", "sso_domain_mapping", input.ID, input.Domain, map[string]any{
		"provider_id": providerID.String(), "domain": input.Domain, "team_id": input.TeamID.String(),
		"team_name": team.Name, "org_role": input.OrgRole, "team_role": input.TeamRole,
	})
	writeJSON(w, http.StatusCreated, input)
}

func (h *AdminHandler) UpdateDomainMapping(w http.ResponseWriter, r *http.Request) {
	if h.domainMappingRepo == nil {
		writeError(w, http.StatusInternalServerError, "domain mapping repository not configured")
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "providerId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid provider ID")
		return
	}
	mappingID, err := uuid.Parse(chi.URLParam(r, "mappingId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid mapping ID")
		return
	}

	existing, err := h.domainMappingRepo.GetByID(r.Context(), mappingID)
	if err != nil {
		writeError(w, http.StatusNotFound, "domain mapping not found")
		return
	}
	if existing.ProviderID != providerID {
		writeError(w, http.StatusNotFound, "domain mapping not found for this provider")
		return
	}

	var input domain.SSODomainMapping
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// Validate domain format
	input.Domain = strings.TrimSpace(strings.ToLower(input.Domain))
	if input.Domain == "" || !isValidDomainFormat(input.Domain) {
		writeError(w, http.StatusBadRequest, "invalid domain format")
		return
	}
	// Validate team exists and is not archived
	if h.teamRepo == nil {
		writeError(w, http.StatusInternalServerError, "team repository not configured")
		return
	}
	team, err := h.teamRepo.GetByID(r.Context(), input.TeamID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "team not found")
		return
	}
	if team.IsArchived {
		writeError(w, http.StatusBadRequest, "cannot map to an archived team")
		return
	}
	// Validate roles
	if input.OrgRole == "" {
		input.OrgRole = "member"
	}
	if input.TeamRole == "" {
		input.TeamRole = "member"
	}

	input.ID = mappingID
	input.ProviderID = providerID

	if err := h.domainMappingRepo.Update(r.Context(), &input); err != nil {
		if errors.Is(err, postgres.ErrConflict) {
			writeError(w, http.StatusConflict, "a domain mapping with this provider, domain, and team already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update domain mapping")
		return
	}

	input.TeamName = team.Name

	auditRecordEnhanced(r, uuid.Nil, "admin.domain_mapping_updated", "sso_domain_mapping", mappingID, input.Domain, map[string]any{
		"provider_id": providerID.String(), "domain": input.Domain, "team_id": input.TeamID.String(),
		"team_name": team.Name, "org_role": input.OrgRole, "team_role": input.TeamRole,
		"before": map[string]any{"domain": existing.Domain, "team_id": existing.TeamID.String(), "org_role": existing.OrgRole, "team_role": existing.TeamRole},
	})
	writeJSON(w, http.StatusOK, input)
}

func (h *AdminHandler) DeleteDomainMapping(w http.ResponseWriter, r *http.Request) {
	if h.domainMappingRepo == nil {
		writeError(w, http.StatusInternalServerError, "domain mapping repository not configured")
		return
	}
	providerID, err := uuid.Parse(chi.URLParam(r, "providerId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid provider ID")
		return
	}
	mappingID, err := uuid.Parse(chi.URLParam(r, "mappingId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid mapping ID")
		return
	}

	existing, err := h.domainMappingRepo.GetByID(r.Context(), mappingID)
	if err != nil {
		writeError(w, http.StatusNotFound, "domain mapping not found")
		return
	}
	if existing.ProviderID != providerID {
		writeError(w, http.StatusNotFound, "domain mapping not found for this provider")
		return
	}

	if err := h.domainMappingRepo.Delete(r.Context(), mappingID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete domain mapping")
		return
	}

	auditRecordEnhanced(r, uuid.Nil, "admin.domain_mapping_deleted", "sso_domain_mapping", mappingID, existing.Domain, map[string]any{
		"provider_id": providerID.String(), "domain": existing.Domain, "team_id": existing.TeamID.String(),
		"team_name": existing.TeamName, "org_role": existing.OrgRole, "team_role": existing.TeamRole,
	})
	w.WriteHeader(http.StatusNoContent)
}

// ── Domain Mapping Preview/Dry-Run ──

func (h *AdminHandler) PreviewDomainMapping(w http.ResponseWriter, r *http.Request) {
	if h.domainMappingRepo == nil {
		writeError(w, http.StatusInternalServerError, "domain mapping repository not configured")
		return
	}
	var input domain.DomainMappingPreviewInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// Validate email format
	input.Email = domain.NormalizeEmail(input.Email)
	if input.Email == "" || !strings.Contains(input.Email, "@") {
		writeError(w, http.StatusBadRequest, "invalid email format")
		return
	}
	parts := strings.SplitN(input.Email, "@", 2)
	if len(parts) != 2 || parts[1] == "" {
		writeError(w, http.StatusBadRequest, "invalid email format")
		return
	}
	emailDomain := parts[1]

	// Look up SSO provider by name
	if h.ssoProviderRepo == nil {
		writeError(w, http.StatusInternalServerError, "SSO provider repository not configured")
		return
	}
	provider, err := h.ssoProviderRepo.GetByName(r.Context(), input.Provider)
	if err != nil {
		writeError(w, http.StatusNotFound, "SSO provider not found")
		return
	}

	// Find matching rules (read-only)
	matchingRules, err := h.domainMappingRepo.FindMatchingRules(r.Context(), provider.ID, emailDomain)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to find matching rules")
		return
	}
	if matchingRules == nil {
		matchingRules = []domain.SSODomainMapping{}
	}

	// Build preview result
	result := domain.DomainMappingPreviewResult{
		Email:             input.Email,
		EmailDomain:       emailDomain,
		Provider:          input.Provider,
		MatchingRules:     matchingRules,
		WouldBypassInvite: len(matchingRules) > 0,
		TeamAssignments:   []domain.DomainMappingPreviewTeam{},
	}

	if len(matchingRules) > 0 {
		result.OrgRole = matchingRules[0].OrgRole
		for _, rule := range matchingRules {
			result.TeamAssignments = append(result.TeamAssignments, domain.DomainMappingPreviewTeam{
				TeamID:   rule.TeamID,
				TeamName: rule.TeamName,
				TeamRole: rule.TeamRole,
			})
		}
	}

	writeJSON(w, http.StatusOK, result)
}

// isValidDomainFormat validates a domain string (e.g., "example.com").
func isValidDomainFormat(d string) bool {
	if len(d) > 255 || len(d) < 3 {
		return false
	}
	// Must contain at least one dot
	if !strings.Contains(d, ".") {
		return false
	}
	// Must not start or end with a dot or hyphen
	if d[0] == '.' || d[0] == '-' || d[len(d)-1] == '.' || d[len(d)-1] == '-' {
		return false
	}
	// Each label must be valid
	labels := strings.Split(d, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	// TLD must be at least 2 characters
	if len(labels[len(labels)-1]) < 2 {
		return false
	}
	return true
}
