package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
)

// webhookSecretStore is the part of *postgres.WebhookRepo the maintenance
// job uses.
type webhookSecretStore interface {
	EncryptPlaintextSecrets(ctx context.Context) (int, error)
	ClearExpiredPreviousSecrets(ctx context.Context) (int64, error)
}

// WebhookMaintenanceJob looks after stored webhook signing secrets:
//
//   - it encrypts any secret still stored in plaintext (written before
//     encryption.key was set, or by an older replica during a rolling
//     upgrade); a no-op without a key;
//   - it removes previous secrets whose rotation overlap window has ended.
//
// It replaces the old webhook_retry job, which reset failure_count every run
// and so made a dead endpoint look healthy until it was auto-disabled. It
// runs on workers.webhook_retry_interval, whose name is kept so existing
// configuration still applies. Both steps run even if one fails.
func WebhookMaintenanceJob(store webhookSecretStore) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		var errs []error
		if n, err := store.EncryptPlaintextSecrets(ctx); err != nil {
			errs = append(errs, fmt.Errorf("encrypt webhook secrets: %w", err))
		} else if n > 0 {
			slog.Info("webhook maintenance: encrypted plaintext signing secrets", "count", n)
		}
		if n, err := store.ClearExpiredPreviousSecrets(ctx); err != nil {
			errs = append(errs, fmt.Errorf("clear expired webhook secrets: %w", err))
		} else if n > 0 {
			slog.Info("webhook maintenance: retired previous signing secrets after their overlap window", "count", n)
		}
		return errors.Join(errs...)
	}
}
