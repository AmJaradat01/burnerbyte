package webhook

import (
	"context"
	"log/slog"
	"time"
)

// secretStore is the part of *postgres.WebhookRepo PrepareSecrets uses.
type secretStore interface {
	EncryptPlaintextSecrets(ctx context.Context) (int, error)
	CountEncryptedSecrets(ctx context.Context) (int, error)
}

// PrepareSecrets runs at startup. With an encryption key it encrypts, in
// place, every signing secret still stored in plaintext; the secret values
// are unchanged, so receivers keep verifying. Without a key it warns about
// secrets that were encrypted earlier and can no longer be read, including
// ciphertext whose encryption flag was lost in a 000059 rollback: their
// deliveries are skipped, and the webhooks cannot be turned on, until the
// key is restored or the secret rotated.
// Failures are logged, never fatal; the webhook maintenance job retries the
// encryption.
func PrepareSecrets(ctx context.Context, store secretStore, encryptionEnabled bool) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if encryptionEnabled {
		// A partial failure still encrypts every other secret; n counts
		// those.
		n, err := store.EncryptPlaintextSecrets(ctx)
		if n > 0 {
			slog.Info("encrypted plaintext webhook signing secrets at rest", "count", n)
		}
		if err != nil {
			slog.Error("failed to encrypt plaintext webhook signing secrets; the webhook maintenance job will retry", "error", err)
		}
		return
	}
	n, err := store.CountEncryptedSecrets(ctx)
	if err != nil {
		slog.Error("failed to check stored webhook signing secrets", "error", err)
		return
	}
	if n > 0 {
		slog.Error("webhook signing secrets are encrypted but no encryption key is configured: their deliveries are skipped and the webhooks cannot be turned on; configure ENCRYPTION_KEY or rotate the secrets", "count", n)
	}
}
