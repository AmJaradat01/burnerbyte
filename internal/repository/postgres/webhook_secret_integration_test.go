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
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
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
	sweeplock.Exclusive(t, pool)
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

// One value that cannot be encrypted must not leave the others in plaintext,
// and a value that is already ciphertext (its flag lost to a rollback of
// 000059 by v1.27.1 or earlier) is flagged, never encrypted a second time.
func TestIntegration_EncryptPlaintextSecretsIsPerRow(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	enc, err := appcrypto.NewEncryptor(testEncKey)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := appcrypto.NewEncryptor("1f1e1d1c1b1a191817161514131211100f0e0d0c0b0a09080706050403020100")
	if err != nil {
		t.Fatal(err)
	}
	repo := NewWebhookRepo(pool).WithEncryptor(enc)
	teamID, userID := seedWebhookTeam(t, pool)

	// insert stores a row as-is, flagged as plaintext. Rows are processed
	// in id order, so the bad one gets the lowest id and comes first.
	insert := func(id uuid.UUID, stored string) {
		t.Helper()
		if _, err := pool.Exec(ctx,
			`INSERT INTO webhooks (id, team_id, created_by, url, secret, secret_encrypted, events, active)
			 VALUES ($1,$2,$3,'https://example.test/p',$4,FALSE,'["email.received"]'::jsonb,TRUE)`,
			id, teamID, userID, stored); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM webhooks WHERE id=$1`, id) })
	}
	const plainSecret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const sealedSecret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	// Sealed with a key that is not the configured one: it cannot be told
	// from a plaintext secret, and encrypting it again overflows the column.
	foreign, err := otherKey.Encrypt(plainSecret)
	if err != nil {
		t.Fatal(err)
	}
	bad := uuid.MustParse("00000000-0000-4000-8000-" + uuid.New().String()[24:])
	insert(bad, foreign)

	plain := uuid.New()
	insert(plain, plainSecret)

	ciphertext, err := enc.Encrypt(sealedSecret)
	if err != nil {
		t.Fatal(err)
	}
	lostFlag := uuid.New()
	insert(lostFlag, ciphertext)

	n, err := repo.EncryptPlaintextSecrets(ctx)
	if err == nil || !strings.Contains(err.Error(), "could not be encrypted") {
		t.Fatalf("err = %v, want the failed row reported", err)
	}
	if n < 2 {
		t.Fatalf("n = %d, want the two good rows (and any other plaintext rows) counted", n)
	}

	if s, e, _, _ := storedSecret(t, pool, bad); e || s != foreign {
		t.Fatalf("bad row changed: encrypted=%v len=%d", e, len(s))
	}
	if s, e, _, _ := storedSecret(t, pool, plain); !e || s == plainSecret {
		t.Fatalf("plaintext row after a failing row: encrypted=%v", e)
	}
	if got, err := repo.GetByID(ctx, plain); err != nil || got.Secret != plainSecret {
		t.Fatalf("plaintext row reads as %q (%v)", got.Secret, err)
	}
	if s, e, _, _ := storedSecret(t, pool, lostFlag); !e || s != ciphertext {
		t.Fatalf("already-encrypted row: encrypted=%v, stored value changed=%v (len %d -> %d)", e, s != ciphertext, len(ciphertext), len(s))
	}
	if got, err := repo.GetByID(ctx, lostFlag); err != nil || got.Secret != sealedSecret || got.SecretUnavailable {
		t.Fatalf("already-encrypted row reads as %d chars (%v)", len(got.Secret), err)
	}

	// The next run retries only the bad row and fails the same way, without
	// touching the others.
	if _, err := repo.EncryptPlaintextSecrets(ctx); err == nil {
		t.Fatal("second run: the bad row was not reported again")
	}
	if s, _, _, _ := storedSecret(t, pool, lostFlag); s != ciphertext {
		t.Fatal("second run re-encrypted a sealed value")
	}
}

// Rotation with an overlap keeps the old secret for signing until the window
// ends; without one, the old secret is gone at once.
func TestIntegration_WebhookSecretRotation(t *testing.T) {
	pool := testPool(t)
	sweeplock.Exclusive(t, pool)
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
	sweeplock.Shared(t, pool)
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

// insertStoredWebhook stores a webhook row with its secret exactly as given,
// flagged as plaintext, as a 000059 rollback and re-upgrade left it.
func insertStoredWebhook(t *testing.T, pool *pgxpool.Pool, teamID, userID uuid.UUID, stored string, active bool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO webhooks (id, team_id, created_by, url, secret, secret_encrypted, events, active)
		 VALUES ($1,$2,$3,'https://example.test/m',$4,FALSE,'["email.received"]'::jsonb,$5)`,
		id, teamID, userID, stored, active); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM webhooks WHERE id=$1`, id) })
	return id
}

// A secret flagged as plaintext that is really ciphertext (its flag lost in
// a 000059 rollback) is never used to sign. Without a key, or with a key
// that does not open it, it reads as unavailable; with the key that sealed
// it, it reads as the real secret. A genuine plaintext secret is never taken
// for ciphertext: secrets are 64 hex characters, sealed ones 184.
func TestIntegration_WebhookSecretMisflaggedCiphertext(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	enc, err := appcrypto.NewEncryptor(testEncKey)
	if err != nil {
		t.Fatal(err)
	}
	other, err := appcrypto.NewEncryptor(strings.Repeat("5a", 32))
	if err != nil {
		t.Fatal(err)
	}
	teamID, userID := seedWebhookTeam(t, pool)
	plainRepo := NewWebhookRepo(pool)
	encRepo := NewWebhookRepo(pool).WithEncryptor(enc)
	otherRepo := NewWebhookRepo(pool).WithEncryptor(other)

	const realSecret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	sealed, err := enc.Encrypt(realSecret)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed) != 184 {
		t.Fatalf("sealed secret is %d characters, want 184", len(sealed))
	}
	before, err := plainRepo.CountEncryptedSecrets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	misflagged := insertStoredWebhook(t, pool, teamID, userID, sealed, true)
	genuine := insertStoredWebhook(t, pool, teamID, userID, "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210", true)

	// No key: unavailable, and counted among the secrets that need one.
	got, err := plainRepo.GetByID(ctx, misflagged)
	if err != nil || !got.SecretUnavailable || got.Secret != "" {
		t.Fatalf("without a key: unavailable=%v secret=%q err=%v", got.SecretUnavailable, got.Secret, err)
	}
	if got, err := plainRepo.GetByID(ctx, genuine); err != nil || got.SecretUnavailable || len(got.Secret) != WebhookSecretLen {
		t.Fatalf("genuine plaintext secret: unavailable=%v len=%d err=%v", got.SecretUnavailable, len(got.Secret), err)
	}
	// The count is global and other packages' tests add webhooks to the
	// same database in parallel, so check the two rows against the
	// count's own predicate and the total only as a lower bound.
	for id, want := range map[uuid.UUID]bool{misflagged: true, genuine: false} {
		var counted bool
		if err := pool.QueryRow(ctx,
			`SELECT secret_encrypted OR secret ~ $1 FROM webhooks WHERE id = $2`,
			sealedSecretPattern, id).Scan(&counted); err != nil {
			t.Fatal(err)
		}
		if counted != want {
			t.Fatalf("webhook %s counted as encrypted = %v, want %v", id, counted, want)
		}
	}
	if after, err := plainRepo.CountEncryptedSecrets(ctx); err != nil || after < before+1 {
		t.Fatalf("CountEncryptedSecrets = %d (%v), want at least %d", after, err, before+1)
	}
	// The dispatcher's read reports it too, so the delivery is skipped.
	active, err := plainRepo.ListActiveByTeamAndEvent(ctx, teamID, "email.received")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range active {
		if w.ID == misflagged && (!w.SecretUnavailable || w.Secret != "") {
			t.Fatalf("dispatcher view of the misflagged webhook: %+v", w)
		}
	}

	// The key that sealed it opens it; another key does not.
	if got, err := encRepo.GetByID(ctx, misflagged); err != nil || got.SecretUnavailable || got.Secret != realSecret {
		t.Fatalf("with its key: unavailable=%v err=%v", got.SecretUnavailable, err)
	}
	if got, err := otherRepo.GetByID(ctx, misflagged); err != nil || !got.SecretUnavailable || got.Secret != "" {
		t.Fatalf("with another key: unavailable=%v secret len=%d err=%v", got.SecretUnavailable, len(got.Secret), err)
	}

	// A misflagged previous secret does not sign the overlap either.
	if _, err := pool.Exec(ctx,
		`UPDATE webhooks SET previous_secret = $2, previous_secret_encrypted = FALSE, previous_secret_expires_at = NOW() + interval '1 hour'
		 WHERE id = $1`, genuine, sealed); err != nil {
		t.Fatal(err)
	}
	if got, err := plainRepo.GetByID(ctx, genuine); err != nil || got.PreviousSecret != "" {
		t.Fatalf("misflagged previous secret returned: %q (%v)", got.PreviousSecret, err)
	}

	// Rotation replaces it with a readable plaintext secret and clears the
	// state.
	rotated, err := plainRepo.RotateSecret(ctx, misflagged, "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.SecretUnavailable || rotated.Secret != "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789" {
		t.Fatalf("after rotation: unavailable=%v secret=%q", rotated.SecretUnavailable, rotated.Secret)
	}
	if got, err := plainRepo.GetByID(ctx, misflagged); err != nil || got.SecretUnavailable {
		t.Fatalf("re-read after rotation: unavailable=%v err=%v", got.SecretUnavailable, err)
	}
}

// Without a key a plaintext secret is stored as-is, so one of the sealed
// shape would read back as unavailable. The server never generates one, and
// the repository refuses to store it.
func TestIntegration_WebhookSecretRefusesSealedShapedPlaintext(t *testing.T) {
	pool := testPool(t)
	sweeplock.Shared(t, pool)
	ctx := context.Background()
	teamID, userID := seedWebhookTeam(t, pool)
	repo := NewWebhookRepo(pool)
	shaped := strings.Repeat("ab", 92)
	w := &domain.Webhook{ID: uuid.New(), TeamID: teamID, CreatedBy: userID, URL: "https://example.test/s", Secret: shaped, Events: []string{"email.received"}, Active: true}
	if err := repo.Create(ctx, w); err == nil {
		t.Fatal("created a webhook with a plaintext secret shaped like ciphertext")
	}
	w.Secret = strings.Repeat("ab", 32)
	if err := repo.Create(ctx, w); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM webhooks WHERE id=$1`, w.ID) })
	if _, err := repo.RotateSecret(ctx, w.ID, shaped, 0); err == nil {
		t.Fatal("rotated to a plaintext secret shaped like ciphertext")
	}
}
