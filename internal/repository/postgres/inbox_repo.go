package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

type InboxRepo struct {
	db database.DBTX
}

func NewInboxRepo(db database.DBTX) *InboxRepo {
	return &InboxRepo{db: db}
}

func (r *InboxRepo) WithTx(tx database.DBTX) *InboxRepo {
	return &InboxRepo{db: tx}
}

func (r *InboxRepo) Create(ctx context.Context, i *domain.Inbox) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO inboxes (id, domain_assignment_id, domain_id, created_by, address, full_address, is_active, expires_at, original_ttl)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		i.ID, i.DomainAssignmentID, i.DomainID, i.CreatedBy, i.Address, i.FullAddress, i.IsActive, i.ExpiresAt, i.OriginalTTL)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return fmt.Errorf("create inbox: %w", err)
	}
	return nil
}

func (r *InboxRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.Inbox, error) {
	var i domain.Inbox
	err := r.db.QueryRow(ctx,
		`SELECT i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
		        (i.is_active AND i.expires_at > NOW()), i.expires_at, i.created_at, i.original_ttl, d.domain_name, d.org_id
		 FROM inboxes i JOIN domains d ON i.domain_id = d.id WHERE i.id = $1`, id).
		Scan(&i.ID, &i.DomainAssignmentID, &i.DomainID, &i.CreatedBy, &i.Address, &i.FullAddress,
			&i.IsActive, &i.ExpiresAt, &i.CreatedAt, &i.OriginalTTL, &i.DomainName, &i.OrgID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &i, nil
}

// DeliveryTarget is what storing a received email for an inbox needs to
// know, read by GetDeliveryTarget in one query.
type DeliveryTarget struct {
	// Inbox is the inbox (as GetByID returns it), or nil when no inbox has
	// the ID.
	Inbox *domain.Inbox
	// EmailStored reports that the email being delivered is stored already.
	EmailStored bool
	// HasAssignment reports that the inbox's domain assignment exists;
	// TeamID and AssignmentDomain are its team and its domain's name.
	HasAssignment    bool
	TeamID           uuid.UUID
	AssignmentDomain string
}

// GetDeliveryTarget reads, in one round trip, whether the email emailID is
// stored already (false when emailID is nil), the inbox inboxID and its
// domain assignment's team and domain: what smtpd otherwise asks for in
// three queries before storing an email.
func (r *InboxRepo) GetDeliveryTarget(ctx context.Context, inboxID uuid.UUID, emailID *uuid.UUID) (*DeliveryTarget, error) {
	var t DeliveryTarget
	var (
		id, asgID, domID, createdBy, orgID, teamID  *uuid.UUID
		address, fullAddress, domainName, asgDomain *string
		active                                      *bool
		expires, created                            *time.Time
		ttl                                         *string
	)
	err := r.db.QueryRow(ctx,
		`SELECT $2::uuid IS NOT NULL AND EXISTS (SELECT 1 FROM emails WHERE id = $2::uuid),
		        i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
		        (i.is_active AND i.expires_at > NOW()), i.expires_at, i.created_at, i.original_ttl, d.domain_name, d.org_id,
		        da.team_id, dd.domain_name
		   FROM (SELECT 1) AS one
		   LEFT JOIN (inboxes i JOIN domains d ON i.domain_id = d.id) ON i.id = $1
		   LEFT JOIN domain_assignments da ON da.id = i.domain_assignment_id
		   LEFT JOIN domains dd ON dd.id = da.domain_id`, inboxID, emailID).
		Scan(&t.EmailStored, &id, &asgID, &domID, &createdBy, &address, &fullAddress,
			&active, &expires, &created, &ttl, &domainName, &orgID, &teamID, &asgDomain)
	if err != nil {
		return nil, fmt.Errorf("delivery lookup: %w", err)
	}
	if id == nil {
		return &t, nil
	}
	in := &domain.Inbox{ID: *id, DomainAssignmentID: *asgID, DomainID: *domID, Address: *address,
		FullAddress: *fullAddress, IsActive: *active, ExpiresAt: *expires, CreatedAt: *created,
		OriginalTTL: ttl, DomainName: *domainName, OrgID: *orgID}
	if createdBy != nil {
		in.CreatedBy = *createdBy
	}
	t.Inbox = in
	if teamID != nil {
		t.HasAssignment, t.TeamID, t.AssignmentDomain = true, *teamID, *asgDomain
	}
	return &t, nil
}

func (r *InboxRepo) GetByFullAddress(ctx context.Context, addr string) (*domain.Inbox, error) {
	var i domain.Inbox
	err := r.db.QueryRow(ctx,
		`SELECT i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
		        (i.is_active AND i.expires_at > NOW()), i.expires_at, i.created_at, d.domain_name, d.org_id
		 FROM inboxes i JOIN domains d ON i.domain_id = d.id
		 WHERE i.full_address = $1 AND i.is_active = TRUE AND i.expires_at > NOW()`, addr).
		Scan(&i.ID, &i.DomainAssignmentID, &i.DomainID, &i.CreatedBy, &i.Address, &i.FullAddress,
			&i.IsActive, &i.ExpiresAt, &i.CreatedAt, &i.DomainName, &i.OrgID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &i, nil
}

// TeamIDOf returns the team whose domain assignment the inbox was created
// under. It is how an API key's team binding is enforced on the flat
// /inboxes and /emails routes. ErrNotFound when the inbox does not exist or
// its assignment is gone.
func (r *InboxRepo) TeamIDOf(ctx context.Context, inboxID uuid.UUID) (uuid.UUID, error) {
	var teamID uuid.UUID
	err := r.db.QueryRow(ctx,
		`SELECT da.team_id FROM inboxes i
		 JOIN domain_assignments da ON i.domain_assignment_id = da.id
		 WHERE i.id = $1`, inboxID).Scan(&teamID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, ErrNotFound
		}
		return uuid.Nil, fmt.Errorf("inbox team: %w", err)
	}
	return teamID, nil
}

func (r *InboxRepo) ListByUserWithStatus(ctx context.Context, userID uuid.UUID, status, search string, page, perPage int) ([]domain.Inbox, int, error) {
	return r.listByUser(ctx, userID, nil, status, search, page, perPage)
}

// ListByUserInTeamWithStatus is ListByUserWithStatus restricted to inboxes
// created on one team's domain assignments.
func (r *InboxRepo) ListByUserInTeamWithStatus(ctx context.Context, userID, teamID uuid.UUID, status, search string, page, perPage int) ([]domain.Inbox, int, error) {
	return r.listByUser(ctx, userID, []uuid.UUID{teamID}, status, search, page, perPage)
}

// ListByUserInTeamsWithStatus is ListByUserWithStatus restricted to inboxes
// created on the domain assignments of the given teams. An empty teamIDs
// matches nothing.
func (r *InboxRepo) ListByUserInTeamsWithStatus(ctx context.Context, userID uuid.UUID, teamIDs []uuid.UUID, status, search string, page, perPage int) ([]domain.Inbox, int, error) {
	if teamIDs == nil {
		teamIDs = []uuid.UUID{}
	}
	return r.listByUser(ctx, userID, teamIDs, status, search, page, perPage)
}

// InboxTeam is a team, with its org, that holds the domain assignment of at
// least one of a user's inboxes.
type InboxTeam struct {
	TeamID uuid.UUID
	OrgID  uuid.UUID
}

// ListInboxTeamsForUser returns the teams under which userID created inboxes
// and is still a member, each with the org that owns it. These are the only
// teams whose inboxes GetAccessibleByID would hand to the user.
func (r *InboxRepo) ListInboxTeamsForUser(ctx context.Context, userID uuid.UUID) ([]InboxTeam, error) {
	rows, err := r.db.Query(ctx,
		`SELECT DISTINCT da.team_id, t.org_id
		 FROM inboxes i
		 JOIN domains d ON i.domain_id = d.id
		 JOIN domain_assignments da ON da.id = i.domain_assignment_id
		 JOIN teams t ON t.id = da.team_id AND t.org_id = d.org_id
		 JOIN team_memberships tm ON tm.team_id = da.team_id AND tm.user_id = $1
		 WHERE i.created_by = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboxTeam
	for rows.Next() {
		var t InboxTeam
		if err := rows.Scan(&t.TeamID, &t.OrgID); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// listByUser lists userID's inboxes. A nil teamIDs lists across every team; a
// non-nil one (even empty) restricts the result to those teams' assignments.
func (r *InboxRepo) listByUser(ctx context.Context, userID uuid.UUID, teamIDs []uuid.UUID, status, search string, page, perPage int) ([]domain.Inbox, int, error) {
	return r.ListForUser(ctx, userID, teamIDs, domain.InboxFilter{Status: status, Search: search}, page, perPage)
}

// inboxSortOrder maps a sort order to its ORDER BY. Every order ends with the
// id, so rows that tie keep their place from one page to the next.
func inboxSortOrder(sort string) string {
	switch sort {
	case domain.InboxSortCreatedAsc:
		return `i.created_at ASC, i.id ASC`
	case domain.InboxSortExpiresAsc:
		return `i.expires_at ASC, i.id ASC`
	case domain.InboxSortExpiresDesc:
		return `i.expires_at DESC, i.id DESC`
	case domain.InboxSortLastMailDesc:
		// Inboxes without mail last.
		return `last_email_at DESC NULLS LAST, i.created_at DESC, i.id DESC`
	case domain.InboxSortLastMailAsc:
		return `last_email_at ASC NULLS LAST, i.created_at DESC, i.id DESC`
	default:
		return `i.created_at DESC, i.id DESC`
	}
}

// ListForUser lists userID's inboxes narrowed by f. A nil teamIDs lists
// across every team; a non-nil one (even empty) restricts the result to those
// teams' assignments. Each row carries its email and unread counts and the
// time of its newest email.
func (r *InboxRepo) ListForUser(ctx context.Context, userID uuid.UUID, teamIDs []uuid.UUID, f domain.InboxFilter, page, perPage int) ([]domain.Inbox, int, error) {
	args := []any{userID}
	where := `WHERE i.created_by = $1`
	switch f.Status {
	case domain.InboxStatusExpiring:
		args = append(args, domain.InboxExpiringSoon.Seconds())
		where += fmt.Sprintf(` AND i.is_active = TRUE AND i.expires_at > NOW() AND i.expires_at <= NOW() + make_interval(secs => $%d)`, len(args))
	default:
		where += statusClause(f.Status)
	}
	if teamIDs != nil {
		args = append(args, teamIDs)
		where += fmt.Sprintf(` AND da.team_id = ANY($%d::uuid[])`, len(args))
	}
	if f.TeamID != nil {
		args = append(args, *f.TeamID)
		where += fmt.Sprintf(` AND da.team_id = $%d`, len(args))
	}
	if f.DomainID != nil {
		args = append(args, *f.DomainID)
		where += fmt.Sprintf(` AND i.domain_id = $%d`, len(args))
	}
	if f.Search != "" {
		// Escape LIKE metacharacters so the search is a literal substring
		// match: "%" or "_" in the query used to act as wildcards.
		args = append(args, "%"+EscapeLike(f.Search)+"%")
		where += fmt.Sprintf(` AND i.full_address ILIKE $%d ESCAPE '\'`, len(args))
	}
	if f.HasUnread {
		where += ` AND EXISTS (SELECT 1 FROM emails e WHERE e.inbox_id = i.id AND e.is_read = FALSE)`
	}
	from := `FROM inboxes i
		 JOIN domains d ON i.domain_id = d.id
		 JOIN domain_assignments da ON da.id = i.domain_assignment_id `

	var total int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) `+from+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	if page < 1 {
		page = 1
	}
	offset := (page - 1) * perPage
	limitIdx, offsetIdx := len(args)+1, len(args)+2
	args = append(args, perPage, offset)
	rows, err := r.db.Query(ctx,
		`SELECT i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
		        (i.is_active AND i.expires_at > NOW()), i.expires_at, i.created_at, i.original_ttl, d.domain_name,
		        d.org_id, da.team_id,
		        (SELECT COUNT(*) FROM emails e WHERE e.inbox_id = i.id),
		        (SELECT COUNT(*) FROM emails e WHERE e.inbox_id = i.id AND e.is_read = FALSE),
		        (SELECT MAX(e.received_at) FROM emails e WHERE e.inbox_id = i.id) AS last_email_at
		 `+from+where+
			fmt.Sprintf(` ORDER BY %s LIMIT $%d OFFSET $%d`, inboxSortOrder(f.Sort), limitIdx, offsetIdx), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	inboxes := []domain.Inbox{}
	for rows.Next() {
		var i domain.Inbox
		if err := rows.Scan(&i.ID, &i.DomainAssignmentID, &i.DomainID, &i.CreatedBy, &i.Address, &i.FullAddress,
			&i.IsActive, &i.ExpiresAt, &i.CreatedAt, &i.OriginalTTL, &i.DomainName, &i.OrgID, &i.TeamID,
			&i.EmailCount, &i.UnreadCount, &i.LastEmailAt); err != nil {
			return nil, 0, err
		}
		inboxes = append(inboxes, i)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return inboxes, total, nil
}

func statusClause(status string) string {
	switch status {
	case domain.InboxStatusExpired:
		return " AND (i.is_active = FALSE OR i.expires_at <= NOW())"
	case domain.InboxStatusAll:
		return ""
	default:
		return " AND i.is_active = TRUE AND i.expires_at > NOW()"
	}
}

func (r *InboxRepo) ListByTeamWithStatus(ctx context.Context, teamID, userID uuid.UUID, status string, page, perPage int) ([]domain.Inbox, int, error) {
	return r.listByTeam(ctx, teamID, userID, status, page, perPage)
}

func (r *InboxRepo) listByTeam(ctx context.Context, teamID, userID uuid.UUID, status string, page, perPage int) ([]domain.Inbox, int, error) {
	sf := statusClause(status)

	var total int
	err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM inboxes i
		 JOIN domain_assignments da ON i.domain_assignment_id = da.id
		 WHERE da.team_id = $1 AND i.created_by = $2`+sf, teamID, userID).Scan(&total)
	if err != nil {
		return nil, 0, err
	}

	offset := (page - 1) * perPage
	rows, err := r.db.Query(ctx,
		`SELECT i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
		        (i.is_active AND i.expires_at > NOW()), i.expires_at, i.created_at, i.original_ttl, d.domain_name,
		        (SELECT COUNT(*) FROM emails e WHERE e.inbox_id = i.id),
		        (SELECT COUNT(*) FROM emails e WHERE e.inbox_id = i.id AND e.is_read = FALSE)
		 FROM inboxes i
		 JOIN domains d ON i.domain_id = d.id
		 JOIN domain_assignments da ON i.domain_assignment_id = da.id
		 WHERE da.team_id = $1 AND i.created_by = $2`+sf+`
		 ORDER BY i.created_at DESC LIMIT $3 OFFSET $4`, teamID, userID, perPage, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var inboxes []domain.Inbox
	for rows.Next() {
		var i domain.Inbox
		if err := rows.Scan(&i.ID, &i.DomainAssignmentID, &i.DomainID, &i.CreatedBy, &i.Address, &i.FullAddress,
			&i.IsActive, &i.ExpiresAt, &i.CreatedAt, &i.OriginalTTL, &i.DomainName, &i.EmailCount, &i.UnreadCount); err != nil {
			return nil, 0, err
		}
		inboxes = append(inboxes, i)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return inboxes, total, nil
}

// ExtendTTL moves a live inbox's expiry to newExpiry. Only an active,
// unexpired inbox is changed: an inbox the cleanup worker or a deactivation
// got to first is ErrNotFound, so it is never revived.
func (r *InboxRepo) ExtendTTL(ctx context.Context, id uuid.UUID, newExpiry time.Time) error {
	tag, err := r.db.Exec(ctx,
		`UPDATE inboxes SET expires_at = $1 WHERE id = $2 AND is_active = TRUE AND expires_at > NOW()`, newExpiry, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ExtendEmailsTTL moves the expiry of an inbox's stored emails out to
// newExpiry. Emails are stamped with the inbox's expiry when received, so
// without this an extended inbox kept losing its mail at the old deadline.
// Run it in the same transaction as ExtendTTL.
func (r *InboxRepo) ExtendEmailsTTL(ctx context.Context, inboxID uuid.UUID, newExpiry time.Time) error {
	_, err := r.db.Exec(ctx,
		`UPDATE emails SET expires_at = GREATEST(expires_at, $1) WHERE inbox_id = $2`, newExpiry, inboxID)
	return err
}

// EscapeLike escapes the LIKE/ILIKE metacharacters (backslash, % and _) for
// use with ESCAPE '\'.
func EscapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// GetAccessibleByID returns the inbox only when userID created it AND is still
// a member of the team that holds the inbox's domain assignment. Anything else
// (unknown id, someone else's inbox, a member who has since left or been
// removed from the team or org) is ErrNotFound, so callers can answer 404
// without revealing whether the inbox exists.
func (r *InboxRepo) GetAccessibleByID(ctx context.Context, id, userID uuid.UUID) (*domain.Inbox, error) {
	var i domain.Inbox
	err := r.db.QueryRow(ctx,
		`SELECT i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
		        (i.is_active AND i.expires_at > NOW()), i.expires_at, i.created_at, i.original_ttl,
		        d.domain_name, d.org_id, da.team_id
		 FROM inboxes i
		 JOIN domains d ON i.domain_id = d.id
		 JOIN domain_assignments da ON da.id = i.domain_assignment_id
		 JOIN teams t ON t.id = da.team_id AND t.org_id = d.org_id
		 JOIN team_memberships tm ON tm.team_id = da.team_id AND tm.user_id = $2
		 WHERE i.id = $1 AND i.created_by = $2`, id, userID).
		Scan(&i.ID, &i.DomainAssignmentID, &i.DomainID, &i.CreatedBy, &i.Address, &i.FullAddress,
			&i.IsActive, &i.ExpiresAt, &i.CreatedAt, &i.OriginalTTL, &i.DomainName, &i.OrgID, &i.TeamID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &i, nil
}

// expireReturning expires the active inboxes matched by where (which may use
// $1.. for args) and returns their full addresses so the caller can drop the
// Redis address keys. Expiring rather than deleting hands the rows to the
// cleanup worker, which removes emails and attachments on its normal path.
func (r *InboxRepo) expireReturning(ctx context.Context, where string, args ...any) ([]string, error) {
	rows, err := r.db.Query(ctx,
		`UPDATE inboxes i SET is_active = FALSE, expires_at = LEAST(i.expires_at, NOW())
		 WHERE i.is_active = TRUE AND i.expires_at > NOW() AND `+where+`
		 RETURNING i.full_address`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ExpireByAssignment expires every active inbox on a domain assignment.
func (r *InboxRepo) ExpireByAssignment(ctx context.Context, assignmentID uuid.UUID) ([]string, error) {
	return r.expireReturning(ctx, `i.domain_assignment_id = $1`, assignmentID)
}

// ExpireByDomain expires every active inbox on a domain.
func (r *InboxRepo) ExpireByDomain(ctx context.Context, domainID uuid.UUID) ([]string, error) {
	return r.expireReturning(ctx, `i.domain_id = $1`, domainID)
}

// ExpireByTeam expires every active inbox on any of the team's assignments.
func (r *InboxRepo) ExpireByTeam(ctx context.Context, teamID uuid.UUID) ([]string, error) {
	return r.expireReturning(ctx,
		`i.domain_assignment_id IN (SELECT id FROM domain_assignments WHERE team_id = $1)`, teamID)
}

// ExpireForUserInTeam expires the user's active inboxes on the team's assignments.
func (r *InboxRepo) ExpireForUserInTeam(ctx context.Context, userID, teamID uuid.UUID) ([]string, error) {
	return r.expireReturning(ctx,
		`i.created_by = $1 AND i.domain_assignment_id IN (SELECT id FROM domain_assignments WHERE team_id = $2)`,
		userID, teamID)
}

// ExpireForUserInOrg expires the user's active inboxes on the org's domains.
func (r *InboxRepo) ExpireForUserInOrg(ctx context.Context, userID, orgID uuid.UUID) ([]string, error) {
	return r.expireReturning(ctx,
		`i.created_by = $1 AND i.domain_id IN (SELECT id FROM domains WHERE org_id = $2)`, userID, orgID)
}

// ExpireAllForUser expires every active inbox the user created, on any
// domain. Used when the account is deleted, before created_by is cleared.
func (r *InboxRepo) ExpireAllForUser(ctx context.Context, userID uuid.UUID) ([]string, error) {
	return r.expireReturning(ctx, `i.created_by = $1`, userID)
}

// ExpireOldestForUser expires the user's oldest active inboxes so that at most
// keep remain active. Used to bound the public demo user's inboxes.
func (r *InboxRepo) ExpireOldestForUser(ctx context.Context, userID uuid.UUID, keep int) ([]string, error) {
	if keep < 0 {
		keep = 0
	}
	return r.expireReturning(ctx,
		`i.id IN (SELECT id FROM inboxes WHERE created_by = $1 AND is_active = TRUE AND expires_at > NOW()
		          ORDER BY created_at DESC OFFSET $2)`, userID, keep)
}

// WaitForCreates waits for the inbox creations in flight on the named domain
// to finish (see WaitForInboxCreates).
func (r *InboxRepo) WaitForCreates(ctx context.Context, domainName string) error {
	return WaitForInboxCreates(ctx, r.db, domainName)
}

// LockTeamInboxAddresses locks the team's domain assignments and returns the
// full address of every inbox on them. Run it in the transaction that deletes
// the team: the row locks make a concurrent inbox create on those assignments
// wait (its foreign-key check needs the assignment row) and then fail, so the
// list holds every inbox the deletion's cascade removes.
func (r *InboxRepo) LockTeamInboxAddresses(ctx context.Context, teamID uuid.UUID) ([]string, error) {
	if _, err := r.db.Exec(ctx,
		`SELECT id FROM domain_assignments WHERE team_id = $1 ORDER BY id FOR UPDATE`, teamID); err != nil {
		return nil, fmt.Errorf("lock team assignments: %w", err)
	}
	return r.addresses(ctx,
		`SELECT i.full_address FROM inboxes i
		 WHERE i.domain_assignment_id IN (SELECT id FROM domain_assignments WHERE team_id = $1)`, teamID)
}

// LockOrgInboxAddresses locks the org's domains and returns the full address
// of every inbox on them, for the transaction that deletes the org (see
// LockTeamInboxAddresses).
func (r *InboxRepo) LockOrgInboxAddresses(ctx context.Context, orgID uuid.UUID) ([]string, error) {
	if _, err := r.db.Exec(ctx,
		`SELECT id FROM domains WHERE org_id = $1 ORDER BY id FOR UPDATE`, orgID); err != nil {
		return nil, fmt.Errorf("lock org domains: %w", err)
	}
	return r.addresses(ctx,
		`SELECT i.full_address FROM inboxes i
		 WHERE i.domain_id IN (SELECT id FROM domains WHERE org_id = $1)`, orgID)
}

// LockDomainInboxAddresses locks the domain row and returns the full address
// of every inbox on it, for the transaction that deletes the domain (see
// LockTeamInboxAddresses).
func (r *InboxRepo) LockDomainInboxAddresses(ctx context.Context, domainID uuid.UUID) ([]string, error) {
	if _, err := r.db.Exec(ctx,
		`SELECT id FROM domains WHERE id = $1 FOR UPDATE`, domainID); err != nil {
		return nil, fmt.Errorf("lock domain: %w", err)
	}
	return r.addresses(ctx,
		`SELECT i.full_address FROM inboxes i WHERE i.domain_id = $1`, domainID)
}

// LockForInboxCreate takes the row locks an inbox create holds until it
// commits: FOR KEY SHARE on the domain, the domain assignment and the
// creator's team membership, in that order. Every path that removes one of
// those rows and drops the routing keys of the inboxes going with it (org,
// domain, team and member removal) locks or deletes the row first, so it
// either waits for the create to commit and then sees its inbox, or commits
// first and makes this return ErrNotFound. FOR KEY SHARE does not conflict
// with other creates or with updates that leave the key alone, so creates
// do not serialize on it.
//
// The order matches the deleters (domains before assignments before
// memberships), which keeps an org or team deletion and a create from
// deadlocking on each other.
func (r *InboxRepo) LockForInboxCreate(ctx context.Context, domainID, assignmentID, teamID, userID uuid.UUID) error {
	var one int
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`SELECT 1 FROM domains WHERE id = $1 FOR KEY SHARE`, []any{domainID}},
		{`SELECT 1 FROM domain_assignments WHERE id = $1 AND team_id = $2 AND domain_id = $3 FOR KEY SHARE`, []any{assignmentID, teamID, domainID}},
		{`SELECT 1 FROM team_memberships WHERE team_id = $1 AND user_id = $2 FOR KEY SHARE`, []any{teamID, userID}},
	} {
		if err := r.db.QueryRow(ctx, q.sql, q.args...).Scan(&one); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
	}
	return nil
}

func (r *InboxRepo) addresses(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListActiveByAssignment lists the active inboxes on one domain assignment,
// with creator email and email count, for the unassign-conflict response.
func (r *InboxRepo) ListActiveByAssignment(ctx context.Context, assignmentID uuid.UUID) ([]DomainInboxImpact, error) {
	return r.listImpact(ctx, `i.domain_assignment_id = $1`, assignmentID)
}

func (r *InboxRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `DELETE FROM inboxes WHERE id = $1`, id)
	return err
}

// LockOwnedForDelete locks the inboxes among ids that userID created, FOR
// UPDATE in id order (the order LockScopeRows takes inbox rows in), and
// returns those still accessible to the user: created by them on a team they
// are still a member of (the GetAccessibleByID rule), with their email counts.
// Run it in the transaction that deletes them, after the user's access lock.
func (r *InboxRepo) LockOwnedForDelete(ctx context.Context, userID uuid.UUID, ids []uuid.UUID) ([]domain.Inbox, error) {
	if _, err := r.db.Exec(ctx,
		`SELECT id FROM inboxes WHERE id = ANY($1::uuid[]) AND created_by = $2 ORDER BY id FOR UPDATE`, ids, userID); err != nil {
		return nil, fmt.Errorf("lock inboxes: %w", err)
	}
	rows, err := r.db.Query(ctx,
		`SELECT i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
		        (i.is_active AND i.expires_at > NOW()), i.expires_at, i.created_at, i.original_ttl,
		        d.domain_name, d.org_id, da.team_id,
		        (SELECT COUNT(*) FROM emails e WHERE e.inbox_id = i.id)
		 FROM inboxes i
		 JOIN domains d ON i.domain_id = d.id
		 JOIN domain_assignments da ON da.id = i.domain_assignment_id
		 JOIN teams t ON t.id = da.team_id AND t.org_id = d.org_id
		 JOIN team_memberships tm ON tm.team_id = da.team_id AND tm.user_id = $2
		 WHERE i.id = ANY($1::uuid[]) AND i.created_by = $2
		 ORDER BY i.id`, ids, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Inbox, error) {
		var i domain.Inbox
		err := row.Scan(&i.ID, &i.DomainAssignmentID, &i.DomainID, &i.CreatedBy, &i.Address, &i.FullAddress,
			&i.IsActive, &i.ExpiresAt, &i.CreatedAt, &i.OriginalTTL, &i.DomainName, &i.OrgID, &i.TeamID, &i.EmailCount)
		return i, err
	})
}

// DeleteMany deletes the inboxes among ids and returns the ids it deleted.
// Their emails, attachments and notifications go with them (ON DELETE
// CASCADE; the attachments trigger queues the stored objects).
func (r *InboxRepo) DeleteMany(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	rows, err := r.db.Query(ctx, `DELETE FROM inboxes WHERE id = ANY($1::uuid[]) RETURNING id`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func (r *InboxRepo) Deactivate(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE inboxes SET is_active = FALSE WHERE id = $1`, id)
	return err
}

func (r *InboxRepo) CountActiveByAssignment(ctx context.Context, assignmentID uuid.UUID) (int, error) {
	var count int
	err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM inboxes WHERE domain_assignment_id = $1 AND is_active = TRUE AND expires_at > NOW()`, assignmentID).Scan(&count)
	return count, err
}

func (r *InboxRepo) CountActiveByDomain(ctx context.Context, domainID uuid.UUID) (int, error) {
	var count int
	err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM inboxes WHERE domain_id = $1 AND is_active = TRUE AND expires_at > NOW()`, domainID).Scan(&count)
	return count, err
}

func (r *InboxRepo) CountActiveByUser(ctx context.Context, userID uuid.UUID) (int, error) {
	var count int
	err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM inboxes WHERE created_by = $1 AND is_active = TRUE AND expires_at > NOW()`, userID).Scan(&count)
	return count, err
}

// DomainInboxImpact holds an active inbox with its creator email and email count.
type DomainInboxImpact struct {
	ID             uuid.UUID `json:"id"`
	Address        string    `json:"address"`
	FullAddress    string    `json:"full_address"`
	IsActive       bool      `json:"is_active"`
	ExpiresAt      time.Time `json:"expires_at"`
	CreatedAt      time.Time `json:"created_at"`
	DomainName     string    `json:"domain_name"`
	CreatedByEmail string    `json:"created_by_email,omitempty"`
	EmailCount     int       `json:"email_count"`
}

func (r *InboxRepo) ListActiveByDomain(ctx context.Context, domainID uuid.UUID) ([]DomainInboxImpact, error) {
	return r.listImpact(ctx, `i.domain_id = $1`, domainID)
}

func (r *InboxRepo) listImpact(ctx context.Context, where string, args ...any) ([]DomainInboxImpact, error) {
	rows, err := r.db.Query(ctx,
		`SELECT i.id, i.address, i.full_address, i.is_active, i.expires_at, i.created_at,
		        d.domain_name, COALESCE(u.email, '') as created_by_email,
		        (SELECT COUNT(*) FROM emails e WHERE e.inbox_id = i.id) as email_count
		 FROM inboxes i
		 JOIN domains d ON i.domain_id = d.id
		 LEFT JOIN users u ON i.created_by = u.id
		 WHERE `+where+` AND i.is_active = TRUE AND i.expires_at > NOW()
		 ORDER BY i.created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []DomainInboxImpact
	for rows.Next() {
		var item DomainInboxImpact
		if err := rows.Scan(&item.ID, &item.Address, &item.FullAddress, &item.IsActive, &item.ExpiresAt, &item.CreatedAt,
			&item.DomainName, &item.CreatedByEmail, &item.EmailCount); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// DeleteExpiredBatch deletes up to limit inboxes whose TTL has elapsed and
// returns exactly the rows it removed, joined to their domain, org and team,
// so the cleanup worker can announce inbox.expired for each of them.
//
// It runs as one transaction that never waits for a lock, so it can never
// be part of a deadlock, with account deletion or anything else:
//
//  1. the expired inboxes are locked FOR UPDATE SKIP LOCKED. One being
//     extended right now (its row locked by the extend's UPDATE), expired by
//     a removal, or receiving mail is skipped rather than announced and kept
//     alive; several workers can run side by side without deleting or
//     announcing the same row twice;
//  2. their notifications, which the delete cascades to, are locked the same
//     way. An inbox with a notification another transaction holds (an
//     account deletion removing its user's notifications) is left for the
//     next run; deleting it now would wait for that transaction, which is
//     itself about to wait for this one to clear the inbox's creator. The
//     next expired inboxes take its place, so a batch comes back short only
//     when nothing else is left to delete;
//  3. the remaining inboxes are deleted, and an inbox is announced if and
//     only if it was deleted.
//
// A deadlock or serialization failure all the same runs the whole
// transaction again (InTx). The org and team come from LEFT JOINs, so a row
// is returned (with zero ids) even when its domain or assignment is already
// gone.
func (r *InboxRepo) DeleteExpiredBatch(ctx context.Context, limit int) ([]domain.Inbox, error) {
	if limit <= 0 {
		limit = 1
	}
	db, ok := r.db.(TxStarter)
	if !ok {
		return nil, errors.New("delete expired inboxes: repository has no transaction support")
	}
	var inboxes []domain.Inbox
	err := InTx(ctx, db, func(tx pgx.Tx) error {
		inboxes = nil
		// Busy inboxes are replaced by the next expired ones, so the batch
		// stays full while there is anything left to delete: the worker
		// reads a short batch as "nothing left" and ends its run, and one
		// busy row used to end it early.
		var victims, seen []uuid.UUID
		for len(victims) < limit {
			more, err := collectIDs(ctx, tx,
				`SELECT id FROM inboxes WHERE expires_at < NOW() AND id <> ALL($2)
				 ORDER BY expires_at LIMIT $1 FOR UPDATE SKIP LOCKED`, limit-len(victims), nonNilIDs(seen))
			if err != nil {
				return err
			}
			if len(more) == 0 {
				break
			}
			seen = append(seen, more...)
			locked, err := collectIDs(ctx, tx,
				`SELECT id FROM notifications WHERE inbox_id = ANY($1) FOR UPDATE SKIP LOCKED`, more)
			if err != nil {
				return err
			}
			busy, err := collectIDs(ctx, tx,
				`SELECT DISTINCT inbox_id FROM notifications WHERE inbox_id = ANY($1) AND id <> ALL($2)`, more, nonNilIDs(locked))
			if err != nil {
				return err
			}
			victims = append(victims, withoutIDs(more, busy)...)
		}
		if len(victims) == 0 {
			return nil
		}
		rows, err := tx.Query(ctx,
			`WITH deleted AS (
			   DELETE FROM inboxes i
			   WHERE i.id = ANY($1) AND i.expires_at < NOW()
			   RETURNING i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
			             i.expires_at, i.created_at
			 )
			 SELECT del.id, del.domain_assignment_id, del.domain_id,
			        COALESCE(del.created_by, '00000000-0000-0000-0000-000000000000'::uuid),
			        del.address, del.full_address, del.expires_at, del.created_at,
			        COALESCE(d.domain_name, ''),
			        COALESCE(d.org_id, '00000000-0000-0000-0000-000000000000'::uuid),
			        COALESCE(da.team_id, '00000000-0000-0000-0000-000000000000'::uuid)
			 FROM deleted del
			 LEFT JOIN domains d ON d.id = del.domain_id
			 LEFT JOIN domain_assignments da ON da.id = del.domain_assignment_id
			 ORDER BY del.expires_at`, victims)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var i domain.Inbox
			if err := rows.Scan(&i.ID, &i.DomainAssignmentID, &i.DomainID, &i.CreatedBy, &i.Address, &i.FullAddress,
				&i.ExpiresAt, &i.CreatedAt, &i.DomainName, &i.OrgID, &i.TeamID); err != nil {
				return err
			}
			inboxes = append(inboxes, i)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return inboxes, nil
}

// nonNilIDs returns ids, or an empty slice for nil, so it binds as an empty
// array rather than NULL (x <> ALL(NULL) is NULL, which matches no row).
func nonNilIDs(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// collectIDs runs a query returning one uuid column.
func collectIDs(ctx context.Context, db database.DBTX, sql string, args ...any) ([]uuid.UUID, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// withoutIDs returns ids without any of drop.
func withoutIDs(ids, drop []uuid.UUID) []uuid.UUID {
	if len(drop) == 0 {
		return ids
	}
	skip := make(map[uuid.UUID]struct{}, len(drop))
	for _, id := range drop {
		skip[id] = struct{}{}
	}
	out := ids[:0]
	for _, id := range ids {
		if _, ok := skip[id]; !ok {
			out = append(out, id)
		}
	}
	return out
}

func (r *InboxRepo) ListActive(ctx context.Context) ([]domain.Inbox, error) {
	rows, err := r.db.Query(ctx,
		`SELECT i.id, i.domain_assignment_id, i.domain_id, i.created_by, i.address, i.full_address,
		        i.is_active, i.expires_at, i.created_at, d.domain_name
		 FROM inboxes i JOIN domains d ON i.domain_id = d.id
		 WHERE i.is_active = TRUE AND i.expires_at > NOW()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var inboxes []domain.Inbox
	for rows.Next() {
		var i domain.Inbox
		if err := rows.Scan(&i.ID, &i.DomainAssignmentID, &i.DomainID, &i.CreatedBy, &i.Address, &i.FullAddress,
			&i.IsActive, &i.ExpiresAt, &i.CreatedAt, &i.DomainName); err != nil {
			return nil, err
		}
		inboxes = append(inboxes, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return inboxes, nil
}

// CountEmails returns how many emails the inbox currently holds.
func (r *InboxRepo) CountEmails(ctx context.Context, inboxID uuid.UUID) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM emails WHERE inbox_id = $1`, inboxID).Scan(&n)
	return n, err
}
