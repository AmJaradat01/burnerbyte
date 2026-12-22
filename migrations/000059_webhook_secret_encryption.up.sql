-- Webhook signing secrets: encryption at rest and rotation.
--
-- secret_encrypted says whether `secret` holds AES-256-GCM ciphertext (hex,
-- encrypted with encryption.key like SSO, SMTP and storage secrets) or the
-- plaintext secret. Existing rows are plaintext; the API encrypts them in
-- place at startup and on every webhook maintenance run once a key is
-- configured. Without a key, secrets keep being stored in plaintext, as the
-- other secrets are. After a rollback the down migration leaves
-- secret_encrypted in place, and ADD COLUMN IF NOT EXISTS keeps its values.
--
-- Rotation keeps the replaced secret in previous_secret (in the same stored
-- form) until previous_secret_expires_at. Deliveries in that window carry a
-- signature for each secret, so receivers can switch without dropping
-- events. Both columns are set together or not at all.
--
-- failure_count is from now on the lifetime number of deliveries that
-- exhausted their retries; it is no longer reset by a background job or by a
-- success. consecutive_failures is the streak that auto-disables a webhook.
ALTER TABLE webhooks
    ADD COLUMN IF NOT EXISTS secret_encrypted           BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS previous_secret            VARCHAR(255),
    ADD COLUMN IF NOT EXISTS previous_secret_encrypted  BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS previous_secret_expires_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS secret_rotated_at          TIMESTAMPTZ;

ALTER TABLE webhooks DROP CONSTRAINT IF EXISTS webhooks_previous_secret_window;
ALTER TABLE webhooks
    ADD CONSTRAINT webhooks_previous_secret_window
    CHECK ((previous_secret IS NULL) = (previous_secret_expires_at IS NULL));

COMMENT ON COLUMN webhooks.failure_count IS
    'Lifetime number of deliveries that failed after every retry. Never reset.';
COMMENT ON COLUMN webhooks.consecutive_failures IS
    'Failed deliveries since the last success; reaching defaults.webhook_disable_after deactivates the webhook.';
