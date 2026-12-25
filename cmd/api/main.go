package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/audit"
	"github.com/amjaradat01/burnerbyte/internal/auth"
	"github.com/amjaradat01/burnerbyte/internal/auth/rbac"
	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/cfgsync"
	"github.com/amjaradat01/burnerbyte/internal/clientip"
	"github.com/amjaradat01/burnerbyte/internal/config"
	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/handler"
	"github.com/amjaradat01/burnerbyte/internal/installer"
	"github.com/amjaradat01/burnerbyte/internal/mailer"
	mw "github.com/amjaradat01/burnerbyte/internal/middleware"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/storage"
	"github.com/amjaradat01/burnerbyte/internal/webhook"
	"github.com/amjaradat01/burnerbyte/internal/worker"
)

var Version = "dev"

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	logger := setupLogger(cfg.Logging)
	slog.SetDefault(logger)

	// First-run web installer: when no database is configured, serve a token-
	// gated installer that collects DB/Redis/secrets, writes config.yaml, and
	// re-execs into normal boot. An already-configured instance skips this.
	if installer.Needed(cfg) {
		if err := installer.Run(cfg); err != nil {
			slog.Error("installer failed", "error", err)
			os.Exit(1)
		}
		return
	}

	if len(cfg.JWT.Secret) < 32 {
		slog.Error("JWT secret must be at least 32 characters", "current_length", len(cfg.JWT.Secret))
		os.Exit(1)
	}
	// docker-compose.yml carries a development fallback long enough to clear
	// the length check above, so a deployment that never wrote a .env used to
	// boot happily on a signing key published in a public repository — and
	// anyone could then mint a token with is_system_admin set. Fail closed.
	if config.IsPublishedDefaultJWTSecret(cfg.JWT.Secret) {
		slog.Error("JWT secret is the development default published in docker-compose.yml; " +
			"anyone could forge an admin token. Set JWT_SECRET in .env to a random value " +
			"(openssl rand -hex 32) before starting.")
		os.Exit(1)
	}
	for _, w := range config.DefaultCredentialWarnings(cfg) {
		slog.Warn(w)
	}

	ctx := context.Background()

	// Database connections
	pool, err := database.NewPostgres(ctx, cfg.Database)
	if err != nil {
		slog.Error("failed to connect to postgres", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	// The heavy read endpoints (mw.Reports) run on a small pool of their own
	// with a longer statement timeout, so that reports cannot take the
	// connections sign-ins and mail need. Their repositories reach it
	// through a router that sends every other statement to the main pool.
	var reportsPool *pgxpool.Pool
	if cfg.Database.ReportsMaxConns > 0 {
		reportsPool, err = database.NewReportsPool(ctx, cfg.Database)
		if err != nil {
			slog.Error("failed to connect the reports pool to postgres", "error", err)
			os.Exit(1)
		}
		defer reportsPool.Close()
	}
	reportsDB := database.NewRouter(pool, reportsPool)

	rdb, err := database.NewRedis(ctx, cfg.Redis)
	if err != nil {
		slog.Error("failed to connect to redis", "error", err)
		os.Exit(1)
	}
	defer rdb.Close() //nolint:errcheck

	// Mailer
	ml, err := mailer.New(cfg.Mailer)
	if err != nil {
		slog.Error("failed to init mailer", "error", err)
		os.Exit(1)
	}

	// Auth components
	auth.AllowTokenQueryParam = cfg.Security.AllowTokenQueryParam
	if cfg.Security.AllowTokenQueryParam {
		slog.Warn("security.allow_token_query_param is enabled: access tokens passed as ?token= are captured by reverse-proxy access logs and browser history; prefer the one-time /ws/ticket flow")
	}
	tokenMgr := auth.NewTokenManager(cfg.JWT)
	lockout := auth.NewLockoutWithPolicy(rdb, cfg.LockoutPolicy)

	// Repositories
	userRepo := postgres.NewUserRepo(pool)
	sessionRepo := postgres.NewSessionRepo(pool)
	resetRepo := postgres.NewPasswordResetRepo(pool)
	orgRepo := postgres.NewOrgRepo(pool)
	domainRepo := postgres.NewDomainRepo(pool)
	teamRepo := postgres.NewTeamRepo(pool)
	assignmentRepo := postgres.NewDomainAssignmentRepo(pool)
	inboxRepo := postgres.NewInboxRepo(pool)
	emailRepo := postgres.NewEmailRepo(pool)
	attachmentRepo := postgres.NewAttachmentRepo(pool)
	webhookRepo := postgres.NewWebhookRepo(pool)
	apikeyRepo := postgres.NewAPIKeyRepo(pool)
	auditRepo := postgres.NewAuditRepo(reportsDB)
	analyticsRepo := postgres.NewAnalyticsRepo(reportsDB)
	counterRepo := postgres.NewCounterRepo(pool)
	verHistoryRepo := postgres.NewVerificationHistoryRepo(pool)
	sysConfigRepo := postgres.NewSystemConfigRepo(pool)
	var enc *appcrypto.Encryptor
	if cfg.Encryption.Key != "" {
		var err error
		enc, err = appcrypto.NewEncryptor(cfg.Encryption.Key)
		if err != nil {
			slog.Error("invalid encryption key", "error", err)
			os.Exit(1)
		}
		sysConfigRepo.WithEncryptor(enc)
		webhookRepo.WithEncryptor(enc)
		slog.Info("encryption enabled for sensitive config values and webhook signing secrets")
	} else {
		// No key: the repos fall back to storing secrets verbatim. The column is
		// named *_encrypted but would hold plaintext, so warn loudly — operators
		// shouldn't discover unprotected OAuth/SMTP/storage credentials only after
		// a database leak.
		slog.Warn("encryption key not set: SSO client secrets, webhook signing secrets and other sensitive configuration (SMTP, object-storage credentials) are stored UNENCRYPTED in the database; set encryption.key to a 32-byte hex value (64 hex chars) to protect them at rest")
	}
	// Encrypt webhook signing secrets stored before a key was set (or warn
	// about encrypted ones no key can read).
	webhook.PrepareSecrets(ctx, webhookRepo, enc != nil)

	// SSO repositories
	ssoProviderRepo := postgres.NewSSOProviderRepo(pool, enc)
	ssoIdentityRepo := postgres.NewSSOIdentityRepo(pool)
	ssoDomainMappingRepo := postgres.NewSSODomainMappingRepo(pool)

	// Load runtime configs from DB (overrides config.yaml/env for mailer + storage)
	cfg.LoadFromDB(ctx, sysConfigRepo)
	ml.Reconfigure(cfg.Mailer)

	// Services
	// Object storage: every provider in storage_providers, with the active
	// one receiving new files. Reloaded live in every process when the
	// platform owner changes a provider.
	storageProviderRepo := postgres.NewStorageProviderRepo(reportsDB, enc)
	platformOwnerRepo := postgres.NewPlatformOwnerRepo(pool)
	storageRT, err := service.StartStorage(ctx, cfg, storageProviderRepo, rdb)
	if err != nil {
		slog.Error("storage", "error", err)
		os.Exit(1)
	}
	storageMgr := storageRT.Manager
	storageDeletionRepo := postgres.NewStorageDeletionRepo(pool)
	attachmentSvc := service.NewAttachmentService(attachmentRepo, emailRepo, inboxRepo, storageMgr, cfg.Defaults.MaxAttachmentSizeMB, cfg.Defaults.PresignedURLTTL)
	attachmentSvc.SetMaxSizeMBSource(func() int { return cfg.RuntimeDefaults().MaxAttachmentSizeMB })
	attachmentSvc.SetDeletionQueue(storageDeletionRepo)
	attachmentSvc.SetDownloadLinks(cfg.Server.BaseURL, cfg.Storage.SignedLinks)
	storageAdminSvc := service.NewStorageAdminService(storageProviderRepo, platformOwnerRepo, userRepo, storageRT.Source, storageRT.Guard, storageRT.Reload, ml)
	sessionRevCache := auth.NewSessionRevocationCache(rdb, cfg.JWT.AccessTTL)
	// Live sockets (/ws/*) re-validate when access is withdrawn: every
	// revocation and membership or role change is announced to this
	// instance's sockets and, over Redis, to every other instance's.
	accessRegistry := realtime.NewAccessRegistry()
	accessPublisher := realtime.NewAccessPublisher(rdb, accessRegistry)
	accessPublisher.Subscribe(ctx)
	sessionRevCache.SetAccessNotifier(accessPublisher)
	authSvc := service.NewAuthService(pool, userRepo, sessionRepo, resetRepo, postgres.NewEmailVerificationRepo(pool), orgRepo, ssoIdentityRepo, ssoProviderRepo, teamRepo, ssoDomainMappingRepo, tokenMgr, lockout, ml, cfg, sessionRevCache, auth.NewPendingLoginStore(rdb, 5*time.Minute), auth.NewSSOCodeStore(rdb, 60*time.Second))
	orgSvc := service.NewOrgService(pool, orgRepo, teamRepo, userRepo, ssoProviderRepo, ml, cfg.Server.FrontendURL, cfg.Defaults.InviteExpiryTTL)
	redisInboxRepo := redisrepo.NewInboxRepo(rdb)
	orgSvc.SetMemberAccessDeps(inboxRepo, redisInboxRepo, sessionRepo, sessionRevCache)
	// Deleting an account expires its inboxes; this drops their delivery keys.
	authSvc.SetInboxKeyDeleter(redisInboxRepo)
	orgSvc.SetPlatformMaxInboxTTL(func() time.Duration { return cfg.RuntimeDefaults().MaxInboxTTL })
	domainSvc := service.NewDomainService(pool, domainRepo, orgRepo, inboxRepo, redisInboxRepo, verHistoryRepo, cfg)
	teamSvc := service.NewTeamService(pool, teamRepo, orgRepo, userRepo, counterRepo, cfg)
	teamSvc.SetInboxDeps(inboxRepo, redisInboxRepo)
	teamSvc.SetOrgService(orgSvc)
	assignmentSvc := service.NewDomainAssignmentService(pool, assignmentRepo, domainRepo, orgRepo, teamRepo, inboxRepo, redisInboxRepo, cfg.Defaults)
	assignmentSvc.SetDefaultsSource(cfg.RuntimeDefaults)
	inboxSvc := service.NewInboxService(pool, inboxRepo, redisInboxRepo, assignmentRepo, domainRepo, orgRepo, teamRepo, counterRepo, cfg)
	authSvc.SetAccessNotifier(accessPublisher)
	orgSvc.SetAccessNotifier(accessPublisher)
	domainSvc.SetAccessNotifier(accessPublisher)
	teamSvc.SetAccessNotifier(accessPublisher)
	assignmentSvc.SetAccessNotifier(accessPublisher)
	inboxSvc.SetAccessNotifier(accessPublisher)
	// The attachment service always exists now (it reports a missing
	// provider per call), so the email service always gets a cleaner.
	emailSvc := service.NewEmailService(emailRepo, inboxRepo, attachmentRepo, attachmentSvc)
	webhookSvc := service.NewWebhookService(webhookRepo)
	webhookSvc.SetDisableAfter(cfg.Defaults.WebhookDisableAfter)
	webhookGuard, err := netguard.NewGuard(cfg.Security.WebhookAllowedCIDRs)
	if err != nil {
		slog.Error("invalid security.webhook_allowed_cidrs", "error", err)
		os.Exit(1)
	}
	if allowed := webhookGuard.Allowed(); len(allowed) > 0 {
		slog.Warn("webhooks may deliver to these internal ranges (security.webhook_allowed_cidrs)", "ranges", allowed)
	}
	webhookSvc.SetNetGuard(webhookGuard)
	webhookDispatcher := webhook.NewDispatcher(webhookRepo, cfg.Defaults.WebhookTimeout, cfg.Defaults.WebhookMaxRetries,
		webhook.WithDisableAfter(cfg.Defaults.WebhookDisableAfter), webhook.WithNetGuard(webhookGuard),
		webhook.WithWorkers(cfg.Defaults.WebhookWorkers), webhook.WithQueueSize(cfg.Defaults.WebhookQueueSize))
	// Permission cache & RBAC
	roleRepo := postgres.NewRoleRepo(pool)
	roleAdapter := &roleRepoAdapter{repo: roleRepo}
	permCache, err := rbac.NewPermissionCache(ctx, roleAdapter)
	if err != nil {
		slog.Error("failed to initialize permission cache", "error", err)
		os.Exit(1)
	}
	// The cache is per-process: role edits made on one API replica are
	// broadcast so the others reload too. The publisher receives its own
	// message, which is harmless (Refresh is idempotent).
	cfgsync.Subscribe(ctx, rdb, func(key string) {
		if key != cfgsync.KeyRBAC {
			return
		}
		if err := permCache.Refresh(ctx); err != nil {
			slog.Error("rbac reload: failed to refresh permission cache", "error", err)
			return
		}
		slog.Info("rbac permission cache reloaded")
		// A role's permissions changed: any open stream may have lost the
		// permission it needs.
		accessRegistry.Notify(auth.AccessChange{All: true})
	})
	invalidateRBAC := func(ctx context.Context) {
		if err := permCache.Refresh(ctx); err != nil {
			slog.Error("failed to refresh permission cache", "error", err)
		}
		if err := cfgsync.Publish(ctx, rdb, cfgsync.KeyRBAC); err != nil {
			slog.Error("failed to broadcast permission cache invalidation", "error", err)
			// This instance will not hear its own broadcast either.
			accessRegistry.Notify(auth.AccessChange{All: true})
		}
	}
	apikeySvc := service.NewAPIKeyService(apikeyRepo, service.WithScopesProvider(permCache.TeamPermissionKeys))
	apikeySvc.SetAccessNotifier(accessPublisher)
	auditSvc := service.NewAuditService(auditRepo)
	analyticsSvc := service.NewAnalyticsService(analyticsRepo)

	// RBAC & Audit
	rbac.SetDefaultCache(permCache)
	rbacChecker := rbac.NewChecker(orgRepo, teamRepo, permCache)
	handler.InitRBAC(rbacChecker)
	// The flat /inboxes, /emails and attachment routes authorize in the
	// service layer, once an inbox has been resolved to its team.
	inboxSvc.SetTeamPermissionChecker(rbacChecker)
	assignmentSvc.SetTeamPermissionChecker(rbacChecker)
	emailSvc.SetTeamPermissionChecker(rbacChecker)
	apikeySvc.SetTeamPermissionChecker(rbacChecker)
	// Invites hand out team roles on acceptance: hold them to the same rule
	// as a direct team role grant.
	orgSvc.SetTeamRoleGrantChecker(rbacChecker)
	orgSvc.SetInviteMXCheck(func() string { return cfg.RuntimeDefaults().InviteMXCheck })
	attachmentSvc.SetTeamPermissionChecker(rbacChecker)
	auditRecorder := audit.NewRecorder(auditSvc)
	handler.InitAudit(auditRecorder)
	handler.InitWebhookDispatch(webhookDispatcher)

	// WebSocket hubs
	hub := realtime.NewHub()
	notifHub := realtime.NewNotifHub()
	adminHub := realtime.NewAdminHub()
	notifRepo := postgres.NewNotificationRepo(pool)
	realtime.Subscribe(ctx, rdb, hub, notifHub, notifRepo, counterRepo)
	inboxEventPublisher := realtime.NewPublisher(rdb)
	// Bulk email changes are announced to the inbox's open streams.
	emailSvc.SetChangePublisher(inboxEventPublisher)

	// Handlers
	ssoMgr := auth.NewSSOManager(cfg, enc)
	// Load SSO providers from database at startup
	if dbProviders, err := ssoProviderRepo.ListEnabled(ctx); err == nil {
		ssoMgr.LoadProviders(ctx, dbProviders)
	} else {
		slog.Warn("failed to load SSO providers from database", "error", err)
		ssoMgr.LoadProviders(ctx, nil)
	}
	// SSO logins read allowed_domains / auto_provision from the same merged
	// (database + config file) view the manager authenticates against.
	authSvc.SetSSOProviderResolver(ssoMgr)
	// Lets a refresh repeated within jwt.refresh_reuse_grace (two tabs
	// sending one cookie) receive the same successor token.
	authSvc.SetRefreshGraceStore(auth.NewRefreshGraceStore(rdb))
	// The SSO link intent is held server-side against the state value rather
	// than in a client cookie; see internal/auth/sso_state.go.
	ssoStateStore := auth.NewSSOStateStore(rdb, 10*time.Minute)
	authHandler := handler.NewAuthHandler(authSvc, ssoMgr, cfg, ssoStateStore)
	// /auth/sso-status answers enforce_sso for the signed-in caller.
	authHandler.SetOptionalAuth(auth.OptionalAuth(tokenMgr, sessionRevCache))
	orgHandler := handler.NewOrgHandler(orgSvc, authSvc, cfg.Security.ReauthWindow())
	storageAdminHandler := handler.NewStorageAdminHandler(storageAdminSvc, userRepo, authSvc, cfg.Security.ReauthWindow())
	// Moving stored files between providers: the inventory, the moves and
	// the worker that copies them (every API process runs one).
	storageMigrationRepo := postgres.NewStorageMigrationRepo(pool)
	storageMigrationSvc := service.NewStorageMigrationService(storageMigrationRepo, postgres.NewStorageInventoryRepo(reportsDB),
		storageAdminSvc, storageMgr, cfg.Storage.MoveConcurrency)
	storageMigrationSvc.SetAuditor(auditRecorder)
	storageMigrationHandler := handler.NewStorageMigrationHandler(storageMigrationSvc, storageAdminHandler)
	domainHandler := handler.NewDomainHandler(domainSvc, inboxRepo, cfg.SMTP.Hostname)
	teamHandler := handler.NewTeamHandler(teamSvc)
	assignmentHandler := handler.NewDomainAssignmentHandler(assignmentSvc, inboxRepo, teamSvc)
	inboxHandler := handler.NewInboxHandler(inboxSvc)
	emailHandler := handler.NewEmailHandler(emailSvc, attachmentSvc, inboxSvc)
	bulkHandler := handler.NewBulkHandler(inboxSvc, emailSvc)
	tryHandler := handler.NewTryHandler(inboxSvc, emailSvc, cfg)
	webhookHandler := handler.NewWebhookHandler(webhookSvc)
	apikeyHandler := handler.NewAPIKeyHandler(apikeySvc)
	auditHandler := handler.NewAuditHandler(auditSvc)
	analyticsHandler := handler.NewAnalyticsHandler(analyticsSvc, cfg.Defaults.AnalyticsDefaultDays, func() time.Duration { return cfg.Workers.AnalyticsActivityRetention })
	adminHandler := handler.NewAdminHandler(analyticsSvc, orgSvc, authSvc, sysConfigRepo, ssoProviderRepo, ssoDomainMappingRepo, teamRepo, ssoMgr, enc, cfg, pool, rdb, storageMgr, ml)
	adminHandler.SetStorageAdmin(storageAdminSvc)
	setupHandler := handler.NewSetupHandler(pool, userRepo, orgRepo, domainRepo, teamRepo, sessionRepo, sysConfigRepo, tokenMgr, ml, cfg)
	setupHandler.SetStorageAdmin(storageAdminSvc)
	// Every open socket re-checks its session or API key and its stream's
	// permission with the same rules as the auth middleware, on a timer and
	// whenever an access change selects it.
	socketGuard := handler.NewLiveSocketGuard(
		auth.NewRevalidator(userRepo, apikeyRepo, sessionRevCache, sessionRepo, cfg.JWT.AccessTTL),
		accessRegistry, cfg.Security.WSRevalidateEvery())
	wsHandler := handler.NewWSHandler(hub, inboxSvc, cfg.CORS.AllowedOrigins, socketGuard)
	notifWSHandler := handler.NewNotifWSHandler(notifHub, cfg.CORS.AllowedOrigins, socketGuard)
	adminWSHandler := handler.NewAdminWSHandler(adminHub, cfg.CORS.AllowedOrigins, socketGuard)

	// Auth middleware. One-time WebSocket tickets are honoured only by
	// wsAuthMw, which is mounted on the /ws/* upgrade routes alone.
	ticketStore := auth.NewTicketStore(rdb, auth.DefaultTicketTTL)
	authMw := auth.Middleware(tokenMgr, userRepo, apikeyRepo, sessionRevCache)
	wsAuthMw := auth.WSMiddleware(tokenMgr, userRepo, apikeyRepo, sessionRevCache, ticketStore)

	// Rate limiter
	rateLimiter := mw.NewRateLimiter(cfg.RateLimit)
	rateLimiter.WithRedis(rdb)

	// Client IP resolution. Deliberately NOT chi's middleware.RealIP: that
	// rewrites r.RemoteAddr from client-supplied headers with no trusted-proxy
	// check, which handed the /metrics gate, every rate limiter, the API-key IP
	// allowlist and the audit trail's source IP to the caller.
	clientIPs := clientip.New(cfg.RateLimit.TrustedProxies)

	// Router
	r := chi.NewRouter()
	r.Use(chimw.RequestID)
	r.Use(clientIPs.Middleware)
	r.Use(requestLogger(logger))
	r.Use(chimw.Recoverer)
	r.Use(mw.SecurityHeaders)
	// No instance is ever meant to be in search results.
	r.Use(mw.NoIndex)
	maxBody := cfg.Server.MaxBodySize
	if maxBody <= 0 {
		maxBody = 1 << 20 // 1 MB default
	}
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			next.ServeHTTP(w, r)
		})
	})
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.CORS.AllowedOrigins,
		AllowedMethods:   cfg.CORS.AllowedMethods,
		AllowedHeaders:   cfg.CORS.AllowedHeaders,
		AllowCredentials: true,
		// The audit export flags a capped result in X-Truncated; a browser
		// on another origin can only read it when it is exposed.
		ExposedHeaders: []string{"X-Truncated"},
		MaxAge:         cfg.CORS.MaxAge,
	}))

	// Health & metrics
	r.Get("/healthz", healthz)
	r.Get("/readyz", readyz(pool, rdb))
	if cfg.Metrics.Enabled {
		r.Handle(cfg.Metrics.Path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// clientip.From, not r.RemoteAddr: the caller must not be able to
			// name its own source address and read the metrics.
			parsed := net.ParseIP(clientip.From(r))
			if parsed == nil || (!parsed.IsLoopback() && !parsed.IsPrivate()) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			// The address check above still rests on the proxy overwriting
			// inbound X-Forwarded-For and X-Real-IP. A bearer token does not
			// rest on anyone's proxy configuration, so when one is set it is
			// required as well. Prometheus sends it via bearer_token.
			if cfg.Metrics.Token != "" {
				const prefix = "Bearer "
				got := r.Header.Get("Authorization")
				if len(got) <= len(prefix) || !strings.EqualFold(got[:len(prefix)], prefix) ||
					subtle.ConstantTimeCompare([]byte(got[len(prefix):]), []byte(cfg.Metrics.Token)) != 1 {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
			}
			promhttp.Handler().ServeHTTP(w, r)
		}))
	}

	// The heavy read endpoints run as reports (see reportsPool above): on the
	// reports pool, within database.reports_statement_timeout as a whole.
	reports := mw.Reports(cfg.Database.ReportsStatementTimeout, cfg.Server.WriteTimeout)
	storageAdminHandler.SetReports(reports)
	storageMigrationHandler.SetReports(reports)

	// API v1
	r.Route("/api/v1", func(r chi.Router) {
		// A request whose statement ran out of time answers 503
		// query_timeout rather than a server error.
		r.Use(mw.QueryTimeouts)
		// Public routes (no auth)
		setupHandler.Routes(r, rateLimiter)
		authHandler.PublicRoutes(r, rateLimiter)
		tryHandler.Routes(r, rateLimiter)
		// Unauthenticated reads get a per-IP budget of their own
		// (rate_limit.public); several of them query the database.
		r.With(rateLimiter.PublicLimiter).Get("/invites/{token}/preview", orgHandler.PreviewInvite)

		// Roles (public — returns role definitions from DB)
		r.With(rateLimiter.PublicLimiter).Get("/roles", func(w http.ResponseWriter, r *http.Request) {
			orgRoles, _ := roleRepo.ListRoles(r.Context(), "org")
			teamRoles, _ := roleRepo.ListRoles(r.Context(), "team")
			orgPerms, _ := roleRepo.ListPermissions(r.Context(), "org")
			teamPerms, _ := roleRepo.ListPermissions(r.Context(), "team")
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"org_roles":        orgRoles,
				"team_roles":       teamRoles,
				"org_permissions":  orgPerms,
				"team_permissions": teamPerms,
			})
		})

		// Docs (public)
		r.With(rateLimiter.PublicLimiter).Get("/docs", handler.SwaggerUI)
		r.With(rateLimiter.PublicLimiter).Get("/docs/openapi.json", handler.OpenAPISpec)

		// Authenticated routes
		r.Group(func(r chi.Router) {
			r.Use(authMw)
			r.Use(rateLimiter.Middleware)
			// API keys are confined to their own team's routes and the
			// inbox/email endpoints; everything else refuses them.
			r.Use(handler.APIKeyRouteGuard)

			// Auth (authenticated)
			authHandler.AuthenticatedRoutes(r, rateLimiter)

			// Orgs
			r.With(auth.RequireSystemAdmin).Post("/orgs", orgHandler.CreateOrg)
			r.Get("/orgs", orgHandler.ListOrgs)
			r.Get("/orgs/{orgId}", orgHandler.GetOrg)
			r.Patch("/orgs/{orgId}", orgHandler.UpdateOrg)
			r.Delete("/orgs/{orgId}", orgHandler.DeleteOrg)
			r.Get("/orgs/{orgId}/settings", orgHandler.GetSettings)
			r.Patch("/orgs/{orgId}/settings", orgHandler.UpdateSettings)
			r.Put("/orgs/{orgId}/settings", orgHandler.UpdateSettings)
			r.Post("/orgs/{orgId}/members", orgHandler.InviteMember)
			r.Post("/orgs/{orgId}/members/add", orgHandler.DirectAddMember)
			r.Get("/orgs/{orgId}/members", orgHandler.ListMembers)
			r.Get("/orgs/{orgId}/members/me", orgHandler.GetMyMembership)
			r.Get("/orgs/{orgId}/members/me/teams", teamHandler.ListMyTeamRoles)
			r.Get("/orgs/{orgId}/members/search", orgHandler.SearchMembers)
			r.Patch("/orgs/{orgId}/members/{userId}", orgHandler.ChangeRole)
			r.Post("/orgs/{orgId}/members/{userId}/deactivate", orgHandler.DeactivateUser)
			r.Post("/orgs/{orgId}/invites", orgHandler.InviteMember)
			r.Post("/orgs/{orgId}/invites/bulk", orgHandler.BulkInviteMembers)
			r.Get("/orgs/{orgId}/invites", orgHandler.ListPendingInvites)
			r.Delete("/orgs/{orgId}/invites/{inviteId}", orgHandler.RevokeInvite)
			r.Post("/orgs/{orgId}/invites/{inviteId}/resend", orgHandler.ResendInvite)
			r.Post("/invites/{token}/accept", orgHandler.AcceptInvite)

			// Domains
			r.Post("/orgs/{orgId}/domains", domainHandler.CreateDomain)
			r.Get("/orgs/{orgId}/domains", domainHandler.ListDomains)
			r.Get("/orgs/{orgId}/domains/{domainId}", domainHandler.GetDomain)
			r.Patch("/orgs/{orgId}/domains/{domainId}", domainHandler.UpdateDomain)
			r.Delete("/orgs/{orgId}/domains/{domainId}", domainHandler.DeleteDomain)
			r.Post("/orgs/{orgId}/domains/{domainId}/verify", domainHandler.VerifyDomain)
			r.Get("/orgs/{orgId}/domains/{domainId}/impact", domainHandler.GetDomainImpact)
			r.Get("/orgs/{orgId}/domains/{domainId}/verification-history", domainHandler.GetVerificationHistory)
			r.With(auth.RequireSystemAdmin).Post("/orgs/{orgId}/domains/{domainId}/transfer", domainHandler.TransferDomain)
			r.Post("/orgs/{orgId}/domains/bulk-verify", domainHandler.BulkVerify)
			r.Post("/orgs/{orgId}/domains/bulk-delete", domainHandler.BulkDelete)
			r.Post("/orgs/{orgId}/domains/bulk-assign", assignmentHandler.BulkAssign)
			r.Post("/orgs/{orgId}/domains/bulk-unassign", assignmentHandler.BulkUnassign)

			// Teams
			r.Post("/orgs/{orgId}/teams", teamHandler.CreateTeam)
			r.Get("/orgs/{orgId}/teams", teamHandler.ListTeams)
			r.Get("/orgs/{orgId}/teams/{teamId}", teamHandler.GetTeam)
			r.Patch("/orgs/{orgId}/teams/{teamId}", teamHandler.UpdateTeam)
			r.Delete("/orgs/{orgId}/teams/{teamId}", teamHandler.DeleteTeam)
			r.Post("/orgs/{orgId}/teams/{teamId}/archive", teamHandler.ArchiveTeam)
			r.Post("/orgs/{orgId}/teams/{teamId}/restore", teamHandler.RestoreTeam)
			r.Get("/orgs/{orgId}/teams/{teamId}/impact", teamHandler.GetImpact)
			r.Post("/orgs/{orgId}/teams/{teamId}/leave", teamHandler.LeaveTeam)
			r.Post("/orgs/{orgId}/teams/{teamId}/members", teamHandler.AddMember)
			r.Get("/orgs/{orgId}/teams/{teamId}/members", teamHandler.ListMembers)
			r.Post("/orgs/{orgId}/teams/{teamId}/members/bulk-add", teamHandler.BulkAddMembers)
			r.Post("/orgs/{orgId}/teams/{teamId}/members/bulk-remove", teamHandler.BulkRemoveMembers)
			r.Patch("/orgs/{orgId}/teams/{teamId}/members/{userId}", teamHandler.ChangeRole)
			r.Delete("/orgs/{orgId}/teams/{teamId}/members/{userId}", teamHandler.RemoveMember)
			r.With(auth.RequireSystemAdmin).Post("/orgs/{orgId}/teams/{teamId}/transfer", teamHandler.TransferTeam)

			// Domain assignments
			r.Get("/my/domains", assignmentHandler.ListMyDomains)
			r.Post("/orgs/{orgId}/teams/{teamId}/domains", assignmentHandler.AssignDomain)
			r.Get("/orgs/{orgId}/teams/{teamId}/domains", assignmentHandler.ListAssignments)
			r.Patch("/orgs/{orgId}/teams/{teamId}/domains/{domainId}", assignmentHandler.UpdateAssignment)
			r.Delete("/orgs/{orgId}/teams/{teamId}/domains/{domainId}", assignmentHandler.Unassign)

			// Team-scoped inboxes
			r.Get("/orgs/{orgId}/teams/{teamId}/inboxes", inboxHandler.ListInboxes)

			// Webhooks
			r.Post("/orgs/{orgId}/teams/{teamId}/webhooks", webhookHandler.Create)
			r.Get("/orgs/{orgId}/teams/{teamId}/webhooks", webhookHandler.List)
			r.Patch("/orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}", webhookHandler.Update)
			r.Delete("/orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}", webhookHandler.Delete)
			r.Post("/orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}/rotate-secret", webhookHandler.RotateSecret)
			r.Get("/orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}/deliveries", webhookHandler.ListDeliveryLogs)
			r.Get("/orgs/{orgId}/teams/{teamId}/webhooks/{webhookId}/stats", webhookHandler.WebhookStats)

			// API Keys
			r.Post("/orgs/{orgId}/teams/{teamId}/api-keys", apikeyHandler.Create)
			r.Get("/orgs/{orgId}/teams/{teamId}/api-keys", apikeyHandler.List)
			r.Get("/orgs/{orgId}/teams/{teamId}/api-keys/{keyId}", apikeyHandler.Get)
			r.Patch("/orgs/{orgId}/teams/{teamId}/api-keys/{keyId}", apikeyHandler.Update)
			r.Delete("/orgs/{orgId}/teams/{teamId}/api-keys/{keyId}", apikeyHandler.Revoke)
			r.Post("/orgs/{orgId}/teams/{teamId}/api-keys/{keyId}/rotate", apikeyHandler.Rotate)
			r.Post("/orgs/{orgId}/teams/{teamId}/api-keys/bulk-revoke", apikeyHandler.BulkRevoke)

			// Analytics
			r.Get("/orgs/{orgId}/analytics", analyticsHandler.OrgAnalytics)
			r.Get("/orgs/{orgId}/analytics/emails-per-day", analyticsHandler.OrgEmailsPerDay)
			r.Get("/orgs/{orgId}/analytics/insights", analyticsHandler.OrgInsights)
			r.Get("/orgs/{orgId}/analytics/domain-series", analyticsHandler.OrgDomainTimeSeries)
			r.With(reports).Get("/orgs/{orgId}/analytics/range", analyticsHandler.OrgRange)
			r.With(reports).Get("/orgs/{orgId}/analytics/range/export", analyticsHandler.OrgRangeExport)
			r.Get("/orgs/{orgId}/teams/{teamId}/analytics", analyticsHandler.TeamAnalytics)
			r.Get("/orgs/{orgId}/teams/{teamId}/analytics/emails-per-day", analyticsHandler.TeamEmailsPerDay)
			r.Get("/orgs/{orgId}/teams/{teamId}/analytics/insights", analyticsHandler.TeamInsights)
			r.With(reports).Get("/orgs/{orgId}/teams/{teamId}/analytics/range", analyticsHandler.TeamRange)
			r.With(reports).Get("/orgs/{orgId}/teams/{teamId}/analytics/range/export", analyticsHandler.TeamRangeExport)

			// Audit
			r.With(reports).Get("/orgs/{orgId}/audit", auditHandler.List)
			r.With(reports).Get("/orgs/{orgId}/audit/export", auditHandler.Export)
			// Platform-level audit events (no owning org): system-admin only
			r.With(auth.RequireSystemAdmin, reports).Get("/admin/audit", auditHandler.ListPlatform)

			// User-scoped inboxes
			r.Get("/inboxes", inboxHandler.ListMyInboxes)
			r.Post("/inboxes", inboxHandler.CreateInboxFlat)
			r.Post("/inboxes/bulk", bulkHandler.BulkInboxes)
			r.Get("/inboxes/{inboxId}", inboxHandler.GetInbox)
			r.Delete("/inboxes/{inboxId}", inboxHandler.DeleteInbox)
			r.Post("/inboxes/{inboxId}/extend", inboxHandler.ExtendTTL)

			// Emails
			r.Get("/inboxes/{inboxId}/emails", emailHandler.ListEmails)
			r.Post("/inboxes/{inboxId}/emails/mark-all-read", emailHandler.MarkAllRead)
			r.Post("/emails/bulk", bulkHandler.BulkEmails)
			r.Get("/emails/{emailId}", emailHandler.GetEmail)
			r.Patch("/emails/{emailId}", emailHandler.MarkReadUnread)
			r.Delete("/emails/{emailId}", emailHandler.DeleteEmail)
			r.Get("/emails/{emailId}/attachments/{attachmentId}", emailHandler.DownloadAttachment)
			r.Get("/emails/{emailId}/attachments/{attachmentId}/content", emailHandler.AttachmentContent)

			// Admin
			r.With(auth.RequireSystemAdmin, reports).Get("/admin/stats", adminHandler.Stats)
			r.With(auth.RequireSystemAdmin).Get("/admin/orgs", adminHandler.ListOrgs)
			r.With(auth.RequireSystemAdmin).Get("/admin/users", adminHandler.ListUsers)
			r.With(auth.RequireSystemAdmin).Delete("/admin/users/{userId}", adminHandler.DeleteUser)
			r.With(auth.RequireSystemAdmin).Patch("/admin/users/{userId}", adminHandler.UpdateUser)
			r.With(auth.RequireSystemAdmin).Post("/admin/users/{userId}/migrate-auth", adminHandler.MigrateAuth)
			r.With(auth.RequireSystemAdmin).Get("/admin/health", adminHandler.Health)
			handler.NewOutboxHandler(postgres.NewOutboxRepo(pool)).Routes(r.With(auth.RequireSystemAdmin))
			r.With(auth.RequireSystemAdmin).Post("/admin/infra/test-smtp", adminHandler.TestSMTP)
			r.With(auth.RequireSystemAdmin).Post("/admin/infra/test-storage", adminHandler.TestStorage)
			// Storage providers and the platform owner: system admins read,
			// only the platform owner changes anything.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireSystemAdmin)
				storageAdminHandler.Routes(r, rateLimiter)
				storageMigrationHandler.Routes(r, rateLimiter)
			})
			r.With(auth.RequireSystemAdmin).Get("/admin/config/mailer", adminHandler.GetMailerConfig)
			r.With(auth.RequireSystemAdmin).Put("/admin/config/mailer", adminHandler.UpdateMailerConfig)
			r.With(auth.RequireSystemAdmin).Get("/admin/config/storage", adminHandler.GetStorageConfig)
			r.With(auth.RequireSystemAdmin).Put("/admin/config/storage", adminHandler.UpdateStorageConfig)
			r.With(auth.RequireSystemAdmin).Get("/admin/platform", adminHandler.GetPlatformSettings)
			r.With(auth.RequireSystemAdmin).Put("/admin/platform", adminHandler.UpdatePlatformSettings)
			r.With(auth.RequireSystemAdmin).Get("/admin/sso/providers", adminHandler.ListSSOProviders)
			r.With(auth.RequireSystemAdmin).Post("/admin/sso/providers", adminHandler.CreateSSOProvider)
			r.With(auth.RequireSystemAdmin).Get("/admin/sso/providers/{providerId}", adminHandler.GetSSOProvider)
			r.With(auth.RequireSystemAdmin).Put("/admin/sso/providers/{providerId}", adminHandler.UpdateSSOProvider)
			r.With(auth.RequireSystemAdmin).Delete("/admin/sso/providers/{providerId}", adminHandler.DeleteSSOProvider)
			r.With(auth.RequireSystemAdmin).Post("/admin/sso/test", adminHandler.TestSSOConnection)
			r.With(auth.RequireSystemAdmin).Get("/admin/sso/providers/{providerId}/domain-mappings", adminHandler.ListDomainMappings)
			r.With(auth.RequireSystemAdmin).Post("/admin/sso/providers/{providerId}/domain-mappings", adminHandler.CreateDomainMapping)
			r.With(auth.RequireSystemAdmin).Put("/admin/sso/providers/{providerId}/domain-mappings/{mappingId}", adminHandler.UpdateDomainMapping)
			r.With(auth.RequireSystemAdmin).Delete("/admin/sso/providers/{providerId}/domain-mappings/{mappingId}", adminHandler.DeleteDomainMapping)
			r.With(auth.RequireSystemAdmin).Post("/admin/sso/domain-mappings/preview", adminHandler.PreviewDomainMapping)
			r.With(auth.RequireSystemAdmin).Get("/admin/version", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]string{"version": Version})
			})
			r.With(auth.RequireSystemAdmin).Delete("/admin/users/{userId}/sessions", func(w http.ResponseWriter, r *http.Request) {
				userID, err := uuid.Parse(chi.URLParam(r, "userId"))
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": "invalid user ID"})
					return
				}
				// Fetch target user info for audit
				targetUser, _ := authSvc.GetMe(r.Context(), userID)
				targetEmail := ""
				targetDisplayName := ""
				if targetUser != nil {
					targetEmail = targetUser.Email
					targetDisplayName = targetUser.DisplayName
				}
				if err := sessionRepo.RevokeAllByUser(r.Context(), userID); err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					json.NewEncoder(w).Encode(map[string]string{"error": "failed to revoke sessions"})
					return
				}
				// Mark revocation for immediate access token invalidation
				sessionRevCache.MarkRevoked(r.Context(), userID)
				handler.Audit.RecordEnhanced(r, uuid.Nil, "admin.sessions_revoked", "user", userID, targetEmail, map[string]any{"target_user_id": userID.String(), "email": targetEmail, "display_name": targetDisplayName})
				w.WriteHeader(http.StatusNoContent)
			})

			// Role management (admin only). Every mutation runs in one
			// transaction and then invalidates the permission cache on this and
			// every other API replica (see invalidateRBAC).
			r.With(auth.RequireSystemAdmin).Patch("/admin/roles/{roleId}", func(w http.ResponseWriter, r *http.Request) {
				roleID, err := uuid.Parse(chi.URLParam(r, "roleId"))
				if err != nil {
					writeJSONError(w, http.StatusBadRequest, "invalid role ID")
					return
				}
				var input struct {
					Label       string   `json:"label"`
					Description string   `json:"description"`
					Permissions []string `json:"permissions"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					writeJSONError(w, http.StatusBadRequest, "invalid request body")
					return
				}

				// Fetch role before update for diffs
				oldRole, err := roleRepo.GetRole(r.Context(), roleID)
				if err != nil {
					if errors.Is(err, postgres.ErrNotFound) {
						writeJSONError(w, http.StatusNotFound, "role not found")
						return
					}
					slog.Error("get role failed", "role_id", roleID, "error", err)
					writeJSONError(w, http.StatusInternalServerError, "failed to update role")
					return
				}
				beforeLabel, beforeDesc, beforePerms := oldRole.Label, oldRole.Description, oldRole.Permissions

				tx, err := pool.Begin(r.Context())
				if err != nil {
					slog.Error("begin role update failed", "error", err)
					writeJSONError(w, http.StatusInternalServerError, "failed to update role")
					return
				}
				defer tx.Rollback(r.Context()) //nolint:errcheck
				roleRepoTx := roleRepo.WithTx(tx)

				if input.Label != "" || input.Description != "" {
					label, desc := input.Label, input.Description
					if label == "" {
						label = beforeLabel
					}
					if desc == "" {
						desc = beforeDesc
					}
					if err := roleRepoTx.UpdateRole(r.Context(), roleID, label, desc); err != nil {
						slog.Error("update role failed", "role_id", roleID, "error", err)
						writeJSONError(w, http.StatusInternalServerError, "failed to update role")
						return
					}
				}
				if input.Permissions != nil {
					if err := roleRepoTx.SetRolePermissions(r.Context(), roleID, input.Permissions); err != nil {
						if errors.Is(err, postgres.ErrUnknownPermission) {
							writeJSONError(w, http.StatusBadRequest, err.Error())
							return
						}
						slog.Error("set role permissions failed", "role_id", roleID, "error", err)
						writeJSONError(w, http.StatusInternalServerError, "failed to update permissions")
						return
					}
				}
				if err := tx.Commit(r.Context()); err != nil {
					slog.Error("commit role update failed", "error", err)
					writeJSONError(w, http.StatusInternalServerError, "failed to update role")
					return
				}
				invalidateRBAC(r.Context())

				afterLabel := input.Label
				if afterLabel == "" {
					afterLabel = beforeLabel
				}
				afterDesc := input.Description
				if afterDesc == "" {
					afterDesc = beforeDesc
				}
				afterPerms := input.Permissions
				if afterPerms == nil {
					afterPerms = beforePerms
				}

				handler.Audit.RecordEnhanced(r, uuid.Nil, "admin.role_updated", "role", roleID, afterLabel, map[string]any{
					"role_id": roleID.String(), "label": input.Label, "description": input.Description, "permissions": input.Permissions,
					"before": map[string]any{"label": beforeLabel, "description": beforeDesc, "permissions": beforePerms},
					"after":  map[string]any{"label": afterLabel, "description": afterDesc, "permissions": afterPerms},
				})
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]string{"message": "role updated"})
			})

			r.With(auth.RequireSystemAdmin).Post("/admin/roles", func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					Scope       string   `json:"scope"`
					Value       string   `json:"value"`
					Label       string   `json:"label"`
					Description string   `json:"description"`
					Rank        int      `json:"rank"`
					Permissions []string `json:"permissions"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					writeJSONError(w, http.StatusBadRequest, "invalid request body")
					return
				}
				if input.Scope != rbac.ScopeOrg && input.Scope != rbac.ScopeTeam {
					writeJSONError(w, http.StatusBadRequest, "scope must be org or team")
					return
				}
				input.Value = strings.TrimSpace(input.Value)
				if input.Value == "" || input.Label == "" {
					writeJSONError(w, http.StatusBadRequest, "value and label are required")
					return
				}
				if !roleValueRe.MatchString(input.Value) {
					writeJSONError(w, http.StatusBadRequest, "value must be 1-50 lowercase letters, digits, '_' or '-'")
					return
				}
				if input.Rank < 0 {
					writeJSONError(w, http.StatusBadRequest, "rank must be >= 0")
					return
				}
				role := &postgres.Role{ID: uuid.New(), Scope: input.Scope, Value: input.Value, Label: input.Label, Description: input.Description, Rank: input.Rank, IsSystem: false}

				tx, err := pool.Begin(r.Context())
				if err != nil {
					slog.Error("begin role create failed", "error", err)
					writeJSONError(w, http.StatusInternalServerError, "failed to create role")
					return
				}
				defer tx.Rollback(r.Context()) //nolint:errcheck
				roleRepoTx := roleRepo.WithTx(tx)
				if err := roleRepoTx.CreateRole(r.Context(), role); err != nil {
					if errors.Is(err, postgres.ErrConflict) {
						writeJSONError(w, http.StatusConflict, "a role with this value already exists in this scope")
						return
					}
					slog.Error("create role failed", "error", err)
					writeJSONError(w, http.StatusInternalServerError, "failed to create role")
					return
				}
				// A permission failure must not leave a half-created role behind
				// (the error used to be discarded), so it aborts the transaction.
				if err := roleRepoTx.SetRolePermissions(r.Context(), role.ID, input.Permissions); err != nil {
					if errors.Is(err, postgres.ErrUnknownPermission) {
						writeJSONError(w, http.StatusBadRequest, err.Error())
						return
					}
					slog.Error("set role permissions failed", "role_id", role.ID, "error", err)
					writeJSONError(w, http.StatusInternalServerError, "failed to create role")
					return
				}
				if err := tx.Commit(r.Context()); err != nil {
					slog.Error("commit role create failed", "error", err)
					writeJSONError(w, http.StatusInternalServerError, "failed to create role")
					return
				}
				role.Permissions = input.Permissions
				invalidateRBAC(r.Context())
				handler.Audit.RecordEnhanced(r, uuid.Nil, "admin.role_created", "role", role.ID, input.Label, map[string]any{
					"scope": input.Scope, "value": input.Value, "label": input.Label, "permissions": input.Permissions,
				})
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				json.NewEncoder(w).Encode(role)
			})

			r.With(auth.RequireSystemAdmin).Delete("/admin/roles/{roleId}", func(w http.ResponseWriter, r *http.Request) {
				roleID, err := uuid.Parse(chi.URLParam(r, "roleId"))
				if err != nil {
					writeJSONError(w, http.StatusBadRequest, "invalid role ID")
					return
				}
				roleName := roleID.String()
				if existing, err := roleRepo.GetRole(r.Context(), roleID); err == nil {
					roleName = existing.Scope + ":" + existing.Value
				}
				if err := roleRepo.DeleteRole(r.Context(), roleID); err != nil {
					switch {
					case errors.Is(err, postgres.ErrNotFound):
						writeJSONError(w, http.StatusNotFound, "role not found or is a system role")
					case errors.Is(err, postgres.ErrRoleInUse):
						writeJSONError(w, http.StatusConflict, err.Error())
					default:
						slog.Error("delete role failed", "role_id", roleID, "error", err)
						writeJSONError(w, http.StatusInternalServerError, "failed to delete role")
					}
					return
				}
				// The deleted role must stop resolving immediately on every replica.
				invalidateRBAC(r.Context())
				handler.Audit.RecordEnhanced(r, uuid.Nil, "admin.role_deleted", "role", roleID, roleName, map[string]any{
					"role_id": roleID.String(), "role": roleName,
				})
				w.WriteHeader(http.StatusNoContent)
			})

			// Notifications
			r.Get("/notifications", func(w http.ResponseWriter, r *http.Request) {
				uc := r.Context().Value(auth.UserContextKey).(*auth.UserContext)
				list, err := notifRepo.ListByUser(r.Context(), uc.UserID, 50)
				if err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					json.NewEncoder(w).Encode(map[string]string{"error": "failed to list notifications"})
					return
				}
				if list == nil {
					list = []postgres.Notification{}
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(list)
			})
			r.Post("/notifications/mark-all-read", func(w http.ResponseWriter, r *http.Request) {
				uc := r.Context().Value(auth.UserContextKey).(*auth.UserContext)
				if err := notifRepo.MarkAllRead(r.Context(), uc.UserID); err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					json.NewEncoder(w).Encode(map[string]string{"error": "failed to mark all read"})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]string{"message": "ok"})
			})
			r.Patch("/notifications/{notifId}/read", func(w http.ResponseWriter, r *http.Request) {
				uc := r.Context().Value(auth.UserContextKey).(*auth.UserContext)
				id, err := uuid.Parse(chi.URLParam(r, "notifId"))
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": "invalid notification ID"})
					return
				}
				if err := notifRepo.MarkRead(r.Context(), id, uc.UserID); err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					json.NewEncoder(w).Encode(map[string]string{"error": "failed to mark read"})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]string{"message": "ok"})
			})

			r.Delete("/notifications", func(w http.ResponseWriter, r *http.Request) {
				uc := auth.GetUser(r.Context())
				if err := notifRepo.DeleteAll(r.Context(), uc.UserID); err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					json.NewEncoder(w).Encode(map[string]string{"error": "failed"})
					return
				}
				handler.Audit.RecordEnhanced(r, uuid.Nil, "notification.all_deleted", "notification", uuid.Nil, "", map[string]any{})
				w.WriteHeader(http.StatusNoContent)
			})

			r.Delete("/notifications/{notifId}", func(w http.ResponseWriter, r *http.Request) {
				uc := r.Context().Value(auth.UserContextKey).(*auth.UserContext)
				id, err := uuid.Parse(chi.URLParam(r, "notifId"))
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					json.NewEncoder(w).Encode(map[string]string{"error": "invalid id"})
					return
				}
				if err := notifRepo.Delete(r.Context(), id, uc.UserID); err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					json.NewEncoder(w).Encode(map[string]string{"error": "failed"})
					return
				}
				handler.Audit.RecordEnhanced(r, uuid.Nil, "notification.deleted", "notification", id, "", map[string]any{"notification_id": id.String()})
				w.WriteHeader(http.StatusNoContent)
			})

			// Download links issued for local-disk attachments before 1.30
			// (/files?key={bucket}/{storage_key}). The caller is authorized
			// exactly as for any download, and the file is streamed from the
			// provider that holds it. 404 on any failure, so the endpoint does
			// not disclose which keys exist.
			r.Get("/files", func(w http.ResponseWriter, r *http.Request) {
				uc := auth.GetUser(r.Context())
				if uc == nil {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				key := r.URL.Query().Get("key")
				if key == "" {
					http.Error(w, "missing key", http.StatusBadRequest)
					return
				}
				att, body, size, err := attachmentSvc.OpenByLegacyKey(r.Context(), key, uc.UserID)
				if err != nil {
					http.Error(w, "not found", http.StatusNotFound)
					return
				}
				defer body.Close()
				w.Header().Set("Content-Disposition", storage.ContentDisposition(att.Filename))
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				if size >= 0 {
					w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
				}
				_, _ = io.Copy(w, body)
			})

			// WebSocket ticket endpoint: a short-lived, single-use ticket a
			// browser presents on the upgrade (which cannot carry headers).
			// Interactive sessions only — API keys are refused.
			r.Post("/ws/ticket", auth.IssueWSTicketHandler(ticketStore))
		})

		// WebSocket upgrades. ?ticket= is accepted here and nowhere else;
		// clients that can send headers authenticate as usual.
		r.Group(func(r chi.Router) {
			r.Use(wsAuthMw)
			r.Use(rateLimiter.Middleware)
			r.Use(handler.APIKeyRouteGuard)

			r.Get("/ws/inboxes/{inboxId}", wsHandler.InboxWS)
			r.Get("/ws/notifications", notifWSHandler.NotificationsWS)
			r.Get("/ws/admin-stats", adminWSHandler.AdminStatsWS)
		})
	})

	addr := fmt.Sprintf(":%d", cfg.Server.Port)
	srv := &http.Server{
		Addr:         addr,
		Handler:      r,
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
		IdleTimeout:  cfg.Server.IdleTimeout,
	}

	done := make(chan os.Signal, 1)
	signal.Notify(done, syscall.SIGINT, syscall.SIGTERM)

	// Background workers
	workerCtx, workerCancel := context.WithCancel(context.Background())
	// Workers' statements take database.worker_statement_timeout (5m by
	// default, 0: no limit), not the request limit: they work in batches,
	// and a batch may wait on rows a request holds. A worker whose statement
	// is cancelled logs a warning and resumes on its next run (see
	// worker.Manager).
	workerCtx = database.WithStatementTimeout(workerCtx, cfg.Database.WorkerStatementTimeout)
	wm := worker.NewManager()
	wm.Add("cleanup", cfg.Workers.CleanupInterval, worker.CleanupJob(inboxRepo, emailRepo, attachmentSvc, sessionRepo, resetRepo, apikeyRepo, webhookDispatcher, auditRecorder, inboxEventPublisher))
	wm.Add("reconciler", cfg.Workers.ReconcilerInterval, worker.ReconcilerJob(inboxRepo, redisInboxRepo))
	wm.Add("dns_recheck", cfg.Workers.DNSRecheckInterval, worker.DNSRecheckJob(domainRepo, verHistoryRepo, cfg.SMTP.Hostname,
		worker.WithDNSDowngradeThreshold(cfg.Workers.DNSDowngradeThreshold),
		worker.WithDNSLookupTimeout(cfg.Workers.DNSLookupTimeout)))
	// Encrypts leftover plaintext signing secrets and retires previous
	// secrets after their rotation overlap. Runs on the interval of the old
	// webhook_retry job, whose setting name is kept.
	wm.Add("webhook_maintenance", cfg.Workers.WebhookRetryInterval, worker.WebhookMaintenanceJob(webhookRepo))
	wm.Add("analytics", cfg.Workers.AnalyticsInterval, worker.AnalyticsJob(analyticsRepo, rdb, cfg.Defaults.AnalyticsCacheTTL))
	wm.Add("invite_expiry", 24*time.Hour, worker.InviteExpiryJob(orgRepo, userRepo, ml, cfg.Server.FrontendURL))
	wm.Add("admin_stats", 10*time.Second, worker.AdminStatsJob(analyticsRepo, adminHub))
	wm.Add("retention", cfg.Workers.RetentionInterval, worker.RetentionJob(auditRepo, webhookRepo, domainRepo, auditRecorder,
		func() worker.RetentionSettings {
			return worker.RetentionSettings{
				AuditLogs:         cfg.Workers.AuditLogRetention,
				WebhookDeliveries: cfg.Workers.WebhookDeliveryRetention,
				UnverifiedDomains: cfg.Workers.UnverifiedDomainTTL,
				ActivityBuckets:   service.EffectiveActivityRetention(cfg.Workers.AnalyticsActivityRetention),
				OutboxEvents:      cfg.Workers.OutboxRetention,
			}
		}, worker.WithActivityPurge(counterRepo), worker.WithOutboxPurge(postgres.NewOutboxRepo(pool))))
	// Backstop for the pub/sub invalidation: a replica that missed a reload
	// message (e.g. across a Redis reconnect) converges within this interval.
	wm.Add("rbac_cache_refresh", 5*time.Minute, func(ctx context.Context) error { return permCache.Refresh(ctx) })
	addStorageDeletionJobs(wm, cfg, storageMgr, storageDeletionRepo)
	safety := cfg.Storage.MoveSourceSafetyWindow
	if minSafety := cfg.Defaults.PresignedURLTTL + time.Minute; safety < minSafety {
		safety = minSafety
	}
	mover := worker.NewStorageMigrationRunner(storageMigrationRepo, storageMgr, storageMigrationSvc,
		worker.StorageMigrationConfig{SafetyWindow: safety})
	workersDone := make(chan struct{})
	go func() {
		defer close(workersDone)
		moverDone := make(chan struct{})
		go func() {
			defer close(moverDone)
			mover.Run(workerCtx)
		}()
		wm.Start(workerCtx)
		<-moverDone
	}()

	go func() {
		slog.Info("api server starting", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	<-done
	slog.Info("shutting down api server")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer cancel()

	// Drain HTTP connections first.
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown error", "error", err)
	}

	hub.CloseAll()
	notifHub.CloseAll()
	adminHub.CloseAll()
	rateLimiter.Stop()

	// Stop the scheduled workers and wait for the jobs in flight: a cleanup
	// pass deleting storage objects or a DNS recheck must not have the
	// database pool and Redis client closed underneath it (both close when
	// main returns). Each job's context is cancelled, so this is bounded by
	// how quickly the current statement returns; the shutdown deadline is a
	// backstop. The HTTP drain above may have used part of that deadline, so
	// the remaining work gets a fresh one.
	workerCancel()
	drainCtx, drainCancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer drainCancel()
	select {
	case <-workersDone:
	case <-drainCtx.Done():
		slog.Warn("background workers did not stop before the shutdown deadline")
	}

	// Then the one-off work requests started and did not wait for: mail
	// sends, webhook deliveries, domain auto-verification.
	if err := bgtask.Shutdown(drainCtx); err != nil {
		slog.Warn("shutdown: background tasks abandoned", "error", err)
	}

	slog.Info("api server stopped")
}

// roleValueRe constrains custom role values: they are stored in membership
// rows and compared verbatim, so keep them to a simple slug.
var roleValueRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,49}$`)

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"ok"}`))
}

// readyz reports readiness per dependency. Both are probed even when the first
// fails: returning early hid which one was actually down, and the setup
// wizard's infrastructure panel reads the individual `postgres` and `redis`
// fields to show them separately. `status` is retained for existing callers.
func readyz(pool *pgxpool.Pool, rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		body := map[string]string{"postgres": "ok", "redis": "ok", "status": "ok"}
		var failed []string

		if err := pool.Ping(ctx); err != nil {
			body["postgres"] = "error"
			failed = append(failed, "database unavailable")
		}
		if err := rdb.Ping(ctx).Err(); err != nil {
			body["redis"] = "error"
			failed = append(failed, "redis unavailable")
		}

		code := http.StatusOK
		if len(failed) > 0 {
			body["status"] = "error"
			body["detail"] = strings.Join(failed, "; ")
			code = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
}

func setupLogger(cfg config.LoggingConfig) *slog.Logger {
	var level slog.Level
	switch cfg.Level {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if cfg.Format == "text" {
		h = slog.NewTextHandler(os.Stdout, opts)
	} else {
		h = slog.NewJSONHandler(os.Stdout, opts)
	}
	return slog.New(h)
}

func requestLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			// Paths and queries can carry bearer secrets (verification and
			// invite tokens, SSO codes, WebSocket tickets); never log them raw.
			attrs := []any{
				"method", r.Method,
				"path", mw.RedactPath(r.URL.Path),
				"status", ww.Status(),
				"duration_ms", time.Since(start).Milliseconds(),
				"request_id", chimw.GetReqID(r.Context()),
				"remote_addr", clientip.From(r),
			}
			if q := mw.RedactQuery(r.URL.RawQuery); q != "" {
				attrs = append(attrs, "query", q)
			}
			logger.Info("request", attrs...)
		})
	}
}

// roleRepoAdapter adapts postgres.RoleRepo to the rbac.RolePermissionRepo interface.
type roleRepoAdapter struct {
	repo *postgres.RoleRepo
}

func (a *roleRepoAdapter) ListRoles(ctx context.Context, scope string) ([]rbac.Role, error) {
	pgRoles, err := a.repo.ListRoles(ctx, scope)
	if err != nil {
		return nil, err
	}
	roles := make([]rbac.Role, len(pgRoles))
	for i, r := range pgRoles {
		roles[i] = rbac.Role{
			Value:       r.Value,
			Rank:        r.Rank,
			Permissions: r.Permissions,
		}
	}
	return roles, nil
}

// addStorageDeletionJobs registers the jobs that remove attachment objects
// from storage: the queue drain (fed by the attachments AFTER DELETE trigger),
// which deletes each object from the provider that holds it, and the orphan
// sweeper, which covers every provider. Both look providers up in the
// registry on every run, so a reload is followed.
func addStorageDeletionJobs(wm *worker.Manager, cfg *config.Config, storageMgr *storage.Manager, queue *postgres.StorageDeletionRepo) {
	wm.Add("storage_deletion", cfg.Workers.StorageDeletionInterval,
		worker.StorageDeletionJob(queue, storageMgr, worker.StorageDeletionConfig{}))
	wm.Add("storage_orphan_sweep", cfg.Workers.StorageOrphanSweepInterval,
		worker.OrphanSweepJob(storageMgr, queue, worker.OrphanSweepConfig{MinAge: cfg.Workers.StorageOrphanMinAge}))
}
