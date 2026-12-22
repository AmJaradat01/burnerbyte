package postgres

import (
	"context"
	"time"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/google/uuid"
)

type EmailVerificationToken struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	TokenHash string
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

type EmailVerificationRepo struct {
	db database.DBTX
}

func NewEmailVerificationRepo(db database.DBTX) *EmailVerificationRepo {
	return &EmailVerificationRepo{db: db}
}

func (r *EmailVerificationRepo) Create(ctx context.Context, userID uuid.UUID, tokenHash string, expiresAt time.Time) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO email_verification_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, $3)`,
		userID, tokenHash, expiresAt)
	return err
}

func (r *EmailVerificationRepo) Consume(ctx context.Context, tokenHash string) (*EmailVerificationToken, error) {
	var t EmailVerificationToken
	err := r.db.QueryRow(ctx,
		`UPDATE email_verification_tokens
		 SET used_at = now()
		 WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
		 RETURNING id, user_id, token_hash, expires_at, used_at, created_at`,
		tokenHash).Scan(&t.ID, &t.UserID, &t.TokenHash, &t.ExpiresAt, &t.UsedAt, &t.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *EmailVerificationRepo) InvalidateForUser(ctx context.Context, userID uuid.UUID) error {
	_, err := r.db.Exec(ctx,
		`UPDATE email_verification_tokens SET used_at = now() WHERE user_id = $1 AND used_at IS NULL`,
		userID)
	return err
}

// LatestIssuedAt returns when the newest verification token for the user was
// created. ok is false when the user has none.
func (r *EmailVerificationRepo) LatestIssuedAt(ctx context.Context, userID uuid.UUID) (t time.Time, ok bool, err error) {
	var latest *time.Time
	if err := r.db.QueryRow(ctx,
		`SELECT MAX(created_at) FROM email_verification_tokens WHERE user_id = $1`, userID).Scan(&latest); err != nil {
		return time.Time{}, false, err
	}
	if latest == nil {
		return time.Time{}, false, nil
	}
	return *latest, true, nil
}

// DeleteExpired removes expired verification tokens in batches that skip
// rows another transaction holds (see deleteSkipLocked).
func (r *EmailVerificationRepo) DeleteExpired(ctx context.Context) (int64, error) {
	return deleteSkipLocked(ctx, r.db, "email_verification_tokens", `expires_at < NOW()`)
}
