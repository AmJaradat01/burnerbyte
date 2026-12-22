-- Releases before 000059 read `secret` as the plaintext signing secret. A
-- secret already encrypted here cannot be decrypted in SQL (the key lives in
-- the application), so those webhooks would sign every delivery with the
-- ciphertext and fail at their receivers until auto-disabled. Deactivate
-- them now with a reason instead; recreate them (or re-activate them after
-- upgrading again) to resume deliveries.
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
    DROP COLUMN IF EXISTS previous_secret,
    DROP COLUMN IF EXISTS secret_encrypted;
