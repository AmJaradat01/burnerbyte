-- Releases before 000059 read `secret` as the plaintext signing secret. A
-- secret already encrypted here cannot be decrypted in SQL (the key lives in
-- the application), so those webhooks would sign every delivery with the
-- ciphertext and fail at their receivers until auto-disabled. Deactivate
-- them now with a reason instead; recreate them, or re-activate them after
-- upgrading again, to resume deliveries.
--
-- secret_encrypted is deliberately kept. It is the only record of which
-- `secret` values are ciphertext, and the older release ignores the extra
-- column: its INSERTs leave it at FALSE, which is right for the plaintext
-- secrets it writes, and it never rewrites the secret of an existing
-- webhook. When 000059 runs up again, ADD COLUMN IF NOT EXISTS keeps the
-- flags as they are, so the re-activated webhooks sign with the decrypted
-- secret again. Dropping the column (as this file did up to v1.27.1) made
-- the next up treat every ciphertext as a plaintext secret; the application
-- now recognises such rows and repairs their flag (see
-- WebhookRepo.EncryptPlaintextSecrets).
--
-- The rotation columns go: the previous secret only matters during its
-- overlap window, and nothing in the older release would keep it in step
-- with `secret`.
DO $$
DECLARE
    n INT;
BEGIN
    UPDATE webhooks
       SET active          = FALSE,
           disabled_reason = 'signing secret is encrypted and this release cannot read it; recreate the webhook or upgrade again',
           disabled_at     = NOW()
     WHERE secret_encrypted AND active;
    GET DIAGNOSTICS n = ROW_COUNT;
    IF n > 0 THEN
        RAISE NOTICE '000059 down: deactivated % webhook(s) whose signing secret is encrypted', n;
    END IF;
END $$;

COMMENT ON COLUMN webhooks.failure_count IS NULL;
COMMENT ON COLUMN webhooks.consecutive_failures IS NULL;

ALTER TABLE webhooks DROP CONSTRAINT IF EXISTS webhooks_previous_secret_window;
ALTER TABLE webhooks
    DROP COLUMN IF EXISTS secret_rotated_at,
    DROP COLUMN IF EXISTS previous_secret_expires_at,
    DROP COLUMN IF EXISTS previous_secret_encrypted,
    DROP COLUMN IF EXISTS previous_secret;
