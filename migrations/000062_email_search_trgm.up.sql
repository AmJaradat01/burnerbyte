-- Email search moves from the English full-text vector of 000009/000018 to
-- trigram matching on a bounded search document.
--
-- Why not the tsvector:
--   * to_tsvector('english', ...) stems and drops stop words, so it cannot
--     find part of a word ("verif" in "verification", a code fragment such as
--     "4821"), part of an address ("noreply@git"), or text in scripts the
--     English parser does not stem (Arabic words were indexed unchanged and
--     only matched whole).
--   * The trigger built the vector from the whole body on every insert and on
--     every UPDATE of the row (marking an email read re-parsed its body), and
--     a large body can exceed the 1 MB tsvector limit, which failed the
--     insert: smtpd then retried a message that could never be stored.
--
-- Why trigrams on a bounded document:
--   * pg_trgm answers ILIKE '%term%' from a GIN index for any term of three or
--     more characters, case-insensitively and in any script, which is what an
--     inbox search box promises. Shorter terms still work (the inbox_id key
--     of the same index narrows the scan to one inbox).
--   * The document is the envelope sender, the From header (which carries the
--     display name), the subject and the first 16384 characters of the text
--     body. HTML is not indexed: smtpd stores a text body for every message
--     (the MIME parser derives one from HTML-only mail), and tags and inline
--     CSS would only produce false matches. Attachments live in object
--     storage and are not searched. The bound keeps the trigram set of one
--     row small however large the message (max_size defaults to 25 MiB), so
--     inserts and the index stay cheap; mail is temporary and removed with
--     its inbox, so the table holds at most the live inboxes' mail.
--   * btree_gin lets inbox_id be the first column of the same GIN index, so
--     "this inbox AND this text" is one index scan rather than a scan of the
--     inbox's rows or a BitmapAnd of two indexes.
--
-- The column is generated, so every insert path (smtpd, tests, imports) fills
-- it, and updates that do not touch the source columns (is_read, expires_at)
-- do not recompute it. Adding a stored generated column rewrites the table
-- once, under an exclusive lock; the table only holds live temporary mail.
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS btree_gin;

DROP TRIGGER IF EXISTS trg_emails_search_vector ON emails;
DROP FUNCTION IF EXISTS update_email_search_vector();
DROP INDEX IF EXISTS idx_emails_search;
ALTER TABLE emails DROP COLUMN IF EXISTS search_vector;

ALTER TABLE emails ADD COLUMN search_text TEXT GENERATED ALWAYS AS (
    from_address || ' ' ||
    LEFT(COALESCE(raw_headers ->> 'From', ''), 998) || ' ' ||
    LEFT(COALESCE(subject, ''), 998) || ' ' ||
    LEFT(COALESCE(body_text, ''), 16384)
) STORED;

CREATE INDEX idx_emails_search_trgm ON emails USING GIN (inbox_id, search_text gin_trgm_ops);

-- Filters on attachments next to the inbox's newest-first listing.
CREATE INDEX idx_emails_inbox_attachments ON emails (inbox_id, received_at DESC) WHERE has_attachments;
