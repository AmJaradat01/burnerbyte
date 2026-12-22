package domain

import (
	"time"

	"github.com/google/uuid"
)

type Webhook struct {
	ID        uuid.UUID `json:"id"`
	TeamID    uuid.UUID `json:"team_id"`
	CreatedBy uuid.UUID `json:"created_by"`
	URL       string    `json:"url"`
	// Secret is the signing secret in plaintext. It is only ever returned
	// by create and rotate-secret; every other response omits it.
	Secret        string     `json:"secret,omitempty"`
	Events        []string   `json:"events"`
	Active        bool       `json:"active"`
	LastStatus    *int       `json:"last_status,omitempty"`
	LastAttemptAt *time.Time `json:"last_attempt_at,omitempty"`
	// FailureCount is the lifetime number of deliveries that failed after
	// every retry. It is never reset; use ConsecutiveFailures for health.
	FailureCount int `json:"failure_count"`
	// ConsecutiveFailures counts deliveries that exhausted their retries
	// since the last success; the dispatcher disables the webhook when it
	// reaches DisableAfter and records why in DisabledReason.
	ConsecutiveFailures int `json:"consecutive_failures"`
	// DisableAfter is the consecutive-failure threshold that deactivates
	// the webhook (defaults.webhook_disable_after); 0 means never.
	DisableAfter   int        `json:"disable_after"`
	DisabledReason *string    `json:"disabled_reason,omitempty"`
	DisabledAt     *time.Time `json:"disabled_at,omitempty"`
	// SecretRotatedAt is when the signing secret was last rotated.
	SecretRotatedAt *time.Time `json:"secret_rotated_at,omitempty"`
	// PreviousSecretExpiresAt is set while a rotation's overlap window is
	// open: until then every delivery is also signed with the previous
	// secret.
	PreviousSecretExpiresAt *time.Time `json:"previous_secret_expires_at,omitempty"`
	// SecretUnavailable reports that the stored secret cannot be used to
	// sign: it is encrypted and encryption.key is missing or changed, or it
	// is ciphertext that lost its encryption flag (000059 rolled back and
	// applied again) and no key opens it. Deliveries are skipped, and the
	// webhook cannot be turned on (409), until the key is configured or the
	// secret is rotated.
	SecretUnavailable bool      `json:"secret_unavailable,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`

	// PreviousSecret is the plaintext secret replaced by the last rotation,
	// set only while its overlap window is open. Never serialised.
	PreviousSecret string `json:"-"`
}

type CreateWebhookInput struct {
	URL    string   `json:"url"`
	Events []string `json:"events"`
}

type UpdateWebhookInput struct {
	URL    *string  `json:"url,omitempty"`
	Events []string `json:"events,omitempty"`
	Active *bool    `json:"active,omitempty"`
}

// RotateWebhookSecretInput is the body of POST .../webhooks/{id}/rotate-secret.
// Overlap is a Go duration ("24h"); empty or "0" retires the old secret at
// once. While it lasts, deliveries are signed with both secrets.
type RotateWebhookSecretInput struct {
	Overlap string `json:"overlap,omitempty"`
}

type WebhookDeliveryLog struct {
	ID             uuid.UUID `json:"id"`
	WebhookID      uuid.UUID `json:"webhook_id"`
	Event          string    `json:"event"`
	Payload        any       `json:"payload"`
	ResponseStatus *int      `json:"response_status,omitempty"`
	ResponseBody   *string   `json:"response_body,omitempty"`
	ResponseTimeMs *int      `json:"response_time_ms,omitempty"`
	Success        bool      `json:"success"`
	Attempt        int       `json:"attempt"`
	IdempotencyKey string    `json:"idempotency_key"`
	CreatedAt      time.Time `json:"created_at"`
}

type WebhookStats struct {
	TotalDeliveries   int64   `json:"total_deliveries"`
	SuccessCount      int64   `json:"success_count"`
	FailureCount      int64   `json:"failure_count"`
	SuccessRate       float64 `json:"success_rate"`
	AvgResponseTimeMs float64 `json:"avg_response_time_ms"`
	LastDeliveryAt    *string `json:"last_delivery_at,omitempty"`
}
