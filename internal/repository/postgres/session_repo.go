package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

// sessionColumns is the select list every session scan reads, in scan order.
const sessionColumns = `id, user_id, refresh_token_hash, token_family, host(ip_address), user_agent,
		        last_used_at, expires_at, revoked, created_at, sso_provider_name,
		        rotated_at, replaced_by, authenticated_at`

type SessionRepo struct {
	db database.DBTX
}

func NewSessionRepo(db database.DBTX) *SessionRepo {
	return &SessionRepo{db: db}
}

func (r *SessionRepo) WithTx(tx database.DBTX) *SessionRepo {
	return &SessionRepo{db: tx}
}

func (r *SessionRepo) Create(ctx context.Context, s *domain.Session) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO sessions (id, user_id, refresh_token_hash, token_family, ip_address, user_agent, expires_at, sso_provider_name, authenticated_at)
		 VALUES ($1, $2, $3, $4, $5::inet, $6, $7, $8, $9)`,
		s.ID, s.UserID, s.RefreshTokenHash, s.TokenFamily, s.IPAddress, s.UserAgent, s.ExpiresAt, s.SSOProviderName, s.AuthenticatedAt,
	)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (r *SessionRepo) GetByTokenHash(ctx context.Context, hash string) (*domain.Session, error) {
	return r.scanOne(ctx,
		`SELECT `+sessionColumns+`
		 FROM sessions WHERE refresh_token_hash = $1`, hash)
}

func (r *SessionRepo) ListByUser(ctx context.Context, userID uuid.UUID) ([]domain.Session, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+sessionColumns+`
		 FROM sessions WHERE user_id = $1 AND revoked = FALSE AND expires_at > NOW()
		 ORDER BY last_used_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	var sessions []domain.Session
	for rows.Next() {
		var s domain.Session
		if err := rows.Scan(&s.ID, &s.UserID, &s.RefreshTokenHash, &s.TokenFamily,
			&s.IPAddress, &s.UserAgent, &s.LastUsedAt, &s.ExpiresAt, &s.Revoked, &s.CreatedAt,
			&s.SSOProviderName, &s.RotatedAt, &s.ReplacedBy, &s.AuthenticatedAt); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sessions: %w", err)
	}
	return sessions, nil
}

func (r *SessionRepo) Revoke(ctx context.Context, id uuid.UUID) error {
	_, err := r.RevokeIfActive(ctx, id)
	return err
}

// RevokeIfActive atomically flips a live session to revoked and reports
// whether this call did it. Refresh rotation relies on it: two concurrent
// refreshes of the same token both read the session as live, but only one
// UPDATE can match "revoked = FALSE" — the loser sees false and treats the
// request as token reuse instead of minting a second token chain.
func (r *SessionRepo) RevokeIfActive(ctx context.Context, id uuid.UUID) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE sessions SET revoked = TRUE WHERE id = $1 AND revoked = FALSE`, id)
	if err != nil {
		return false, fmt.Errorf("revoke session: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// MarkRotated atomically retires a live session in favour of its successor:
// it is revoked, stamped with the rotation time and linked to the successor.
// It reports whether this call did it. Run it in the same transaction that
// inserts the successor: a concurrent refresh of the same token blocks on the
// row lock until that transaction ends, and then finds both the rotation and
// the successor committed (see AuthService.Refresh).
func (r *SessionRepo) MarkRotated(ctx context.Context, id, successorID uuid.UUID) (bool, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE sessions SET revoked = TRUE, rotated_at = NOW(), replaced_by = $2
		 WHERE id = $1 AND revoked = FALSE`, id, successorID)
	if err != nil {
		return false, fmt.Errorf("rotate session: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// GetByID returns a session by ID regardless of its state.
func (r *SessionRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.Session, error) {
	return r.scanOne(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE id = $1`, id)
}

// MarkAuthenticated records that the user just proved their identity for
// this (live) session, e.g. by re-authenticating with their identity
// provider. It reports whether a live session of the user was updated.
func (r *SessionRepo) MarkAuthenticated(ctx context.Context, userID, sessionID uuid.UUID) (bool, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE sessions SET authenticated_at = NOW()
		 WHERE id = $1 AND user_id = $2 AND revoked = FALSE AND expires_at > NOW()`, sessionID, userID)
	if err != nil {
		return false, fmt.Errorf("mark session authenticated: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (r *SessionRepo) RevokeAll(ctx context.Context, userID uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE sessions SET revoked = TRUE WHERE user_id = $1 AND revoked = FALSE`, userID)
	if err != nil {
		return fmt.Errorf("revoke all sessions: %w", err)
	}
	return nil
}

func (r *SessionRepo) RevokeAllCount(ctx context.Context, userID uuid.UUID) (int, error) {
	tag, err := r.db.Exec(ctx, `UPDATE sessions SET revoked = TRUE WHERE user_id = $1 AND revoked = FALSE`, userID)
	if err != nil {
		return 0, fmt.Errorf("revoke all sessions: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (r *SessionRepo) GetByIDForUser(ctx context.Context, userID, sessionID uuid.UUID) (*domain.Session, error) {
	return r.scanOne(ctx,
		`SELECT `+sessionColumns+`
		 FROM sessions WHERE id = $1 AND user_id = $2`, sessionID, userID)
}

func (r *SessionRepo) RevokeAllByUser(ctx context.Context, userID uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE sessions SET revoked = TRUE WHERE user_id = $1 AND revoked = FALSE`, userID)
	return err
}

// GetActiveByIDForUser returns the session only if it belongs to the user and
// is neither revoked nor expired.
func (r *SessionRepo) GetActiveByIDForUser(ctx context.Context, userID, sessionID uuid.UUID) (*domain.Session, error) {
	return r.scanOne(ctx,
		`SELECT `+sessionColumns+`
		 FROM sessions WHERE id = $1 AND user_id = $2 AND revoked = FALSE AND expires_at > NOW()`, sessionID, userID)
}

func (r *SessionRepo) RevokeForUser(ctx context.Context, userID, sessionID uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE sessions SET revoked = TRUE WHERE id = $1 AND user_id = $2`, sessionID, userID)
	if err != nil {
		return fmt.Errorf("revoke session for user: %w", err)
	}
	return nil
}

func (r *SessionRepo) RevokeAllExcept(ctx context.Context, userID uuid.UUID, exceptID uuid.UUID) error {
	_, err := r.db.Exec(ctx,
		`UPDATE sessions SET revoked = TRUE WHERE user_id = $1 AND revoked = FALSE AND id != $2`,
		userID, exceptID)
	if err != nil {
		return fmt.Errorf("revoke all except: %w", err)
	}
	return nil
}

func (r *SessionRepo) RevokeByFamily(ctx context.Context, family uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE sessions SET revoked = TRUE WHERE token_family = $1 AND revoked = FALSE`, family)
	if err != nil {
		return fmt.Errorf("revoke family: %w", err)
	}
	return nil
}

func (r *SessionRepo) UpdateLastUsed(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `UPDATE sessions SET last_used_at = NOW() WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("update last used: %w", err)
	}
	return nil
}

// DeleteExpired removes expired sessions in batches that skip rows another
// transaction holds (see deleteSkipLocked), so the cleanup never waits on or
// deadlocks with an account deletion removing the same sessions.
func (r *SessionRepo) DeleteExpired(ctx context.Context) (int64, error) {
	n, err := deleteSkipLocked(ctx, r.db, "sessions", `expires_at < NOW()`)
	if err != nil {
		return n, fmt.Errorf("delete expired: %w", err)
	}
	return n, nil
}

// CountActiveByUser returns the number of non-revoked, non-expired sessions for a user.
func (r *SessionRepo) CountActiveByUser(ctx context.Context, userID uuid.UUID) (int, error) {
	var count int
	err := r.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM sessions WHERE user_id = $1 AND revoked = FALSE AND expires_at > NOW()`,
		userID,
	).Scan(&count)
	if err != nil {
		// COUNT(*) should always return a row; if it doesn't, treat as 0 (defensive).
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, fmt.Errorf("count active sessions: %w", err)
	}
	return count, nil
}

// RevokeOldestExceeding revokes the oldest active sessions for a user,
// keeping only the `keep` most recent sessions active (ordered by last_used_at DESC, created_at DESC).
// Returns the number of sessions revoked. Idempotent: if active count ≤ keep, revokes nothing and returns 0.
// Uses FOR UPDATE SKIP LOCKED to prevent concurrent requests from revoking the same sessions.
func (r *SessionRepo) RevokeOldestExceeding(ctx context.Context, userID uuid.UUID, keep int) (int, error) {
	families, err := r.RevokeOldestExceedingFamilies(ctx, userID, keep)
	return len(families), err
}

// RevokeOldestExceedingFamilies is RevokeOldestExceeding returning the token
// family of each session it revoked, so the access tokens minted from those
// sign-ins can be cut off too.
func (r *SessionRepo) RevokeOldestExceedingFamilies(ctx context.Context, userID uuid.UUID, keep int) ([]uuid.UUID, error) {
	rows, err := r.db.Query(ctx,
		`WITH live AS (
			-- Locked on their own: PostgreSQL refuses FOR UPDATE in a query
			-- with a window function, which made every eviction fail.
			SELECT id, last_used_at, created_at
			FROM sessions
			WHERE user_id = $1 AND revoked = FALSE AND expires_at > NOW()
			FOR UPDATE SKIP LOCKED
		), ranked AS (
			SELECT id,
			       ROW_NUMBER() OVER (ORDER BY last_used_at DESC, created_at DESC) AS rn
			FROM live
		)
		UPDATE sessions SET revoked = TRUE
		WHERE id IN (SELECT id FROM ranked WHERE rn > $2)
		RETURNING token_family`,
		userID, keep,
	)
	if err != nil {
		return nil, fmt.Errorf("revoke oldest exceeding: %w", err)
	}
	defer rows.Close()
	var families []uuid.UUID
	for rows.Next() {
		var f uuid.UUID
		if err := rows.Scan(&f); err != nil {
			return nil, fmt.Errorf("scan revoked family: %w", err)
		}
		families = append(families, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("revoke oldest exceeding: %w", err)
	}
	return families, nil
}

func (r *SessionRepo) scanOne(ctx context.Context, query string, args ...any) (*domain.Session, error) {
	var s domain.Session
	err := r.db.QueryRow(ctx, query, args...).Scan(
		&s.ID, &s.UserID, &s.RefreshTokenHash, &s.TokenFamily,
		&s.IPAddress, &s.UserAgent, &s.LastUsedAt, &s.ExpiresAt, &s.Revoked, &s.CreatedAt,
		&s.SSOProviderName, &s.RotatedAt, &s.ReplacedBy, &s.AuthenticatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan session: %w", err)
	}
	return &s, nil
}

// FamilyActive reports whether the user's sign-in (token family) still has a
// session that is neither revoked nor expired. Every way a sign-in ends —
// sign-out, revocation, the session limit, refresh-token reuse, a password
// change, account deletion — leaves no such row, so long-lived connections
// use it to find out that the sign-in they were opened from is gone. A
// refresh replaces the live row inside one transaction, so a family is never
// seen without one mid-rotation.
func (r *SessionRepo) FamilyActive(ctx context.Context, userID, family uuid.UUID) (bool, error) {
	var live bool
	err := r.db.QueryRow(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM sessions
			WHERE token_family = $1 AND user_id = $2 AND revoked = FALSE AND expires_at > NOW()
		)`, family, userID).Scan(&live)
	if err != nil {
		return false, fmt.Errorf("check session family: %w", err)
	}
	return live, nil
}
