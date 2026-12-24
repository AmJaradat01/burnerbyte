DROP TABLE IF EXISTS event_outbox;
-- Counts not folded yet (smtpd folds them within moments) are lost.
DROP TABLE IF EXISTS email_count_deltas;

-- Restore the unique delivery-id index of 000043. Keep the first logged
-- attempt of each delivery; the later ones could not have been stored
-- before this migration either.
DELETE FROM webhook_delivery_logs l
 USING webhook_delivery_logs f
 WHERE l.idempotency_key = f.idempotency_key
   AND (l.created_at, l.id) > (f.created_at, f.id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_webhook_delivery_logs_idempotency_key_unique
ON webhook_delivery_logs (idempotency_key) WHERE idempotency_key IS NOT NULL;
