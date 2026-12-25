package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

type AuditRepo struct {
	db database.DBTX
}

func NewAuditRepo(db database.DBTX) *AuditRepo {
	return &AuditRepo{db: db}
}

// ErrAuditSubjectGone is returned by CreateOnce when the entry's
// organization or actor no longer exists.
var ErrAuditSubjectGone = errors.New("audit entry's organization or actor no longer exists")

func (r *AuditRepo) Create(ctx context.Context, e *domain.AuditEntry) error {
	if err := r.insert(ctx, e); err != nil {
		return fmt.Errorf("create audit: %w", err)
	}
	return nil
}

// CreateOnce stores e unless an entry with e.ID is already stored, so an
// event recorded under a fixed ID (an outbox event's) is stored once however
// often it is recorded. It reports whether e was stored, and returns
// ErrAuditSubjectGone when its org or actor has been deleted since.
//
// A plain insert whose primary-key conflict means "stored already": the
// conflict is the rare case (a repeated event), and ON CONFLICT's
// speculative insertion costs every insert into this many-indexed table.
func (r *AuditRepo) CreateOnce(ctx context.Context, e *domain.AuditEntry) (bool, error) {
	err := r.insert(ctx, e)
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "audit_logs_pkey":
		return false, nil
	case errors.As(err, &pgErr) && pgErr.Code == "23503":
		return false, ErrAuditSubjectGone
	}
	return false, fmt.Errorf("create audit: %w", err)
}

func (r *AuditRepo) insert(ctx context.Context, e *domain.AuditEntry) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO audit_logs (id, org_id, actor_id, action, resource_type, resource_id, metadata, ip_address, user_agent, resource_name, actor_display_name, severity, category)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8::inet,$9,$10,$11,$12,$13)`,
		auditInsertArgs(e)...)
	return err
}

// auditInsertArgs are the values of an entry's row, in insert column order.
func auditInsertArgs(e *domain.AuditEntry) []any {
	metadata, _ := json.Marshal(e.Metadata)
	// Platform-level events (registration, login, password reset, …) have no
	// owning org; store NULL rather than the zero UUID so they satisfy the FK
	// and actually persist.
	var orgID *uuid.UUID
	if e.OrgID != uuid.Nil {
		orgID = &e.OrgID
	}
	return []any{e.ID, orgID, e.ActorID, e.Action, e.ResourceType, e.ResourceID, metadata, e.IPAddress,
		e.UserAgent, e.ResourceName, e.ActorDisplayName, e.Severity, e.Category}
}

// InsertWithEmail is the insert of e as a side write of a new email (see
// EmailRepo.CreateWithAttachmentsAnd): stored with the email, in its
// statement, and only when the email is new, so it is stored exactly once
// without an outbox effect, a round trip or a commit of its own. e.ID must
// be derived from the email's ID, as the email.received event's is.
func (r *AuditRepo) InsertWithEmail(e *domain.AuditEntry) EmailSideWrite {
	return EmailSideWrite{
		Query: `INSERT INTO audit_logs (id, org_id, actor_id, action, resource_type, resource_id, metadata, ip_address, user_agent, resource_name, actor_display_name, severity, category)
			SELECT $1::uuid, $2::uuid, $3::uuid, $4::text, $5::text, $6::uuid, $7::jsonb, $8::inet, $9::text, $10::text, $11::text, $12::text, $13::text FROM stored`,
		Args: auditInsertArgs(e),
	}
}

func (r *AuditRepo) List(ctx context.Context, orgID uuid.UUID, filter domain.AuditFilter, page, perPage int) ([]domain.AuditEntry, int, error) {
	query := `SELECT a.id, a.org_id, a.actor_id, COALESCE(u.email,''), a.action, a.resource_type, a.resource_id, a.metadata, host(a.ip_address), a.created_at, COALESCE(a.user_agent,''), COALESCE(a.resource_name,''), COALESCE(a.actor_display_name,''), COALESCE(a.severity,'info'), COALESCE(a.category,'') FROM audit_logs a LEFT JOIN users u ON a.actor_id = u.id WHERE a.org_id = $1`
	countQuery := `SELECT COUNT(*) FROM audit_logs a WHERE a.org_id = $1`
	args := []any{orgID}
	idx := 2

	if filter.ActorID != nil {
		query += fmt.Sprintf(` AND a.actor_id = $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.actor_id = $%d`, idx)
		args = append(args, *filter.ActorID)
		idx++
	}
	if filter.ActorEmail != nil {
		query += fmt.Sprintf(` AND u.email ILIKE '%%' || $%d || '%%'`, idx)
		countQuery += fmt.Sprintf(` AND EXISTS (SELECT 1 FROM users u2 WHERE u2.id = a.actor_id AND u2.email ILIKE '%%' || $%d || '%%')`, idx)
		args = append(args, *filter.ActorEmail)
		idx++
	}
	if filter.Action != nil {
		query += fmt.Sprintf(` AND a.action LIKE '%%' || $%d || '%%'`, idx)
		countQuery += fmt.Sprintf(` AND a.action LIKE '%%' || $%d || '%%'`, idx)
		args = append(args, *filter.Action)
		idx++
	}
	if filter.ResourceType != nil {
		query += fmt.Sprintf(` AND a.resource_type = $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.resource_type = $%d`, idx)
		args = append(args, *filter.ResourceType)
		idx++
	}
	if filter.DateFrom != nil {
		query += fmt.Sprintf(` AND a.created_at >= $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.created_at >= $%d`, idx)
		args = append(args, *filter.DateFrom)
		idx++
	}
	if filter.DateTo != nil {
		query += fmt.Sprintf(` AND a.created_at <= $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.created_at <= $%d`, idx)
		args = append(args, *filter.DateTo)
		idx++
	}
	if filter.Severity != nil {
		query += fmt.Sprintf(` AND a.severity = $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.severity = $%d`, idx)
		args = append(args, *filter.Severity)
		idx++
	}
	if filter.Category != nil {
		query += fmt.Sprintf(` AND a.category = $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.category = $%d`, idx)
		args = append(args, *filter.Category)
		idx++
	}
	if filter.ResourceName != nil {
		query += fmt.Sprintf(` AND a.resource_name ILIKE '%%' || $%d || '%%'`, idx)
		countQuery += fmt.Sprintf(` AND a.resource_name ILIKE '%%' || $%d || '%%'`, idx)
		args = append(args, *filter.ResourceName)
		idx++
	}

	var total int
	if err := r.db.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * perPage
	query += fmt.Sprintf(` ORDER BY a.created_at DESC LIMIT $%d OFFSET $%d`, idx, idx+1)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var entries []domain.AuditEntry
	for rows.Next() {
		var e domain.AuditEntry
		var metadata []byte
		if err := rows.Scan(&e.ID, &e.OrgID, &e.ActorID, &e.ActorEmail, &e.Action, &e.ResourceType, &e.ResourceID, &metadata, &e.IPAddress, &e.CreatedAt, &e.UserAgent, &e.ResourceName, &e.ActorDisplayName, &e.Severity, &e.Category); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal(metadata, &e.Metadata)
		entries = append(entries, e)
	}
	return entries, total, nil
}

// ListPlatform returns paginated platform-level audit events — those with no
// owning organization (org_id IS NULL), such as registration, login, password
// reset, account deletion, and session revocation. System-admin only.
func (r *AuditRepo) ListPlatform(ctx context.Context, filter domain.AuditFilter, page, perPage int) ([]domain.AuditEntry, int, error) {
	query := `SELECT a.id, a.actor_id, COALESCE(u.email,''), a.action, a.resource_type, a.resource_id, a.metadata, host(a.ip_address), a.created_at, COALESCE(a.user_agent,''), COALESCE(a.resource_name,''), COALESCE(a.actor_display_name,''), COALESCE(a.severity,'info'), COALESCE(a.category,'') FROM audit_logs a LEFT JOIN users u ON a.actor_id = u.id WHERE a.org_id IS NULL`
	countQuery := `SELECT COUNT(*) FROM audit_logs a WHERE a.org_id IS NULL`
	var args []any
	idx := 1

	if filter.ActorID != nil {
		query += fmt.Sprintf(` AND a.actor_id = $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.actor_id = $%d`, idx)
		args = append(args, *filter.ActorID)
		idx++
	}
	if filter.Action != nil {
		query += fmt.Sprintf(` AND a.action LIKE '%%' || $%d || '%%'`, idx)
		countQuery += fmt.Sprintf(` AND a.action LIKE '%%' || $%d || '%%'`, idx)
		args = append(args, *filter.Action)
		idx++
	}
	if filter.DateFrom != nil {
		query += fmt.Sprintf(` AND a.created_at >= $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.created_at >= $%d`, idx)
		args = append(args, *filter.DateFrom)
		idx++
	}
	if filter.DateTo != nil {
		query += fmt.Sprintf(` AND a.created_at <= $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.created_at <= $%d`, idx)
		args = append(args, *filter.DateTo)
		idx++
	}
	if filter.Severity != nil {
		query += fmt.Sprintf(` AND a.severity = $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.severity = $%d`, idx)
		args = append(args, *filter.Severity)
		idx++
	}
	if filter.Category != nil {
		query += fmt.Sprintf(` AND a.category = $%d`, idx)
		countQuery += fmt.Sprintf(` AND a.category = $%d`, idx)
		args = append(args, *filter.Category)
		idx++
	}

	var total int
	if err := r.db.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * perPage
	query += fmt.Sprintf(` ORDER BY a.created_at DESC LIMIT $%d OFFSET $%d`, idx, idx+1)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var entries []domain.AuditEntry
	for rows.Next() {
		var e domain.AuditEntry
		var metadata []byte
		if err := rows.Scan(&e.ID, &e.ActorID, &e.ActorEmail, &e.Action, &e.ResourceType, &e.ResourceID, &metadata, &e.IPAddress, &e.CreatedAt, &e.UserAgent, &e.ResourceName, &e.ActorDisplayName, &e.Severity, &e.Category); err != nil {
			return nil, 0, err
		}
		_ = json.Unmarshal(metadata, &e.Metadata)
		entries = append(entries, e)
	}
	return entries, total, nil
}

// ListAll returns up to 10,000 audit entries matching the filters without pagination (for export).
func (r *AuditRepo) ListAll(ctx context.Context, orgID uuid.UUID, filter domain.AuditFilter) ([]domain.AuditEntry, error) {
	const maxExportRows = 10000

	query := `SELECT a.id, a.org_id, a.actor_id, COALESCE(u.email,''), a.action, a.resource_type, a.resource_id, a.metadata, host(a.ip_address), a.created_at, COALESCE(a.user_agent,''), COALESCE(a.resource_name,''), COALESCE(a.actor_display_name,''), COALESCE(a.severity,'info'), COALESCE(a.category,'') FROM audit_logs a LEFT JOIN users u ON a.actor_id = u.id WHERE a.org_id = $1`
	args := []any{orgID}
	idx := 2

	if filter.ActorID != nil {
		query += fmt.Sprintf(` AND a.actor_id = $%d`, idx)
		args = append(args, *filter.ActorID)
		idx++
	}
	if filter.ActorEmail != nil {
		query += fmt.Sprintf(` AND u.email ILIKE '%%' || $%d || '%%'`, idx)
		args = append(args, *filter.ActorEmail)
		idx++
	}
	if filter.Action != nil {
		query += fmt.Sprintf(` AND a.action LIKE '%%' || $%d || '%%'`, idx)
		args = append(args, *filter.Action)
		idx++
	}
	if filter.ResourceType != nil {
		query += fmt.Sprintf(` AND a.resource_type = $%d`, idx)
		args = append(args, *filter.ResourceType)
		idx++
	}
	if filter.DateFrom != nil {
		query += fmt.Sprintf(` AND a.created_at >= $%d`, idx)
		args = append(args, *filter.DateFrom)
		idx++
	}
	if filter.DateTo != nil {
		query += fmt.Sprintf(` AND a.created_at <= $%d`, idx)
		args = append(args, *filter.DateTo)
		idx++
	}
	if filter.Severity != nil {
		query += fmt.Sprintf(` AND a.severity = $%d`, idx)
		args = append(args, *filter.Severity)
		idx++
	}
	if filter.Category != nil {
		query += fmt.Sprintf(` AND a.category = $%d`, idx)
		args = append(args, *filter.Category)
		idx++
	}
	if filter.ResourceName != nil {
		query += fmt.Sprintf(` AND a.resource_name ILIKE '%%' || $%d || '%%'`, idx)
		args = append(args, *filter.ResourceName)
		idx++
	}

	query += fmt.Sprintf(` ORDER BY a.created_at DESC LIMIT $%d`, idx)
	args = append(args, maxExportRows)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []domain.AuditEntry
	for rows.Next() {
		var e domain.AuditEntry
		var metadata []byte
		if err := rows.Scan(&e.ID, &e.OrgID, &e.ActorID, &e.ActorEmail, &e.Action, &e.ResourceType, &e.ResourceID, &metadata, &e.IPAddress, &e.CreatedAt, &e.UserAgent, &e.ResourceName, &e.ActorDisplayName, &e.Severity, &e.Category); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(metadata, &e.Metadata)
		entries = append(entries, e)
	}
	return entries, nil
}
