package webhook

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/domain"
	"github.com/amjaradat01/burnerbyte/internal/repository/postgres"
	"github.com/amjaradat01/burnerbyte/internal/testutil/sweeplock"
)

// Rolling 000059 back and forward again must leave every webhook able to
// sign with its real secret. Up to v1.27.1 the down migration dropped
// secret_encrypted, so the next up read every ciphertext as a plaintext
// secret: deliveries were signed with the ciphertext, and the at-rest
// encryption pass tried to encrypt it again, overflowed the column and
// stopped.
//
// The test runs the migration files themselves inside a transaction that is
// rolled back, so the shared test database is left as it was.
func TestIntegration_WebhookSecretMigrationRoundTrip(t *testing.T) {
	pool := migrationTestPool(t)
	sweeplock.Exclusive(t, pool)
	ctx := context.Background()
	enc, err := appcrypto.NewEncryptor("000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if err != nil {
		t.Fatal(err)
	}
	up := readMigration(t, "000059_webhook_secret_encryption.up.sql")
	down := readMigration(t, "000059_webhook_secret_encryption.down.sql")

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// ALTER TABLE webhooks waits for other sessions using the table; don't
	// wait forever.
	mustExec(t, tx, `SET LOCAL lock_timeout = '20s'`)

	// Receiver: every delivery must verify against the webhook's real
	// plaintext secret.
	var mu sync.Mutex
	secrets := map[string]string{} // webhook id -> plaintext secret
	verified := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		id := r.URL.Query().Get("id")
		mu.Lock()
		secret := secrets[id]
		verified[id] = VerifyV1(r.Header.Get(HeaderSignatureV1), r.Header.Get(HeaderTimestamp), body, secret, 5*time.Minute, time.Now()) &&
			r.Header.Get(HeaderSignature) == sign(body, secret)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	orgID, userID, teamID := uuid.New(), uuid.New(), uuid.New()
	mustExec(t, tx, `INSERT INTO organizations (id, name, slug, settings) VALUES ($1,$2,$3,'{}'::jsonb)`,
		orgID, "Mig "+orgID.String()[:8], "mig-"+orgID.String()[:8])
	mustExec(t, tx, `INSERT INTO users (id, email, display_name, email_verified) VALUES ($1,$2,'M',true)`,
		userID, "mig-"+userID.String()[:8]+"@x.test")
	mustExec(t, tx, `INSERT INTO teams (id, org_id, name, slug, settings) VALUES ($1,$2,'T',$3,'{}'::jsonb)`,
		teamID, orgID, "mig-"+teamID.String()[:8])

	encRepo := postgres.NewWebhookRepo(tx).WithEncryptor(enc)
	plainRepo := postgres.NewWebhookRepo(tx)
	newHook := func(repo *postgres.WebhookRepo) uuid.UUID {
		t.Helper()
		id := uuid.New()
		secret := randomSecret(t)
		mu.Lock()
		secrets[id.String()] = secret
		mu.Unlock()
		if err := repo.Create(ctx, &domain.Webhook{ID: id, TeamID: teamID, CreatedBy: userID,
			URL: srv.URL + "/?id=" + id.String(), Secret: secret, Events: []string{"email.received"}, Active: true}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	sealed := newHook(encRepo)  // encrypted at rest
	plain := newHook(plainRepo) // written before a key was configured
	ids := []uuid.UUID{sealed, plain}

	// --- Roll back to 000058 and forward again with this release's files.
	mustExec(t, tx, down)
	if !columnExists(t, tx, "secret_encrypted") || columnExists(t, tx, "previous_secret") {
		t.Fatal("down migration must keep secret_encrypted and drop the rotation columns")
	}
	if active, reason := hookState(t, tx, sealed); active || reason == "" {
		t.Fatalf("encrypted webhook after down: active=%v reason=%q, want deactivated with a reason", active, reason)
	}
	if active, _ := hookState(t, tx, plain); !active {
		t.Fatal("plaintext webhook was deactivated by the down migration")
	}
	// The older release creates webhooks without naming secret_encrypted.
	legacy, legacySecret := uuid.New(), randomSecret(t)
	mu.Lock()
	secrets[legacy.String()] = legacySecret
	mu.Unlock()
	mustExec(t, tx, `INSERT INTO webhooks (id, team_id, created_by, url, secret, events, active) VALUES ($1,$2,$3,$4,$5,$6,TRUE)`,
		legacy, teamID, userID, srv.URL+"/?id="+legacy.String(), legacySecret, []string{"email.received"})
	ids = append(ids, legacy)

	mustExec(t, tx, up)
	reactivate(t, tx, ids...)
	if _, err := encRepo.EncryptPlaintextSecrets(ctx); err != nil {
		// Rows of other tests are visible too; ours are checked below.
		t.Logf("EncryptPlaintextSecrets: %v", err)
	}
	assertSecrets(t, tx, encRepo, ids, secrets)
	deliverAll(t, encRepo, teamID, len(ids), &mu, verified)

	// --- A database rolled back by v1.27.1 or earlier lost the flags (its
	// down dropped the column). The next up must not leave the ciphertext in
	// service, and must not encrypt it a second time.
	mustExec(t, tx, down)
	mustExec(t, tx, `ALTER TABLE webhooks DROP COLUMN secret_encrypted`)
	mustExec(t, tx, up)
	reactivate(t, tx, ids...)
	before := map[uuid.UUID]string{}
	for _, id := range ids {
		var stored string
		var flagged bool
		if err := tx.QueryRow(ctx, `SELECT secret, secret_encrypted FROM webhooks WHERE id=$1`, id).Scan(&stored, &flagged); err != nil {
			t.Fatal(err)
		}
		if flagged {
			t.Fatalf("%s: flag survived a dropped column", id)
		}
		before[id] = stored
	}
	n, err := encRepo.EncryptPlaintextSecrets(ctx)
	if err != nil {
		t.Logf("EncryptPlaintextSecrets: %v", err)
	}
	if n < len(ids) {
		t.Fatalf("EncryptPlaintextSecrets secured %d values, want at least %d", n, len(ids))
	}
	for _, id := range ids {
		var stored string
		if err := tx.QueryRow(ctx, `SELECT secret FROM webhooks WHERE id=$1`, id).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored != before[id] {
			t.Fatalf("%s: ciphertext was encrypted again (%d -> %d chars)", id, len(before[id]), len(stored))
		}
	}
	assertSecrets(t, tx, encRepo, ids, secrets)
	mu.Lock()
	clear(verified)
	mu.Unlock()
	deliverAll(t, encRepo, teamID, len(ids), &mu, verified)
}

func migrationTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run the migration round-trip test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Skipf("integration test DB unavailable (%v)", err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		t.Skipf("integration test DB not reachable (%v)", err)
	}
	t.Cleanup(pool.Close)
	var version int
	var dirty bool
	if err := pool.QueryRow(context.Background(), `SELECT version, dirty FROM schema_migrations`).Scan(&version, &dirty); err != nil {
		t.Fatalf("read schema version: %v", err)
	}
	if dirty || version < 59 {
		t.Fatalf("test database is at migration %d (dirty=%v); migrate it up first", version, dirty)
	}
	return pool
}

func readMigration(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustExec(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec: %v\n%s", err, sql)
	}
}

func columnExists(t *testing.T, tx pgx.Tx, column string) bool {
	t.Helper()
	var ok bool
	if err := tx.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'webhooks' AND column_name = $1)`,
		column).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func hookState(t *testing.T, tx pgx.Tx, id uuid.UUID) (active bool, reason string) {
	t.Helper()
	var r *string
	if err := tx.QueryRow(context.Background(), `SELECT active, disabled_reason FROM webhooks WHERE id=$1`, id).Scan(&active, &r); err != nil {
		t.Fatal(err)
	}
	if r != nil {
		reason = *r
	}
	return active, reason
}

// reactivate does what the down migration's reason tells an operator to do
// after upgrading again.
func reactivate(t *testing.T, tx pgx.Tx, ids ...uuid.UUID) {
	t.Helper()
	for _, id := range ids {
		mustExec(t, tx, `UPDATE webhooks SET active = TRUE, disabled_reason = NULL, disabled_at = NULL WHERE id = $1`, id)
	}
}

// assertSecrets checks that every webhook reads back with its real secret
// and that the secret is encrypted at rest.
func assertSecrets(t *testing.T, tx pgx.Tx, repo *postgres.WebhookRepo, ids []uuid.UUID, secrets map[string]string) {
	t.Helper()
	for _, id := range ids {
		want := secrets[id.String()]
		got, err := repo.GetByID(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.SecretUnavailable || got.Secret != want {
			t.Fatalf("%s: secret reads as %d chars (unavailable=%v), want the original %d-char secret",
				id, len(got.Secret), got.SecretUnavailable, len(want))
		}
		var flagged bool
		if err := tx.QueryRow(context.Background(), `SELECT secret_encrypted FROM webhooks WHERE id=$1`, id).Scan(&flagged); err != nil {
			t.Fatal(err)
		}
		if !flagged {
			t.Fatalf("%s: secret is not encrypted at rest", id)
		}
	}
}

// deliverAll sends one event to the team's webhooks as read from the
// database and expects every receiver to verify its signatures.
func deliverAll(t *testing.T, repo *postgres.WebhookRepo, teamID uuid.UUID, want int, mu *sync.Mutex, verified map[string]bool) {
	t.Helper()
	hooks, err := repo.ListActiveByTeamAndEvent(context.Background(), teamID, "email.received")
	if err != nil {
		t.Fatal(err)
	}
	if len(hooks) != want {
		t.Fatalf("%d active webhooks, want %d", len(hooks), want)
	}
	// The dispatcher's store is a snapshot of what the repository read: the
	// transaction cannot be shared with its goroutines.
	st := &fakeStore{hooks: hooks, active: true, done: make(chan struct{}, 16)}
	d := testDispatcher(st, 5*time.Second, 0, nil)
	d.Dispatch(context.Background(), teamID, "email.received", map[string]string{"k": "v"})
	for range hooks {
		st.wait(t)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, h := range hooks {
		if !verified[h.ID.String()] {
			t.Fatalf("%s: receiver could not verify the delivery's signature", h.ID)
		}
	}
}

func randomSecret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}
