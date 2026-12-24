package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/database"
)

// ErrOwnerChanged refuses a transfer whose caller is no longer the owner:
// another transfer committed first.
var ErrOwnerChanged = errors.New("the platform owner changed while this request was being handled; reload and try again")

// ErrOwnerMustBeAdmin refuses to make an account that is not a system admin
// the owner.
var ErrOwnerMustBeAdmin = errors.New("the new platform owner must be a system admin")

// PlatformOwner is the platform owner and how they got the role.
type PlatformOwner struct {
	UserID         uuid.UUID  `json:"user_id"`
	Email          string     `json:"email"`
	DisplayName    string     `json:"display_name"`
	Since          time.Time  `json:"since"`
	AssignedVia    string     `json:"assigned_via"`
	PreviousUserID *uuid.UUID `json:"previous_user_id,omitempty"`
}

// PlatformOwnerRepo manages the single-row platform_owner table (000065).
type PlatformOwnerRepo struct {
	db database.DBTX
}

func NewPlatformOwnerRepo(db database.DBTX) *PlatformOwnerRepo {
	return &PlatformOwnerRepo{db: db}
}

// WithTx returns a repo that runs in tx.
func (r *PlatformOwnerRepo) WithTx(tx database.DBTX) *PlatformOwnerRepo {
	return &PlatformOwnerRepo{db: tx}
}

// Get returns the owner, or ErrNotFound before setup completes.
func (r *PlatformOwnerRepo) Get(ctx context.Context) (*PlatformOwner, error) {
	var o PlatformOwner
	err := r.db.QueryRow(ctx,
		`SELECT p.user_id, u.email, u.display_name, p.since, p.assigned_via, p.previous_user_id
		   FROM platform_owner p JOIN users u ON u.id = p.user_id`).
		Scan(&o.UserID, &o.Email, &o.DisplayName, &o.Since, &o.AssignedVia, &o.PreviousUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// IsOwner reports whether userID is the platform owner.
func (r *PlatformOwnerRepo) IsOwner(ctx context.Context, userID uuid.UUID) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform_owner WHERE user_id = $1)`, userID).Scan(&ok)
	return ok, err
}

// Assign makes userID the first owner (setup wizard). It does nothing when
// there already is one.
func (r *PlatformOwnerRepo) Assign(ctx context.Context, userID uuid.UUID, via string) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO platform_owner (id, user_id, assigned_via) VALUES (TRUE, $1, $2) ON CONFLICT (id) DO NOTHING`,
		userID, via)
	return ownerErr(err)
}

// Transfer hands the role from `from` to `to` as one compare-and-set
// UPDATE: it succeeds only while `from` is still the owner, so of two
// concurrent transfers the second waits for the first's row lock, then
// matches no row and gets ErrOwnerChanged. It runs under the system-admin
// advisory lock that account deletion and demotion take, so the new owner
// cannot lose the system-admin flag or be deleted between the check and the
// commit.
func (r *PlatformOwnerRepo) Transfer(ctx context.Context, from, to uuid.UUID) error {
	db, ok := r.db.(TxStarter)
	if !ok {
		return errors.New("transfer platform owner: transactions unavailable")
	}
	return InTx(ctx, db, func(tx pgx.Tx) error {
		if err := AdvisoryXactLockKey(ctx, tx, LockSystemAdmins, "all"); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx,
			`UPDATE platform_owner
			    SET user_id = $2, previous_user_id = $1, since = NOW(), assigned_via = 'transfer'
			  WHERE user_id = $1`, from, to)
		if err != nil {
			return ownerErr(err)
		}
		if tag.RowsAffected() == 0 {
			return ErrOwnerChanged
		}
		return nil
	})
}

// ownerErr maps the platform_owner_is_admin trigger's refusal.
func ownerErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23514" && pgErr.ConstraintName == "platform_owner_is_admin" {
		return ErrOwnerMustBeAdmin
	}
	return err
}

// isForeignKeyViolation reports a foreign-key refusal (23503).
func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// OwnerCandidate is a system admin the owner role can be handed to.
type OwnerCandidate struct {
	UserID      uuid.UUID `json:"user_id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
}

// TransferCandidates lists the system admins other than the owner, by
// email: the accounts a transfer may name.
func (r *PlatformOwnerRepo) TransferCandidates(ctx context.Context) ([]OwnerCandidate, error) {
	rows, err := r.db.Query(ctx,
		`SELECT u.id, u.email, u.display_name
		   FROM users u
		  WHERE u.is_system_admin
		    AND NOT EXISTS (SELECT 1 FROM platform_owner p WHERE p.user_id = u.id)
		  ORDER BY lower(u.email)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OwnerCandidate{}
	for rows.Next() {
		var c OwnerCandidate
		if err := rows.Scan(&c.UserID, &c.Email, &c.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
