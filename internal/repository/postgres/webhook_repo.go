package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	appcrypto "github.com/amjaradat01/burnerbyte/internal/crypto"
	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// ErrWebhookSecretUnavailable is returned when a stored signing secret is
// encrypted and cannot be decrypted: no encryption key is configured, or it
// is not the key the secret was encrypted with.
var ErrWebhookSecretUnavailable = errors.New("webhook signing secret cannot be decrypted")

// webhookSecretMaxLen is the size of webhooks.secret and
// webhooks.previous_secret (VARCHAR(255)).
const webhookSecretMaxLen = 255

// WebhookSecretLen is the length of every webhook signing secret: 32 random
// bytes, hex-encoded (64 lowercase hex characters). The server generates
// every secret, on create and on rotation, and has done so in every
// release; no endpoint accepts a secret from the user.
const WebhookSecretLen = 64

// looksSealedSecret reports whether a stored value has the shape of a
// signing secret encrypted at rest: appcrypto.SealedHexLen(WebhookSecretLen)
// = 184 lowercase hex characters (nonce, ciphertext and tag). A plaintext
// secret is 64 characters, so the two never share a shape, and sealSecret
// refuses to store a plaintext value of this shape at all.
func looksSealedSecret(v string) bool {
	return appcrypto.LooksSealed(v, WebhookSecretLen)
}

// sealedSecretPattern matches looksSealedSecret in SQL.
var sealedSecretPattern = fmt.Sprintf("^[0-9a-f]{%d}$", appcrypto.SealedHexLen(WebhookSecretLen))

// ErrWebhookSecretMisflagged is returned for a secret flagged as plaintext
// that has the shape of a sealed one and does not open with the configured
// key (or no key is configured). It is ciphertext whose flag was lost when
// 000059 was rolled back and applied again by v1.27.1 or earlier, and must
// never be used to sign. It matches ErrWebhookSecretUnavailable.
var ErrWebhookSecretMisflagged = fmt.Errorf("%w: stored as plaintext but holds ciphertext", ErrWebhookSecretUnavailable)

// WebhookRepo stores webhooks. Signing secrets are encrypted at rest with the
// same Encryptor (encryption.key) as SSO, SMTP and storage secrets. With no
// key configured they are stored in plaintext, as those are; the caller logs
// the warning. secret_encrypted / previous_secret_encrypted record the form
// of each stored value, so plaintext rows written before a key was set (or
// by an older release) keep working and are encrypted in place by
// EncryptPlaintextSecrets.
type WebhookRepo struct {
	db        database.DBTX
	encryptor *appcrypto.Encryptor
}

func NewWebhookRepo(db database.DBTX) *WebhookRepo {
	return &WebhookRepo{db: db}
}

// WithEncryptor enables encryption of signing secrets at rest. nil keeps
// them in plaintext.
func (r *WebhookRepo) WithEncryptor(enc *appcrypto.Encryptor) *WebhookRepo {
	r.encryptor = enc
	return r
}

// sealSecret returns the stored form of a plaintext secret and whether it is
// encrypted.
func (r *WebhookRepo) sealSecret(plaintext string) (string, bool, error) {
	if r.encryptor == nil {
		// Stored unflagged, a value of the sealed shape would read back as
		// "secret unavailable". The server never generates one.
		if looksSealedSecret(plaintext) {
			return "", false, errors.New("refusing to store a plaintext webhook secret shaped like an encrypted one")
		}
		return plaintext, false, nil
	}
	enc, err := r.encryptor.Encrypt(plaintext)
	if err != nil {
		return "", false, fmt.Errorf("encrypt webhook secret: %w", err)
	}
	return enc, true, nil
}

// openSecret returns the plaintext of a stored secret.
//
// A value flagged as plaintext that has the shape of a sealed secret (see
// looksSealedSecret) is ciphertext whose flag was lost: it is opened with the
// configured key if it can be, and is otherwise unavailable
// (ErrWebhookSecretMisflagged). It is never returned as the secret, so a
// webhook can never sign with ciphertext. EncryptPlaintextSecrets restores
// the flag once a key that opens it is configured.
func (r *WebhookRepo) openSecret(stored string, encrypted bool) (string, error) {
	if !encrypted {
		if !looksSealedSecret(stored) {
			return stored, nil
		}
		if r.encryptor != nil {
			if plain, err := r.encryptor.Decrypt(stored); err == nil {
				return plain, nil
			}
		}
		return "", ErrWebhookSecretMisflagged
	}
	if r.encryptor == nil {
		return "", ErrWebhookSecretUnavailable
	}
	plain, err := r.encryptor.Decrypt(stored)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrWebhookSecretUnavailable, err)
	}
	return plain, nil
}

// webhookColumns is the column list every webhook read selects, in the order
// scanWebhook expects. The previous secret is returned only while its
// overlap window is open.
const webhookColumns = `id, team_id, created_by, url, secret, secret_encrypted,
	CASE WHEN previous_secret_expires_at > NOW() THEN previous_secret END,
	previous_secret_encrypted,
	CASE WHEN previous_secret_expires_at > NOW() THEN previous_secret_expires_at END,
	secret_rotated_at, events, active, last_status, last_attempt_at, failure_count,
	consecutive_failures, disabled_reason, disabled_at, created_at, updated_at`

// scanWebhook reads one row selected with webhookColumns and decrypts its
// secrets. A secret that cannot be decrypted, or that is ciphertext flagged
// as plaintext with no key to open it (see openSecret), does not fail the
// read (the webhook can still be listed, edited, deleted and rotated):
// Secret is left empty and SecretUnavailable set, and the dispatcher skips
// it.
func (r *WebhookRepo) scanWebhook(row pgx.Row) (*domain.Webhook, error) {
	var w domain.Webhook
	var events []byte
	var secret string
	var secretEnc, prevEnc bool
	var prev *string
	if err := row.Scan(&w.ID, &w.TeamID, &w.CreatedBy, &w.URL, &secret, &secretEnc,
		&prev, &prevEnc, &w.PreviousSecretExpiresAt, &w.SecretRotatedAt, &events, &w.Active,
		&w.LastStatus, &w.LastAttemptAt, &w.FailureCount, &w.ConsecutiveFailures,
		&w.DisabledReason, &w.DisabledAt, &w.CreatedAt, &w.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(events, &w.Events)
	plain, err := r.openSecret(secret, secretEnc)
	if err != nil {
		w.SecretUnavailable = true
	} else {
		w.Secret = plain
	}
	if prev != nil {
		// An unreadable previous secret only loses the overlap signature.
		if p, err := r.openSecret(*prev, prevEnc); err == nil {
			w.PreviousSecret = p
		}
	}
	return &w, nil
}

func (r *WebhookRepo) Create(ctx context.Context, w *domain.Webhook) error {
	events, _ := json.Marshal(w.Events)
	stored, encrypted, err := r.sealSecret(w.Secret)
	if err != nil {
		return err
	}
	_, err = r.db.Exec(ctx,
		`INSERT INTO webhooks (id, team_id, created_by, url, secret, secret_encrypted, events, active)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		w.ID, w.TeamID, w.CreatedBy, w.URL, stored, encrypted, events, w.Active)
	if err != nil {
		return fmt.Errorf("create webhook: %w", err)
	}
	return nil
}

func (r *WebhookRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.Webhook, error) {
	w, err := r.scanWebhook(r.db.QueryRow(ctx,
		`SELECT `+webhookColumns+` FROM webhooks WHERE id = $1`, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return w, nil
}

func (r *WebhookRepo) queryWebhooks(ctx context.Context, sql string, args ...any) ([]domain.Webhook, error) {
	rows, err := r.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var webhooks []domain.Webhook
	for rows.Next() {
		w, err := r.scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		webhooks = append(webhooks, *w)
	}
	return webhooks, rows.Err()
}

func (r *WebhookRepo) ListByTeam(ctx context.Context, teamID uuid.UUID, page, perPage int) ([]domain.Webhook, int, error) {
	var total int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM webhooks WHERE team_id = $1`, teamID).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * perPage
	webhooks, err := r.queryWebhooks(ctx,
		`SELECT `+webhookColumns+` FROM webhooks WHERE team_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
		teamID, perPage, offset)
	if err != nil {
		return nil, 0, err
	}
	return webhooks, total, nil
}

// WebhookSummary counts a team's webhooks by state, for the header of the
// webhook list: the list shows one page, the summary covers them all. The
// states follow the list's health badges: Failing is an active webhook with
// a failure streak, AutoDisabled one the dispatcher turned off whose secret
// is still readable, and SecretUnavailable one whose signing secret cannot
// be decrypted (on or off).
type WebhookSummary struct {
	Active            int `json:"active"`
	Failing           int `json:"failing"`
	AutoDisabled      int `json:"auto_disabled"`
	SecretUnavailable int `json:"secret_unavailable"`
}

// SummaryByTeam counts the team's webhooks by state. Whether a secret is
// readable is only known by opening it, so every webhook of the team is read
// (their secrets only, never returned).
func (r *WebhookRepo) SummaryByTeam(ctx context.Context, teamID uuid.UUID) (WebhookSummary, error) {
	var sum WebhookSummary
	rows, err := r.db.Query(ctx,
		`SELECT secret, secret_encrypted, active, disabled_reason IS NOT NULL, consecutive_failures
		   FROM webhooks WHERE team_id = $1`, teamID)
	if err != nil {
		return sum, err
	}
	defer rows.Close()
	for rows.Next() {
		var secret string
		var encrypted, active, autoDisabled bool
		var streak int
		if err := rows.Scan(&secret, &encrypted, &active, &autoDisabled, &streak); err != nil {
			return sum, err
		}
		_, openErr := r.openSecret(secret, encrypted)
		unavailable := openErr != nil
		if active {
			sum.Active++
			if streak > 0 {
				sum.Failing++
			}
		} else if autoDisabled && !unavailable {
			sum.AutoDisabled++
		}
		if unavailable {
			sum.SecretUnavailable++
		}
	}
	return sum, rows.Err()
}

func (r *WebhookRepo) ListActiveByTeamAndEvent(ctx context.Context, teamID uuid.UUID, event string) ([]domain.Webhook, error) {
	return r.queryWebhooks(ctx,
		`SELECT `+webhookColumns+` FROM webhooks WHERE team_id = $1 AND active = TRUE AND events @> $2::jsonb`,
		teamID, fmt.Sprintf(`["%s"]`, event))
}

func (r *WebhookRepo) Update(ctx context.Context, w *domain.Webhook) error {
	events, _ := json.Marshal(w.Events)
	_, err := r.db.Exec(ctx,
		// Re-activating a webhook (including one the dispatcher disabled
		// automatically) clears the auto-disable state so it gets a fresh
		// failure budget.
		`UPDATE webhooks SET url=$1, events=$2, active=$3, updated_at=NOW(),
		        consecutive_failures = CASE WHEN $3 AND NOT active THEN 0 ELSE consecutive_failures END,
		        disabled_reason      = CASE WHEN $3 THEN NULL ELSE disabled_reason END,
		        disabled_at          = CASE WHEN $3 THEN NULL ELSE disabled_at END
		  WHERE id=$4`,
		w.URL, events, w.Active, w.ID)
	return err
}

// RotateSecret replaces the signing secret with newSecret. With overlap > 0
// the replaced secret is kept, in its stored form, until NOW() + overlap, and
// deliveries in that window are signed with both; otherwise it is dropped at
// once (as is any earlier rotation's previous secret). Returns the updated
// webhook with the new secret in plaintext.
func (r *WebhookRepo) RotateSecret(ctx context.Context, id uuid.UUID, newSecret string, overlap time.Duration) (*domain.Webhook, error) {
	stored, encrypted, err := r.sealSecret(newSecret)
	if err != nil {
		return nil, err
	}
	if overlap < 0 {
		overlap = 0
	}
	w, err := r.scanWebhook(r.db.QueryRow(ctx,
		`UPDATE webhooks
		    SET previous_secret            = CASE WHEN $4 > 0 THEN secret END,
		        previous_secret_encrypted  = CASE WHEN $4 > 0 THEN secret_encrypted ELSE FALSE END,
		        previous_secret_expires_at = CASE WHEN $4 > 0 THEN NOW() + make_interval(secs => $4) END,
		        secret                     = $2,
		        secret_encrypted           = $3,
		        secret_rotated_at          = NOW(),
		        updated_at                 = NOW()
		  WHERE id = $1
		RETURNING `+webhookColumns,
		id, stored, encrypted, overlap.Seconds()))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("rotate webhook secret: %w", err)
	}
	return w, nil
}

// EncryptPlaintextSecrets encrypts, in place, every current and previous
// signing secret still stored in plaintext. It is idempotent and safe to run
// concurrently (from several replicas, or next to a rotation): each row is
// updated only if it still holds the value that was read. The secret's value
// does not change, so receivers keep verifying. A no-op without an
// encryptor.
//
// A value flagged as plaintext that already opens with the configured key is
// ciphertext whose flag was lost (000059 rolled back and applied again by
// v1.27.1 or earlier, which dropped the flag on the way down). It is never
// encrypted a second time: only its flag is restored. AES-GCM authenticates
// every value, so a plaintext secret cannot open by accident.
//
// Each value is handled on its own. One that cannot be stored (for example a
// value sealed with another key, whose re-encryption no longer fits the
// column) is logged and skipped, and the rest are still encrypted. Returns
// how many values are now encrypted at rest, and an error naming how many
// could not be, if any.
func (r *WebhookRepo) EncryptPlaintextSecrets(ctx context.Context) (int, error) {
	if r.encryptor == nil {
		return 0, nil
	}
	type pending struct {
		id       uuid.UUID
		value    string
		previous bool
	}
	rows, err := r.db.Query(ctx,
		`SELECT id, secret, FALSE FROM webhooks WHERE NOT secret_encrypted
		 UNION ALL
		 SELECT id, previous_secret, TRUE FROM webhooks WHERE previous_secret IS NOT NULL AND NOT previous_secret_encrypted
		 ORDER BY 1, 3`)
	if err != nil {
		return 0, fmt.Errorf("list plaintext webhook secrets: %w", err)
	}
	var todo []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.value, &p.previous); err != nil {
			rows.Close()
			return 0, err
		}
		todo = append(todo, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	n, failed := 0, 0
	var firstErr error
	for _, p := range todo {
		done, err := r.sealStoredSecret(ctx, p.id, p.value, p.previous)
		if err != nil {
			if ctx.Err() != nil {
				// Out of time: every later row would fail the same way.
				return n, fmt.Errorf("encrypt webhook secrets: %w", ctx.Err())
			}
			failed++
			if firstErr == nil {
				firstErr = err
			}
			slog.Warn("could not encrypt a webhook signing secret at rest; skipping it",
				"webhook_id", p.id, "previous_secret", p.previous, "error", err)
			continue
		}
		n += done
	}
	if failed > 0 {
		return n, fmt.Errorf("%d of %d plaintext webhook signing secrets could not be encrypted (first: %w)", failed, len(todo), firstErr)
	}
	return n, nil
}

// sealStoredSecret encrypts one stored plaintext value in place, or, when the
// value is already ciphertext under the configured key, only flags it as
// encrypted. It reports how many rows it changed (0 when the row moved on
// since it was read).
func (r *WebhookRepo) sealStoredSecret(ctx context.Context, id uuid.UUID, value string, previous bool) (int, error) {
	stored := value
	if _, err := r.encryptor.Decrypt(value); err == nil {
		slog.Info("webhook signing secret is already encrypted; restoring its flag",
			"webhook_id", id, "previous_secret", previous)
	} else if looksSealedSecret(value) {
		// Ciphertext under another key: encrypting it again would only bury
		// it (and overflow the column). It stays unavailable until rotated.
		return 0, errors.New("the stored value is ciphertext that does not open with the configured key; rotate the secret")
	} else {
		enc, err := r.encryptor.Encrypt(value)
		if err != nil {
			return 0, fmt.Errorf("encrypt webhook secret: %w", err)
		}
		if len(enc) > webhookSecretMaxLen {
			return 0, fmt.Errorf("encrypted webhook secret is %d characters, more than the column holds (%d)", len(enc), webhookSecretMaxLen)
		}
		stored = enc
	}
	q := `UPDATE webhooks SET secret = $2, secret_encrypted = TRUE
	       WHERE id = $1 AND NOT secret_encrypted AND secret = $3`
	if previous {
		q = `UPDATE webhooks SET previous_secret = $2, previous_secret_encrypted = TRUE
		      WHERE id = $1 AND NOT previous_secret_encrypted AND previous_secret = $3`
	}
	tag, err := r.db.Exec(ctx, q, id, stored, value)
	if err != nil {
		return 0, fmt.Errorf("store encrypted webhook secret: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// CountEncryptedSecrets returns how many webhooks hold an encrypted signing
// secret, flagged as such or not (see looksSealedSecret). Used at startup to
// warn when no key is configured to read them.
func (r *WebhookRepo) CountEncryptedSecrets(ctx context.Context) (int, error) {
	var n int
	err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM webhooks WHERE secret_encrypted OR secret ~ $1`, sealedSecretPattern).Scan(&n)
	return n, err
}

// ClearExpiredPreviousSecrets drops previous signing secrets whose overlap
// window has ended. Reads already ignore them; this removes them from the
// table. Returns how many were cleared.
func (r *WebhookRepo) ClearExpiredPreviousSecrets(ctx context.Context) (int64, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE webhooks
		    SET previous_secret = NULL, previous_secret_encrypted = FALSE, previous_secret_expires_at = NULL
		  WHERE previous_secret_expires_at IS NOT NULL AND previous_secret_expires_at <= NOW()`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// RecordDeliverySuccess marks a successful delivery: it stores the status
// and resets the consecutive-failure streak. failure_count is a lifetime
// total and is left alone.
func (r *WebhookRepo) RecordDeliverySuccess(ctx context.Context, id uuid.UUID, status int) error {
	_, err := r.db.Exec(ctx,
		`UPDATE webhooks
		    SET last_status = $2, last_attempt_at = NOW(), consecutive_failures = 0
		  WHERE id = $1`, id, status)
	return err
}

// RecordDeliveryFailure records a delivery that exhausted its retries. The
// counters are incremented in SQL rather than written from the dispatcher's
// in-memory snapshot, so concurrent deliveries to the same webhook cannot
// lose updates. When the consecutive-failure streak reaches disableAfter
// (> 0) the webhook is deactivated with an audit-friendly reason, in the same
// statement. It reports whether this call disabled the webhook.
func (r *WebhookRepo) RecordDeliveryFailure(ctx context.Context, id uuid.UUID, status int, disableAfter int, reason string) (disabled bool, consecutive int, err error) {
	err = r.db.QueryRow(ctx,
		`UPDATE webhooks w
		    SET last_status          = NULLIF($2, 0),
		        last_attempt_at      = NOW(),
		        failure_count        = w.failure_count + 1,
		        consecutive_failures = w.consecutive_failures + 1,
		        active               = CASE WHEN $3 > 0 AND w.consecutive_failures + 1 >= $3 THEN FALSE ELSE w.active END,
		        disabled_reason      = CASE WHEN $3 > 0 AND w.consecutive_failures + 1 >= $3 AND w.active THEN $4 ELSE w.disabled_reason END,
		        disabled_at          = CASE WHEN $3 > 0 AND w.consecutive_failures + 1 >= $3 AND w.active THEN NOW() ELSE w.disabled_at END
		   FROM (SELECT id, active AS was_active FROM webhooks WHERE id = $1 FOR UPDATE) prev
		  WHERE w.id = prev.id
		RETURNING prev.was_active AND NOT w.active, w.consecutive_failures`,
		id, status, disableAfter, reason).Scan(&disabled, &consecutive)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, 0, ErrNotFound
	}
	return disabled, consecutive, err
}

func (r *WebhookRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `DELETE FROM webhooks WHERE id = $1`, id)
	return err
}

func (r *WebhookRepo) LogDelivery(ctx context.Context, log *domain.WebhookDeliveryLog) error {
	payload, _ := json.Marshal(log.Payload)
	_, err := r.db.Exec(ctx,
		`INSERT INTO webhook_delivery_logs (id, webhook_id, event, payload, response_status,
		 response_body, response_time_ms, success, attempt, idempotency_key)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		log.ID, log.WebhookID, log.Event, payload, log.ResponseStatus,
		log.ResponseBody, log.ResponseTimeMs, log.Success, log.Attempt, log.IdempotencyKey)
	return err
}

func (r *WebhookRepo) ListDeliveryLogs(ctx context.Context, webhookID uuid.UUID, page, perPage int) ([]domain.WebhookDeliveryLog, int, error) {
	var total int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM webhook_delivery_logs WHERE webhook_id = $1`, webhookID).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * perPage
	rows, err := r.db.Query(ctx,
		`SELECT id, webhook_id, event, response_status, response_time_ms, success, attempt, created_at
		 FROM webhook_delivery_logs WHERE webhook_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`, webhookID, perPage, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var logs []domain.WebhookDeliveryLog
	for rows.Next() {
		var l domain.WebhookDeliveryLog
		if err := rows.Scan(&l.ID, &l.WebhookID, &l.Event, &l.ResponseStatus, &l.ResponseTimeMs, &l.Success, &l.Attempt, &l.CreatedAt); err != nil {
			return nil, 0, err
		}
		logs = append(logs, l)
	}
	return logs, total, nil
}

func (r *WebhookRepo) GetWebhookStats(ctx context.Context, webhookID uuid.UUID) (*domain.WebhookStats, error) {
	stats := &domain.WebhookStats{}
	var lastDelivery *string
	err := r.db.QueryRow(ctx,
		`SELECT
			COUNT(*) AS total,
			COUNT(*) FILTER (WHERE success = TRUE) AS successes,
			COUNT(*) FILTER (WHERE success = FALSE) AS failures,
			CASE WHEN COUNT(*) > 0 THEN ROUND(COUNT(*) FILTER (WHERE success = TRUE)::numeric / COUNT(*)::numeric * 100, 1) ELSE 0 END AS success_rate,
			COALESCE(AVG(response_time_ms) FILTER (WHERE response_time_ms IS NOT NULL), 0) AS avg_response_time,
			MAX(created_at)::text AS last_delivery
		 FROM webhook_delivery_logs WHERE webhook_id = $1`, webhookID).
		Scan(&stats.TotalDeliveries, &stats.SuccessCount, &stats.FailureCount, &stats.SuccessRate, &stats.AvgResponseTimeMs, &lastDelivery)
	if err != nil {
		return stats, nil
	}
	if lastDelivery != nil && *lastDelivery != "" {
		stats.LastDeliveryAt = lastDelivery
	}
	return stats, nil
}
