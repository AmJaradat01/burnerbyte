package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

const testEncKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

func seedWebhookTeam(t *testing.T, pool *pgxpool.Pool) (teamID, userID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	orgID := seedOrg(t, pool)
	userID, teamID = uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'U',true)`,
		userID, "whs-"+userID.String()[:8]+"@x.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`,
		teamID, orgID, "t-"+teamID.String()[:8]); err != nil {
		t.Fatal(err)
	}
	return teamID, userID
}

func storedSecret(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) (secret string, encrypted bool, prev *string, prevEnc bool) {
	t.Helper()
	if err := pool.QueryRow(context.Background(),
		`SELECT secret, secret_encrypted, previous_secret, previous_secret_encrypted FROM webhooks WHERE id = $1`, id).
		Scan(&secret, &encrypted, &prev, &prevEnc); err != nil {
		t.Fatal(err)
	}
	return
}

// Secrets are encrypted at rest when a key is configured and read back in
// plaintext; a plaintext row written without a key is encrypted in place
// with the same value, so existing receivers keep verifying.
func TestIntegration_WebhookSecretEncryption(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	enc, err := appcrypto.NewEncryptor(testEncKey)
	if err != nil {
		t.Fatal(err)
	}
	teamID, userID := seedWebhookTeam(t, pool)
	plainRepo := NewWebhookRepo(pool)
	encRepo := NewWebhookRepo(pool).WithEncryptor(enc)

	// Created without a key (an older release, or before the key was set).
	legacy := &domain.Webhook{ID: uuid.New(), TeamID: teamID, CreatedBy: userID, URL: "https://example.test/a", Secret: "legacy-secret", Events: []string{"email.received"}, Active: true}
	if err := plainRepo.Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if s, e, _, _ := storedSecret(t, pool, legacy.ID); s != "legacy-secret" || e {
		t.Fatalf("no key: stored %q encrypted=%v, want plaintext", s, e)
	}
	// Readable with a key before migration (flagged plaintext).
	if got, _ := encRepo.GetByID(ctx, legacy.ID); got.Secret != "legacy-secret" {
		t.Fatalf("plaintext row read as %q", got.Secret)
	}

	// Created with a key.
	fresh := &domain.Webhook{ID: uuid.New(), TeamID: teamID, CreatedBy: userID, URL: "https://example.test/b", Secret: "fresh-secret", Events: []string{"email.received"}, Active: true}
	if err := encRepo.Create(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if s, e, _, _ := storedSecret(t, pool, fresh.ID); !e || strings.Contains(s, "fresh-secret") {
		t.Fatalf("with key: stored %q encrypted=%v, want ciphertext", s, e)
	}
	if got, _ := encRepo.GetByID(ctx, fresh.ID); got.Secret != "fresh-secret" || got.SecretUnavailable {
		t.Fatalf("encrypted row read as %q (unavailable=%v)", got.Secret, got.SecretUnavailable)
	}

	// In-place migration, idempotent.
	n, err := encRepo.EncryptPlaintextSecrets(ctx)
	if err != nil || n < 1 {
		t.Fatalf("encrypt plaintext: n=%d err=%v", n, err)
	}
	if s, e, _, _ := storedSecret(t, pool, legacy.ID); !e || s == "legacy-secret" {
		t.Fatalf("legacy row not encrypted: %q %v", s, e)
	}
	if got, _ := encRepo.GetByID(ctx, legacy.ID); got.Secret != "legacy-secret" {
		t.Fatalf("migrated secret changed value: %q", got.Secret)
	}
	if n, err := encRepo.EncryptPlaintextSecrets(ctx); err != nil {
		t.Fatal(err)
	} else {
		// Other tests' rows may be migrated too, but ours never twice.
		if s, _, _, _ := storedSecret(t, pool, legacy.ID); s == "" {
			t.Fatalf("second run broke the row (n=%d)", n)
		}
	}
	if got, _ := encRepo.GetByID(ctx, legacy.ID); got.Secret != "legacy-secret" {
		t.Fatalf("second run changed the secret: %q", got.Secret)
	}

	// Without the key an encrypted secret is unavailable, but the webhook
	// is still readable (to list, edit, delete or rotate it).
	got, err := plainRepo.GetByID(ctx, fresh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.SecretUnavailable || got.Secret != "" {
		t.Fatalf("no key: secret=%q unavailable=%v", got.Secret, got.SecretUnavailable)
	}
	if c, err := plainRepo.CountEncryptedSecrets(ctx); err != nil || c < 2 {
		t.Fatalf("count encrypted = %d, %v", c, err)
	}
	if _, err := plainRepo.openSecret("zz", true); !errors.Is(err, ErrWebhookSecretUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

// Rotation with an overlap keeps the old secret for signing until the window
// ends; without one, the old secret is gone at once.
func TestIntegration_WebhookSecretRotation(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	enc, _ := appcrypto.NewEncryptor(testEncKey)
	repo := NewWebhookRepo(pool).WithEncryptor(enc)
	teamID, userID := seedWebhookTeam(t, pool)
	wh := &domain.Webhook{ID: uuid.New(), TeamID: teamID, CreatedBy: userID, URL: "https://example.test/r", Secret: "first", Events: []string{"email.received"}, Active: true}
	if err := repo.Create(ctx, wh); err != nil {
		t.Fatal(err)
	}

	rotated, err := repo.RotateSecret(ctx, wh.ID, "second", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Secret != "second" || rotated.PreviousSecret != "first" || rotated.PreviousSecretExpiresAt == nil || rotated.SecretRotatedAt == nil {
		t.Fatalf("after overlap rotation: %+v", rotated)
	}
	if d := time.Until(*rotated.PreviousSecretExpiresAt); d < 59*time.Minute || d > 61*time.Minute {
		t.Fatalf("overlap ends in %v, want ~1h", d)
	}
	if _, _, prev, prevEnc := storedSecret(t, pool, wh.ID); prev == nil || !prevEnc || strings.Contains(*prev, "first") {
		t.Fatalf("previous secret not kept encrypted: %v %v", prev, prevEnc)
	}
	active, err := repo.ListActiveByTeamAndEvent(ctx, teamID, "email.received")
	if err != nil || len(active) != 1 || active[0].PreviousSecret != "first" {
		t.Fatalf("dispatcher view: %+v err=%v", active, err)
	}

	// The window ends: reads stop returning the previous secret, and the
	// maintenance job removes it.
	if _, err := pool.Exec(ctx, `UPDATE webhooks SET previous_secret_expires_at = NOW() - interval '1 second' WHERE id = $1`, wh.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByID(ctx, wh.ID); got.PreviousSecret != "" || got.PreviousSecretExpiresAt != nil {
		t.Fatalf("expired previous secret still returned: %+v", got)
	}
	if n, err := repo.ClearExpiredPreviousSecrets(ctx); err != nil || n < 1 {
		t.Fatalf("clear expired: n=%d err=%v", n, err)
	}
	if _, _, prev, _ := storedSecret(t, pool, wh.ID); prev != nil {
		t.Fatal("expired previous secret still stored")
	}

	// No overlap: the old secret is dropped at once.
	rotated, err = repo.RotateSecret(ctx, wh.ID, "third", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Secret != "third" || rotated.PreviousSecret != "" || rotated.PreviousSecretExpiresAt != nil {
		t.Fatalf("after immediate rotation: %+v", rotated)
	}
	if _, err := repo.RotateSecret(ctx, uuid.New(), "x", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
}

// failure_count is a lifetime total; consecutive_failures is the streak a
// success resets.
func TestIntegration_WebhookFailureCountIsLifetime(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewWebhookRepo(pool)
	teamID, userID := seedWebhookTeam(t, pool)
	wh := &domain.Webhook{ID: uuid.New(), TeamID: teamID, CreatedBy: userID, URL: "https://example.test/f", Secret: "s", Events: []string{"email.received"}, Active: true}
	if err := repo.Create(ctx, wh); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, _, err := repo.RecordDeliveryFailure(ctx, wh.ID, 500, 20, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.RecordDeliverySuccess(ctx, wh.ID, 200); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.RecordDeliveryFailure(ctx, wh.ID, 500, 20, "x"); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.GetByID(ctx, wh.ID)
	if got.FailureCount != 4 || got.ConsecutiveFailures != 1 {
		t.Fatalf("failure_count=%d consecutive=%d, want 4 and 1", got.FailureCount, got.ConsecutiveFailures)
	}
}
