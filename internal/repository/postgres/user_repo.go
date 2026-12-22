package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/amjaradat01/burnerbyte/internal/database"
	"github.com/amjaradat01/burnerbyte/internal/domain"
)

var ErrConflict = errors.New("conflict: resource already exists")
var ErrNotFound = errors.New("resource not found")

type UserRepo struct {
	db database.DBTX
}

func NewUserRepo(db database.DBTX) *UserRepo {
	return &UserRepo{db: db}
}

func (r *UserRepo) WithTx(tx database.DBTX) *UserRepo {
	return &UserRepo{db: tx}
}

func (r *UserRepo) Create(ctx context.Context, u *domain.User) error {
	// users.email is compared exactly; store only the canonical form so an
	// address can't be registered twice with different case or spacing.
	u.Email = domain.NormalizeEmail(u.Email)
	_, err := r.db.Exec(ctx,
		`INSERT INTO users (id, email, display_name, password_hash, sso_provider, sso_subject, is_system_admin, email_verified, password_changed_at, auth_method_lock, max_sessions)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		u.ID, u.Email, u.DisplayName, u.PasswordHash,
		u.SSOProvider, u.SSOSubject, u.IsSystemAdmin, u.EmailVerified, u.PasswordChangedAt, u.AuthMethodLock, u.MaxSessions,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

// SignInMethods returns the ways the user can sign in, in the invite
// allowed_auth vocabulary: "password" when a password is set, and
// "sso:<provider>" for every linked identity (and the legacy sso_provider
// column).
func (r *UserRepo) SignInMethods(ctx context.Context, userID uuid.UUID) ([]string, error) {
	rows, err := r.db.Query(ctx,
		`SELECT 'password' FROM users WHERE id = $1 AND password_hash IS NOT NULL
		 UNION
		 SELECT 'sso:' || sso_provider FROM users WHERE id = $1 AND sso_provider IS NOT NULL AND sso_provider <> ''
		 UNION
		 SELECT 'sso:' || provider FROM user_sso_identities WHERE user_id = $1`, userID)
	if err != nil {
		return nil, fmt.Errorf("list sign-in methods: %w", err)
	}
	defer rows.Close()
	var methods []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		methods = append(methods, m)
	}
	return methods, rows.Err()
}

func (r *UserRepo) GetByID(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	return r.scanOne(ctx,
		`SELECT id, email, display_name, password_hash, sso_provider, sso_subject,
		        is_system_admin, email_verified, password_changed_at, timezone, date_format, time_format, auth_method_lock, max_sessions, created_at, updated_at
		 FROM users WHERE id = $1`, id)
}

func (r *UserRepo) GetByEmail(ctx context.Context, email string) (*domain.User, error) {
	return r.scanOne(ctx,
		`SELECT id, email, display_name, password_hash, sso_provider, sso_subject,
		        is_system_admin, email_verified, password_changed_at, timezone, date_format, time_format, auth_method_lock, max_sessions, created_at, updated_at
		 FROM users WHERE email = $1`, domain.NormalizeEmail(email))
}

func (r *UserRepo) Update(ctx context.Context, u *domain.User) error {
	u.Email = domain.NormalizeEmail(u.Email)
	_, err := r.db.Exec(ctx,
		`UPDATE users SET email=$1, display_name=$2, password_hash=$3,
		 sso_provider=$4, sso_subject=$5, is_system_admin=$6, email_verified=$7, password_changed_at=$8,
		 timezone=$9, date_format=$10, time_format=$11, auth_method_lock=$12, max_sessions=$13
		 WHERE id=$14`,
		u.Email, u.DisplayName, u.PasswordHash,
		u.SSOProvider, u.SSOSubject, u.IsSystemAdmin, u.EmailVerified, u.PasswordChangedAt,
		u.Timezone, u.DateFormat, u.TimeFormat, u.AuthMethodLock, u.MaxSessions, u.ID,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return fmt.Errorf("update user: %w", err)
	}
	return nil
}

func (r *UserRepo) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := r.db.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return nil
}

func (r *UserRepo) ListAll(ctx context.Context, page, perPage int) ([]domain.User, int, error) {
	var total int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("count users: %w", err)
	}
	offset := (page - 1) * perPage
	rows, err := r.db.Query(ctx,
		`SELECT u.id, u.email, u.display_name, u.sso_provider, u.sso_subject,
		        u.is_system_admin, u.email_verified, u.password_changed_at, u.auth_method_lock, u.max_sessions, u.created_at, u.updated_at,
		        (SELECT MAX(s.created_at) FROM sessions s WHERE s.user_id = u.id) AS last_login_at
		 FROM users u ORDER BY u.created_at DESC LIMIT $1 OFFSET $2`, perPage, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	var users []domain.User
	for rows.Next() {
		var u domain.User
		if err := rows.Scan(&u.ID, &u.Email, &u.DisplayName,
			&u.SSOProvider, &u.SSOSubject, &u.IsSystemAdmin, &u.EmailVerified,
			&u.PasswordChangedAt, &u.AuthMethodLock, &u.MaxSessions, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt); err != nil {
			return nil, 0, err
		}
		users = append(users, u)
	}
	return users, total, nil
}

func (r *UserRepo) scanOne(ctx context.Context, query string, args ...any) (*domain.User, error) {
	var u domain.User
	err := r.db.QueryRow(ctx, query, args...).Scan(
		&u.ID, &u.Email, &u.DisplayName, &u.PasswordHash,
		&u.SSOProvider, &u.SSOSubject, &u.IsSystemAdmin, &u.EmailVerified,
		&u.PasswordChangedAt, &u.Timezone, &u.DateFormat, &u.TimeFormat, &u.AuthMethodLock, &u.MaxSessions, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan user: %w", err)
	}
	return &u, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// AccountOrgRef names an organization in an account-deletion blocker.
type AccountOrgRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// AccountTeamRef names a team (and its organization) in an account-deletion
// blocker.
type AccountTeamRef struct {
	ID      uuid.UUID `json:"id"`
	Name    string    `json:"name"`
	OrgID   uuid.UUID `json:"org_id"`
	OrgName string    `json:"org_name"`
}

// OrgIDsWithRole lists, in id order, the organizations in which the user
// holds role. The order lets callers take per-org advisory locks in a
// consistent sequence.
func (r *UserRepo) OrgIDsWithRole(ctx context.Context, userID uuid.UUID, role string) ([]uuid.UUID, error) {
	return r.ids(ctx, `SELECT org_id FROM org_memberships WHERE user_id = $1 AND role = $2 ORDER BY org_id`, userID, role)
}

// TeamIDsWithRole lists, in id order, the teams in which the user holds role.
func (r *UserRepo) TeamIDsWithRole(ctx context.Context, userID uuid.UUID, role string) ([]uuid.UUID, error) {
	return r.ids(ctx, `SELECT team_id FROM team_memberships WHERE user_id = $1 AND role = $2 ORDER BY team_id`, userID, role)
}

// AccountAccessRows is what LockAccountAccessRows read under lock.
type AccountAccessRows struct {
	IsSystemAdmin bool
	// OrgRoles and TeamRoles map every org and team the user belongs to to
	// the user's role there.
	OrgRoles  map[uuid.UUID]string
	TeamRoles map[uuid.UUID]string
}

// LockAccountAccessRows locks the user's row and every one of its org and
// team membership rows FOR UPDATE, and returns what they hold. Run in the
// transaction that deletes the account: while it holds these rows nothing
// can promote or demote the user, so roles read here stay true until commit.
// Returns ErrNotFound when the user does not exist.
func (r *UserRepo) LockAccountAccessRows(ctx context.Context, userID uuid.UUID) (*AccountAccessRows, error) {
	out := &AccountAccessRows{OrgRoles: map[uuid.UUID]string{}, TeamRoles: map[uuid.UUID]string{}}
	err := r.db.QueryRow(ctx, `SELECT is_system_admin FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&out.IsSystemAdmin)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	for _, q := range []struct {
		sql string
		dst map[uuid.UUID]string
	}{
		{`SELECT org_id, role FROM org_memberships WHERE user_id = $1 ORDER BY org_id FOR UPDATE`, out.OrgRoles},
		{`SELECT team_id, role FROM team_memberships WHERE user_id = $1 ORDER BY team_id FOR UPDATE`, out.TeamRoles},
	} {
		rows, err := r.db.Query(ctx, q.sql, userID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id uuid.UUID
			var role string
			if err := rows.Scan(&id, &role); err != nil {
				rows.Close()
				return nil, err
			}
			q.dst[id] = role
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *UserRepo) ids(ctx context.Context, sql string, args ...any) ([]uuid.UUID, error) {
	rows, err := r.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// OrgsWhereSoleHolder lists the organizations in which the user is the only
// member holding role (e.g. the last owner), by name.
func (r *UserRepo) OrgsWhereSoleHolder(ctx context.Context, userID uuid.UUID, role string) ([]AccountOrgRef, error) {
	rows, err := r.db.Query(ctx,
		`SELECT o.id, o.name
		 FROM org_memberships m JOIN organizations o ON o.id = m.org_id
		 WHERE m.user_id = $1 AND m.role = $2
		   AND NOT EXISTS (SELECT 1 FROM org_memberships m2
		                   WHERE m2.org_id = m.org_id AND m2.role = $2 AND m2.user_id <> $1)
		 ORDER BY o.name, o.id`, userID, role)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountOrgRef{}
	for rows.Next() {
		var o AccountOrgRef
		if err := rows.Scan(&o.ID, &o.Name); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// TeamsWhereSoleHolder lists the teams in which the user is the only member
// holding role (e.g. the last lead), by organization and team name.
func (r *UserRepo) TeamsWhereSoleHolder(ctx context.Context, userID uuid.UUID, role string) ([]AccountTeamRef, error) {
	rows, err := r.db.Query(ctx,
		`SELECT t.id, t.name, o.id, o.name
		 FROM team_memberships tm
		 JOIN teams t ON t.id = tm.team_id
		 JOIN organizations o ON o.id = t.org_id
		 WHERE tm.user_id = $1 AND tm.role = $2
		   AND NOT EXISTS (SELECT 1 FROM team_memberships tm2
		                   WHERE tm2.team_id = tm.team_id AND tm2.role = $2 AND tm2.user_id <> $1)
		 ORDER BY o.name, t.name, t.id`, userID, role)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccountTeamRef{}
	for rows.Next() {
		var t AccountTeamRef
		if err := rows.Scan(&t.ID, &t.Name, &t.OrgID, &t.OrgName); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CountSystemAdmins returns how many accounts are system admins.
func (r *UserRepo) CountSystemAdmins(ctx context.Context) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE is_system_admin = TRUE`).Scan(&n)
	return n, err
}
