package postgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

type EmailRepo struct {
	db database.DBTX
}

func NewEmailRepo(db database.DBTX) *EmailRepo {
	return &EmailRepo{db: db}
}

func (r *EmailRepo) Create(ctx context.Context, e *domain.Email) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO emails (id, inbox_id, message_id, from_address, to_address, subject,
		 body_text, body_html, has_attachments, raw_headers, size_bytes, spam_score, is_read, received_at, expires_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		e.ID, e.InboxID, e.MessageID, e.FromAddress, e.ToAddress, e.Subject,
		e.BodyText, e.BodyHTML, e.HasAttachments, e.RawHeaders, e.SizeBytes,
		e.SpamScore, e.IsRead, e.ReceivedAt, e.ExpiresAt)
	if err != nil {
		return fmt.Errorf("create email: %w", err)
	}
	return nil
}

// CreateWithAttachments stores an email and its attachment rows atomically,
// so the email is either stored complete or not at all. If an email with
// e's ID already exists it stores nothing and reports false: callers that
// derive the ID from what makes a delivery unique use this to store each
// delivery once, however often it is attempted. The attachments' objects
// must already be uploaded under their StorageKey.
func (r *EmailRepo) CreateWithAttachments(ctx context.Context, e *domain.Email, atts []*domain.Attachment) (bool, error) {
	return r.CreateWithAttachmentsAnd(ctx, e, atts)
}

// EmailSideWrite is an insert that must commit with a new email, and only
// when the email is new: its outbox event, notification, audit entry and
// analytics counts. Query is an INSERT ... SELECT whose rows come FROM
// stored, the email row just inserted (with its id column), so it inserts
// nothing when the email already existed; its placeholders are numbered
// from $1 for Args.
type EmailSideWrite struct {
	Query string
	Args  []any
}

var placeholder = regexp.MustCompile(`\$(\d+)`)

// CreateWithAttachmentsAnd is CreateWithAttachments that also performs side
// writes. The email, its attachment rows and the side writes are one
// statement (the inserts after the email's are data-modifying WITH
// clauses), so they commit together, as one transaction, in one round trip
// to the database: no BEGIN or COMMIT of their own. On a pool the statement
// is retried after a deadlock or serialization failure; in a transaction it
// is the caller's to retry (see InTx).
func (r *EmailRepo) CreateWithAttachmentsAnd(ctx context.Context, e *domain.Email, atts []*domain.Attachment, side ...EmailSideWrite) (bool, error) {
	if r.db == nil {
		return false, errors.New("create email: no database configured")
	}
	var q strings.Builder
	q.WriteString(`WITH stored AS (
		INSERT INTO emails (id, inbox_id, message_id, from_address, to_address, subject,
		 body_text, body_html, has_attachments, raw_headers, size_bytes, spam_score, is_read, received_at, expires_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		 ON CONFLICT (id) DO NOTHING
		 RETURNING id)`)
	args := []any{e.ID, e.InboxID, e.MessageID, e.FromAddress, e.ToAddress, e.Subject,
		e.BodyText, e.BodyHTML, e.HasAttachments, e.RawHeaders, e.SizeBytes,
		e.SpamScore, e.IsRead, e.ReceivedAt, e.ExpiresAt}
	if len(atts) > 0 {
		side = append([]EmailSideWrite{attachmentsWithEmail(atts)}, side...)
	}
	for i, w := range side {
		offset := len(args)
		fmt.Fprintf(&q, ",\n side%d AS (%s)", i, placeholder.ReplaceAllStringFunc(w.Query, func(m string) string {
			n, _ := strconv.Atoi(m[1:])
			return "$" + strconv.Itoa(n+offset)
		}))
		args = append(args, w.Args...)
	}
	q.WriteString("\nSELECT COUNT(*) FROM stored")
	sql := q.String()

	var n int
	run := func(ctx context.Context) error {
		return r.db.QueryRow(ctx, sql, args...).Scan(&n)
	}
	var err error
	if _, inTx := r.db.(pgx.Tx); inTx {
		err = run(ctx)
	} else {
		err = RetryConflicts(ctx, run)
	}
	if err != nil {
		return false, fmt.Errorf("create email: %w", err)
	}
	return n > 0, nil
}

// attachmentsWithEmail inserts a new email's attachment rows, one array
// per column, only when the email is new.
func attachmentsWithEmail(atts []*domain.Attachment) EmailSideWrite {
	ids := make([]uuid.UUID, len(atts))
	emailIDs := make([]uuid.UUID, len(atts))
	names := make([]string, len(atts))
	types := make([]string, len(atts))
	sizes := make([]int64, len(atts))
	keys := make([]string, len(atts))
	providers := make([]uuid.UUID, len(atts))
	for i, a := range atts {
		ids[i], emailIDs[i], names[i], types[i] = a.ID, a.EmailID, a.Filename, a.ContentType
		sizes[i], keys[i], providers[i] = a.SizeBytes, a.StorageKey, a.ProviderID
	}
	return EmailSideWrite{
		Query: `INSERT INTO attachments (id, email_id, filename, content_type, size_bytes, storage_key, provider_id)
			SELECT a.* FROM unnest($1::uuid[], $2::uuid[], $3::text[], $4::text[], $5::bigint[], $6::text[], $7::uuid[])
			  AS a(id, email_id, filename, content_type, size_bytes, storage_key, provider_id), stored`,
		Args: []any{ids, emailIDs, names, types, sizes, keys, providers},
	}
}

// Exists reports whether an email with this ID is stored.
func (r *EmailRepo) Exists(ctx context.Context, id uuid.UUID) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM emails WHERE id = $1)`, id).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check email: %w", err)
	}
	return ok, nil
}

func (r *EmailRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.Email, error) {
	var e domain.Email
	err := r.db.QueryRow(ctx,
		`SELECT id, inbox_id, message_id, from_address, to_address, subject,
		        body_text, body_html, has_attachments, raw_headers, size_bytes,
		        spam_score, is_read, received_at, expires_at
		 FROM emails WHERE id = $1`, id).
		Scan(&e.ID, &e.InboxID, &e.MessageID, &e.FromAddress, &e.ToAddress, &e.Subject,
			&e.BodyText, &e.BodyHTML, &e.HasAttachments, &e.RawHeaders, &e.SizeBytes,
			&e.SpamScore, &e.IsRead, &e.ReceivedAt, &e.ExpiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &e, nil
}

// emailSearchBodyChars is how much of the text body the search document
// (emails.search_text, migration 000062) holds. Snippets around a match are
// taken from the same prefix, so a snippet never points past what matched.
const emailSearchBodyChars = 16384

// ListByInbox lists an inbox's emails, newest first.
func (r *EmailRepo) ListByInbox(ctx context.Context, inboxID uuid.UUID, page, perPage int) ([]domain.EmailSummary, int, error) {
	return r.List(ctx, inboxID, domain.EmailFilter{}, page, perPage)
}

// Search lists the inbox's emails matching query (see domain.EmailFilter).
func (r *EmailRepo) Search(ctx context.Context, inboxID uuid.UUID, query string, page, perPage int) ([]domain.EmailSummary, int, error) {
	return r.List(ctx, inboxID, domain.EmailFilter{Query: query}, page, perPage)
}

// emailFilterWhere builds the WHERE clause of an inbox's filtered email list.
// $1 is the inbox id; the other values are appended to args, never spliced
// into the SQL.
func emailFilterWhere(inboxID uuid.UUID, f domain.EmailFilter) (string, []any) {
	where := `WHERE e.inbox_id = $1`
	args := []any{inboxID}
	if f.Query != "" {
		// A literal, case-insensitive substring match, answered by the
		// trigram index on (inbox_id, search_text). EscapeLike makes "%",
		// "_" and "\" in the term match themselves.
		args = append(args, "%"+EscapeLike(f.Query)+"%")
		where += fmt.Sprintf(` AND e.search_text ILIKE $%d ESCAPE '\'`, len(args))
	}
	if f.Read != nil {
		args = append(args, *f.Read)
		where += fmt.Sprintf(` AND e.is_read = $%d`, len(args))
	}
	if f.HasAttachments != nil {
		args = append(args, *f.HasAttachments)
		where += fmt.Sprintf(` AND e.has_attachments = $%d`, len(args))
	}
	if f.ReceivedFrom != nil {
		args = append(args, *f.ReceivedFrom)
		where += fmt.Sprintf(` AND e.received_at >= $%d`, len(args))
	}
	if f.ReceivedBefore != nil {
		args = append(args, *f.ReceivedBefore)
		where += fmt.Sprintf(` AND e.received_at < $%d`, len(args))
	}
	return where, args
}

// List lists an inbox's emails narrowed by f, one page at a time. Rows are
// ordered by received time and then id, so pages do not overlap or skip rows
// that share a timestamp. With a query, the snippet is taken around the
// first match in the body (when the match is there) instead of from its start.
func (r *EmailRepo) List(ctx context.Context, inboxID uuid.UUID, f domain.EmailFilter, page, perPage int) ([]domain.EmailSummary, int, error) {
	where, args := emailFilterWhere(inboxID, f)

	var total int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM emails e `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	order := `e.received_at DESC, e.id DESC`
	if f.Sort == domain.EmailSortOldest {
		order = `e.received_at ASC, e.id ASC`
	}
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * perPage
	args = append(args, f.Query, emailSearchBodyChars, perPage, offset)
	qIdx, bodyIdx, limitIdx, offsetIdx := len(args)-3, len(args)-2, len(args)-1, len(args)
	// The page is chosen first; the snippet (a lower-cased scan of up to
	// emailSearchBodyChars of each body) is then worked out for its rows
	// only, not for every row that matched.
	query := fmt.Sprintf(`
		SELECT e.id, e.from_address, e.from_header, e.subject,
		       regexp_replace(COALESCE(
		           CASE WHEN m.pos > 0 THEN
		                    CASE WHEN m.pos > 41 THEN '…' ELSE '' END || substr(e.body_text, GREATEST(1, m.pos - 40), 160)
		                ELSE LEFT(e.body_text, 120) END, ''), '\s+', ' ', 'g'),
		       e.has_attachments, e.is_read, e.size_bytes, e.received_at
		FROM (SELECT e.id, e.from_address, COALESCE(e.raw_headers ->> 'From', '') AS from_header, e.subject, e.body_text,
		             e.has_attachments, e.is_read, e.size_bytes, e.received_at
		        FROM emails e %s ORDER BY %s LIMIT $%d OFFSET $%d) e
		CROSS JOIN LATERAL (
		    SELECT CASE WHEN $%d::text = '' THEN 0
		                ELSE strpos(lower(LEFT(COALESCE(e.body_text, ''), $%d)), lower($%d::text)) END AS pos
		) m
		ORDER BY %s`, where, order, limitIdx, offsetIdx, qIdx, bodyIdx, qIdx, order)
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	emails := []domain.EmailSummary{}
	for rows.Next() {
		var e domain.EmailSummary
		var fromHeader string
		if err := rows.Scan(&e.ID, &e.FromAddress, &fromHeader, &e.Subject, &e.Snippet, &e.HasAttachments,
			&e.IsRead, &e.SizeBytes, &e.ReceivedAt); err != nil {
			return nil, 0, err
		}
		e.FromName = domain.SenderDisplayName(fromHeader)
		emails = append(emails, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return emails, total, nil
}

// EmailRef is what a bulk action needs to know about an email before it is
// authorized: the inbox it belongs to, its sender (for the audit log) and
// whether it has attachments to remove from storage.
type EmailRef struct {
	ID             uuid.UUID
	InboxID        uuid.UUID
	FromAddress    string
	HasAttachments bool
}

// Refs returns the emails among ids that exist. Unknown ids are left out.
func (r *EmailRepo) Refs(ctx context.Context, ids []uuid.UUID) ([]EmailRef, error) {
	rows, err := r.db.Query(ctx,
		`SELECT id, inbox_id, from_address, has_attachments FROM emails WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (EmailRef, error) {
		var e EmailRef
		err := row.Scan(&e.ID, &e.InboxID, &e.FromAddress, &e.HasAttachments)
		return e, err
	})
}

// SetReadMany sets is_read on the emails among ids that are in inboxID and
// returns the ids it updated (already in that state counts as updated). The
// rows are locked in id order first, so two bulk updates over overlapping
// sets queue instead of deadlocking.
func (r *EmailRepo) SetReadMany(ctx context.Context, inboxID uuid.UUID, ids []uuid.UUID, isRead bool) ([]uuid.UUID, error) {
	rows, err := r.db.Query(ctx,
		`UPDATE emails SET is_read = $3
		  WHERE id IN (SELECT id FROM emails WHERE inbox_id = $1 AND id = ANY($2::uuid[]) ORDER BY id FOR UPDATE)
		  RETURNING id`, inboxID, ids, isRead)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// DeleteMany deletes the emails among ids that are in inboxID and returns
// the ids it deleted. Rows are locked in id order first (see SetReadMany).
// Their attachment rows go with them; the attachments trigger queues the
// stored objects for the storage deletion job.
func (r *EmailRepo) DeleteMany(ctx context.Context, inboxID uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error) {
	rows, err := r.db.Query(ctx,
		`DELETE FROM emails
		  WHERE id IN (SELECT id FROM emails WHERE inbox_id = $1 AND id = ANY($2::uuid[]) ORDER BY id FOR UPDATE)
		  RETURNING id`, inboxID, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func (r *EmailRepo) MarkRead(ctx context.Context, id uuid.UUID, isRead bool) error {
	_, err := r.db.Exec(ctx, `UPDATE emails SET is_read = $1 WHERE id = $2`, isRead, id)
	return err
}

func (r *EmailRepo) MarkAllRead(ctx context.Context, inboxID uuid.UUID) (int64, error) {
	tag, err := r.db.Exec(ctx, `UPDATE emails SET is_read = true WHERE inbox_id = $1 AND is_read = false`, inboxID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (r *EmailRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `DELETE FROM emails WHERE id = $1`, id)
	return err
}

// DeleteExpired removes expired emails and returns how many went. It deletes
// in batches of deleteBatchSize (see deleteSkipLocked), each its own
// statement and commit: their attachments go with them through ON DELETE
// CASCADE and are queued for storage deletion by the statement's trigger.
// One statement for a whole backlog (after downtime, or a burst of short
// retention) grew with the backlog, about 1.8 seconds per 100,000 emails
// with attachments, and lost all of its work when cancelled; now every
// statement stays short and a cancelled run keeps the batches it
// committed. Rows another transaction holds are skipped and found by the
// next run.
func (r *EmailRepo) DeleteExpired(ctx context.Context) (int64, error) {
	n, err := deleteSkipLocked(ctx, r.db, "emails", `expires_at < NOW()`)
	if err != nil {
		return n, fmt.Errorf("delete expired emails: %w", err)
	}
	return n, nil
}

// InboxUsage returns the number of stored emails and their total size for
// an inbox, for the per-inbox limits enforced at SMTP accept time.
func (r *EmailRepo) InboxUsage(ctx context.Context, inboxID uuid.UUID) (count int64, bytes int64, err error) {
	err = r.db.QueryRow(ctx,
		`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM emails WHERE inbox_id = $1`, inboxID).
		Scan(&count, &bytes)
	return count, bytes, err
}
