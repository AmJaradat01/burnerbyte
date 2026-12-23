DROP INDEX IF EXISTS idx_emails_inbox_attachments;
DROP INDEX IF EXISTS idx_emails_search_trgm;
ALTER TABLE emails DROP COLUMN IF EXISTS search_text;

ALTER TABLE emails ADD COLUMN search_vector TSVECTOR;

CREATE OR REPLACE FUNCTION update_email_search_vector()
RETURNS TRIGGER AS $$
BEGIN
    NEW.search_vector = to_tsvector('english',
        COALESCE(NEW.subject, '') || ' ' ||
        COALESCE(NEW.body_text, '') || ' ' ||
        COALESCE(NEW.from_address, '')
    );
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_emails_search_vector
    BEFORE INSERT OR UPDATE ON emails
    FOR EACH ROW EXECUTE FUNCTION update_email_search_vector();

UPDATE emails SET search_vector = to_tsvector('english',
    COALESCE(subject, '') || ' ' || COALESCE(body_text, '') || ' ' || COALESCE(from_address, ''));

CREATE INDEX idx_emails_search ON emails USING GIN(search_vector);

-- btree_gin and pg_trgm stay installed: pg_trgm predates this migration
-- (000033) and dropping an extension other objects may use is not safe.
