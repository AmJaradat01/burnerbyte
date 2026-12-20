-- Consecutive negative DNS checks per record, used by the background recheck
-- to require more than one negative answer before downgrading a verified
-- record. A single inconsistent answer from a lagging secondary nameserver
-- would otherwise flip a domain between verified and unverified.
ALTER TABLE domains
    ADD COLUMN IF NOT EXISTS mx_negative_checks  INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS txt_negative_checks INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS spf_negative_checks INT NOT NULL DEFAULT 0;
