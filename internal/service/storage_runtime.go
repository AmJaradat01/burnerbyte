package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/amjaradat01/burnerbyte/internal/cfgsync"
	"github.com/amjaradat01/burnerbyte/internal/config"
	"github.com/amjaradat01/burnerbyte/internal/netguard"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/storage"
)

// StorageRuntime is a process's view of object storage: the registry of
// connected providers, the source it loads them from and the SSRF guard
// providers added through the API are dialled under.
type StorageRuntime struct {
	Manager *storage.Manager
	Source  *StorageProviderSource
	Guard   *netguard.Guard
	rdb     *redis.Client
}

// StartStorage builds the registry from the storage_providers table, loads
// it, and keeps it current: every process (api and smtpd) reloads on the
// "storage" broadcast an owner's change publishes. A provider that cannot be
// reached at start is still registered with its error and retried on the
// next reload; it is not replaced by anything else. Only an invalid
// security.storage_allowed_cidrs is an error.
func StartStorage(ctx context.Context, cfg *config.Config, repo *postgres.StorageProviderRepo, rdb *redis.Client) (*StorageRuntime, error) {
	guard, err := netguard.NewGuard(cfg.Security.StorageAllowedCIDRs)
	if err != nil {
		return nil, fmt.Errorf("invalid security.storage_allowed_cidrs: %w", err)
	}
	if allowed := guard.Allowed(); len(allowed) > 0 {
		slog.Warn("storage providers may connect to these internal ranges (security.storage_allowed_cidrs)", "ranges", allowed)
	}
	src := NewStorageProviderSource(repo, func() config.MinIOConfig { return cfg.MinIO }, DefaultLocalStorageRoot)
	mgr := storage.NewManager(src, guard.DialContext(10*time.Second))
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := mgr.Reload(rctx); err != nil {
		// Attachments fail until a reload succeeds (the next broadcast);
		// the rest of the process runs.
		slog.Error("failed to load storage providers", "error", err)
	}
	for _, st := range mgr.Statuses() {
		if st.Err != nil {
			slog.Error("storage provider unavailable", "provider_id", st.ID, "kind", st.Kind, "name", st.Name, "active", st.Active, "error", st.Err)
		} else {
			slog.Info("storage provider loaded", "provider_id", st.ID, "kind", st.Kind, "name", st.Name, "active", st.Active)
		}
	}
	rt := &StorageRuntime{Manager: mgr, Source: src, Guard: guard, rdb: rdb}
	if rdb != nil {
		cfgsync.Subscribe(ctx, rdb, func(key string) {
			if key != cfgsync.KeyStorage {
				return
			}
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if err := mgr.Reload(rctx); err != nil {
				slog.Error("storage reload failed", "error", err)
				return
			}
			slog.Info("storage providers reloaded")
		})
	}
	return rt, nil
}

// Reload applies a provider change in this process at once and tells every
// other process to do the same.
func (rt *StorageRuntime) Reload(ctx context.Context) error {
	if err := rt.Manager.Reload(ctx); err != nil {
		slog.Error("storage reload failed", "error", err)
	}
	if rt.rdb == nil {
		return nil
	}
	return cfgsync.Publish(ctx, rt.rdb, cfgsync.KeyStorage)
}
