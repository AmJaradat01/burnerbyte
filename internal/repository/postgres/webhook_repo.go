package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

type WebhookRepo struct {
	db database.DBTX
}

func NewWebhookRepo(db database.DBTX) *WebhookRepo {
	return &WebhookRepo{db: db}
}

func (r *WebhookRepo) Create(ctx context.Context, w *domain.Webhook) error {
	events, _ := json.Marshal(w.Events)
	_, err := r.db.Exec(ctx,
		`INSERT INTO webhooks (id, team_id, created_by, url, secret, events, active)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		w.ID, w.TeamID, w.CreatedBy, w.URL, w.Secret, events, w.Active)
	if err != nil {
		return fmt.Errorf("create webhook: %w", err)
	}
	return nil
}

func (r *WebhookRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.Webhook, error) {
	var w domain.Webhook
	var events []byte
	err := r.db.QueryRow(ctx,
		`SELECT id, team_id, created_by, url, secret, events, active, last_status,
		        last_attempt_at, failure_count, consecutive_failures, disabled_reason, disabled_at, created_at, updated_at
		 FROM webhooks WHERE id = $1`, id).
		Scan(&w.ID, &w.TeamID, &w.CreatedBy, &w.URL, &w.Secret, &events, &w.Active,
			&w.LastStatus, &w.LastAttemptAt, &w.FailureCount, &w.ConsecutiveFailures, &w.DisabledReason, &w.DisabledAt, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal(events, &w.Events)
	return &w, nil
}

func (r *WebhookRepo) ListByTeam(ctx context.Context, teamID uuid.UUID, page, perPage int) ([]domain.Webhook, int, error) {
	var total int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM webhooks WHERE team_id = $1`, teamID).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * perPage
	rows, err := r.db.Query(ctx,
		`SELECT id, team_id, created_by, url, secret, events, active, last_status,
		        last_attempt_at, failure_count, consecutive_failures, disabled_reason, disabled_at, created_at, updated_at
		 FROM webhooks WHERE team_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`, teamID, perPage, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var webhooks []domain.Webhook
	for rows.Next() {
		var w domain.Webhook
		var events []byte
		if err := rows.Scan(&w.ID, &w.TeamID, &w.CreatedBy, &w.URL, &w.Secret, &events, &w.Active,
			&w.LastStatus, &w.LastAttemptAt, &w.FailureCount, &w.ConsecutiveFailures, &w.DisabledReason, &w.DisabledAt, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal(events, &w.Events)
		webhooks = append(webhooks, w)
	}
	return webhooks, total, nil
}

func (r *WebhookRepo) ListActiveByTeamAndEvent(ctx context.Context, teamID uuid.UUID, event string) ([]domain.Webhook, error) {
	rows, err := r.db.Query(ctx,
		`SELECT id, team_id, created_by, url, secret, events, active, last_status,
		        last_attempt_at, failure_count, consecutive_failures, disabled_reason, disabled_at, created_at, updated_at
		 FROM webhooks WHERE team_id = $1 AND active = TRUE AND events @> $2::jsonb`,
		teamID, fmt.Sprintf(`["%s"]`, event))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var webhooks []domain.Webhook
	for rows.Next() {
		var w domain.Webhook
		var events []byte
		if err := rows.Scan(&w.ID, &w.TeamID, &w.CreatedBy, &w.URL, &w.Secret, &events, &w.Active,
			&w.LastStatus, &w.LastAttemptAt, &w.FailureCount, &w.ConsecutiveFailures, &w.DisabledReason, &w.DisabledAt, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(events, &w.Events)
		webhooks = append(webhooks, w)
	}
	return webhooks, nil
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

func (r *WebhookRepo) UpdateDeliveryStatus(ctx context.Context, id uuid.UUID, status int, failureCount int) error {
	_, err := r.db.Exec(ctx,
		`UPDATE webhooks SET last_status=$1, last_attempt_at=NOW(), failure_count=$2 WHERE id=$3`,
		status, failureCount, id)
	return err
}

// RecordDeliverySuccess marks a successful delivery: it stores the status
// and resets the consecutive-failure streak.
func (r *WebhookRepo) RecordDeliverySuccess(ctx context.Context, id uuid.UUID, status int) error {
	_, err := r.db.Exec(ctx,
		`UPDATE webhooks
		    SET last_status = $2, last_attempt_at = NOW(), failure_count = 0, consecutive_failures = 0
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

func (r *WebhookRepo) ListFailedRetryable(ctx context.Context) ([]domain.Webhook, error) {
	rows, err := r.db.Query(ctx,
		`SELECT id, team_id, created_by, url, secret, events, active, last_status, last_attempt_at, failure_count, consecutive_failures, disabled_reason, disabled_at, created_at, updated_at
		 FROM webhooks WHERE active = TRUE AND failure_count > 0 AND failure_count < 3`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var webhooks []domain.Webhook
	for rows.Next() {
		var w domain.Webhook
		var events []byte
		if err := rows.Scan(&w.ID, &w.TeamID, &w.CreatedBy, &w.URL, &w.Secret, &events,
			&w.Active, &w.LastStatus, &w.LastAttemptAt, &w.FailureCount, &w.ConsecutiveFailures, &w.DisabledReason, &w.DisabledAt, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(events, &w.Events)
		webhooks = append(webhooks, w)
	}
	return webhooks, nil
}

func (r *WebhookRepo) ResetFailureCount(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE webhooks SET failure_count = 0 WHERE id = $1`, id)
	return err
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
