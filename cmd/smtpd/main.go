package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/audit"
	"github.com/amjaradat01/burnerbyte/internal/bgtask"
	"github.com/amjaradat01/burnerbyte/internal/cfgsync"
	"github.com/amjaradat01/burnerbyte/internal/config"
	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/outbox"
	"github.com/amjaradat01/burnerbyte/internal/realtime"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	redisrepo "github.com/amjaradat01/burnerbyte/internal/repository/redis"
	"github.com/amjaradat01/burnerbyte/internal/service"
	"github.com/amjaradat01/burnerbyte/internal/smtp"
	"github.com/amjaradat01/burnerbyte/internal/storage"
	"github.com/amjaradat01/burnerbyte/internal/webhook"
)

// Version is stamped at build time via -ldflags "-X main.Version=...".
var Version = "dev"

func main() {
	// -healthcheck turns the binary into its own container probe: the runtime
	// image has no SMTP client, and a bare TCP check passes even when the
	// listener accepts but never greets. Exit 0 healthy, 1 otherwise.
	healthcheck := flag.Bool("healthcheck", false, "probe the local SMTP listener for a 220 greeting and exit")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	if *healthcheck {
		addr, err := healthcheckAddr(cfg.SMTP.Listen)
		if err == nil {
			err = probeSMTP(addr, healthcheckTimeout)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "unhealthy:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	// Logger
	logLevel := slog.LevelInfo
	if cfg.Logging.Level == "debug" {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Database
	pool, err := database.NewPostgres(ctx, cfg.Database)
	if err != nil {
		slog.Error("failed to connect to postgres", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	// Redis
	rdb, err := database.NewRedis(ctx, cfg.Redis)
	if err != nil {
		slog.Error("failed to connect to redis", "error", err)
		os.Exit(1)
	}
	defer rdb.Close() //nolint:errcheck

	// Repositories
	inboxRepoPG := postgres.NewInboxRepo(pool)
	emailRepo := postgres.NewEmailRepo(pool)
	domainRepo := postgres.NewDomainRepo(pool)
	assignmentRepo := postgres.NewDomainAssignmentRepo(pool)
	webhookRepo := postgres.NewWebhookRepo(pool)
	attachmentRepo := postgres.NewAttachmentRepo(pool)
	orgRepo := postgres.NewOrgRepo(pool)
	inboxRepoRedis := redisrepo.NewInboxRepo(rdb)

	// Encryption at rest: the same key as the api, so webhook signing secrets
	// and the encrypted storage settings the api wrote can be read here.
	sysConfigRepo := postgres.NewSystemConfigRepo(pool)
	enc, err := appcrypto.NewEncryptor(cfg.Encryption.Key)
	if err != nil {
		slog.Error("invalid encryption key", "error", err)
		os.Exit(1)
	}
	if enc != nil {
		sysConfigRepo.WithEncryptor(enc)
		webhookRepo.WithEncryptor(enc)
	} else {
		slog.Warn("encryption key not set: webhook signing secrets and sensitive configuration are read and written UNENCRYPTED; set encryption.key to the api's key")
	}

	// Load runtime configs from DB (overrides config.yaml/env for storage)
	cfg.LoadFromDB(ctx, sysConfigRepo)

	// Object storage with a hot-swappable backend (Manager). The admin storage
	// editor (in the api process) broadcasts a reload over Redis; this process
	// subscribes and rebuilds its client live, so incoming-mail attachments keep
	// going to the same place the api serves them from. Optional: attachments are
	// disabled when no backend is available.
	var storageBackend storage.Backend
	s3Client, err := storage.NewS3(ctx, cfg.MinIO)
	if err != nil {
		slog.Warn("minio unavailable, using local filesystem for attachments", "error", err)
		localFS, fsErr := storage.NewLocalFS("./data/attachments", cfg.Server.BaseURL+"/api/v1/files")
		if fsErr == nil {
			storageBackend = localFS
			slog.Info("attachments enabled via local filesystem")
		}
	} else {
		storageBackend = s3Client
	}
	var attachmentSvc *service.AttachmentService
	if storageBackend != nil {
		storageMgr := storage.NewManager(storageBackend)
		storageMgr.SetBucket(cfg.MinIO.Bucket)
		attachmentSvc = service.NewAttachmentService(attachmentRepo, emailRepo, inboxRepoPG, storageMgr, cfg.MinIO, cfg.Defaults.MaxAttachmentSizeMB, cfg.Defaults.PresignedURLTTL)
		attachmentSvc.SetMaxSizeMBSource(func() int { return cfg.RuntimeDefaults().MaxAttachmentSizeMB })
		cfgsync.Subscribe(ctx, rdb, func(key string) {
			if key != "storage" {
				return
			}
			var sc config.MinIOConfig
			if err := sysConfigRepo.Get(ctx, "storage", &sc); err != nil {
				slog.Error("storage reload: failed to load config", "error", err)
				return
			}
			if err := storageMgr.Reload(ctx, sc); err != nil {
				slog.Error("storage reload failed", "error", err)
				return
			}
			slog.Info("storage backend reloaded", "endpoint", sc.Endpoint, "bucket", sc.Bucket)
		})
	}
	settingsResolver := service.NewSettingsResolver(assignmentRepo, domainRepo, orgRepo, cfg.Defaults)

	// SMTP components
	publisher := realtime.NewPublisher(rdb)
	router := smtp.NewRouter(domainRepo, inboxRepoRedis, inboxRepoPG)
	webhookGuard, err := netguard.NewGuard(cfg.Security.WebhookAllowedCIDRs)
	if err != nil {
		slog.Error("invalid security.webhook_allowed_cidrs", "error", err)
		os.Exit(1)
	}
	if allowed := webhookGuard.Allowed(); len(allowed) > 0 {
		slog.Warn("webhooks may deliver to these internal ranges (security.webhook_allowed_cidrs)", "ranges", allowed)
	}
	dispatcher := webhook.NewDispatcher(webhookRepo, cfg.Defaults.WebhookTimeout, cfg.Defaults.WebhookMaxRetries,
		webhook.WithDisableAfter(cfg.Defaults.WebhookDisableAfter), webhook.WithNetGuard(webhookGuard),
		webhook.WithWorkers(cfg.Defaults.WebhookWorkers), webhook.WithQueueSize(cfg.Defaults.WebhookQueueSize))
	auditRepo := postgres.NewAuditRepo(pool)
	auditSvc := service.NewAuditService(auditRepo)
	auditRec := audit.NewRecorder(auditSvc)
	limits := smtp.LimitsFromConfig(cfg.SMTP)
	// Pass an explicit nil interface when attachments are disabled, so the
	// handler's nil check works (a nil *AttachmentService in the interface
	// would not compare equal to nil).
	var attachmentStorer smtp.AttachmentStorer
	if attachmentSvc != nil {
		attachmentStorer = attachmentSvc
	}
	handler := smtp.NewHandler(inboxRepoPG, inboxRepoRedis, emailRepo, assignmentRepo, dispatcher, nil, nil, attachmentStorer, settingsResolver, publisher, auditRec)
	handler.SetSPFChecker(smtp.NewSPFChecker(nil, limits.SPFTimeout, limits.SPFCacheSize, limits.SPFCacheTTL))
	handler.SetInboxLimits(limits.MaxEmailsPerInbox, limits.MaxInboxBytes)
	// The event outbox: each stored email's webhook, audit and realtime
	// events are recorded with it and performed right after the commit;
	// this worker repeats whatever a crash or an outage left undone. Every
	// replica runs one; they share the table without taking the same row.
	// The lease outlasts a webhook delivery's retries, so a delivery still
	// in progress is not started twice.
	events := handler.EnableOutbox(postgres.NewOutboxRepo(pool), outbox.Config{
		Interval:  cfg.Workers.OutboxInterval,
		BatchSize: cfg.Workers.OutboxBatchSize,
		MaxAge:    cfg.Workers.OutboxMaxAge,
		Lease:     dispatcher.Budget() + time.Minute,
	})
	outboxDone := make(chan struct{})
	go func() {
		defer close(outboxDone)
		events.Start(ctx)
	}()
	// Each stored email records its analytics counts with it; this folds
	// them into the counters and rollups moments later.
	foldDone := make(chan struct{})
	go func() {
		defer close(foldDone)
		handler.RunCountFolder(ctx, postgres.NewCounterRepo(pool), cfg.Workers.OutboxInterval)
	}()
	router.SetQuota(emailRepo, limits.MaxEmailsPerInbox, limits.MaxInboxBytes)
	server := smtp.NewServer(cfg.SMTP, handler)
	listener := smtp.NewListener(server, router)

	// Start the processing worker pool. It first re-queues anything left in
	// the spool by a previous run.
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		server.Start(ctx) //nolint:errcheck
	}()

	// Start the TCP listener.
	go func() {
		if err := listener.ListenAndServe(ctx, cfg.SMTP.Listen); err != nil {
			slog.Error("smtp listener error", "error", err)
			cancel()
		}
	}()

	slog.Info("smtpd started",
		"version", Version,
		"listen", cfg.SMTP.Listen,
		"hostname", cfg.SMTP.Hostname,
		"max_size", cfg.SMTP.MaxSize,
		"workers", cfg.SMTP.Workers,
		"queue_size", cfg.SMTP.QueueSize,
	)

	// Wait for shutdown signal or context cancellation.
	done := make(chan os.Signal, 1)
	signal.Notify(done, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-done:
	case <-ctx.Done():
	}

	slog.Info("smtpd shutting down")
	cancel()
	// Let workers finish the message they are storing; anything not yet
	// processed stays in the spool for the next start.
	select {
	case <-serverDone:
	case <-time.After(30 * time.Second):
		slog.Warn("smtpd: workers did not finish within 30s; unprocessed mail remains spooled")
	}
	<-outboxDone
	<-foldDone
	// Webhook deliveries for mail already stored run in background tasks; let
	// them finish (or record that they were cut short) before the database
	// pool closes.
	drainCtx, drainCancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
	defer drainCancel()
	if err := bgtask.Shutdown(drainCtx); err != nil {
		slog.Warn("smtpd: background tasks abandoned", "error", err)
	}
	slog.Info("smtpd stopped")
}
