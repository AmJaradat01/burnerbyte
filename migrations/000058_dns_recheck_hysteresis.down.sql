ALTER TABLE domains
    DROP COLUMN IF EXISTS mx_negative_checks,
    DROP COLUMN IF EXISTS txt_negative_checks,
    DROP COLUMN IF EXISTS spf_negative_checks;
