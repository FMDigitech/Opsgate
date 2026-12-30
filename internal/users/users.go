// Package users gestisce gli utenti (locali o della directory aziendale) e i loro ruoli (admin / operator / sola lettura).
package users

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Role string

const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator" // what the "exec" level can do; privileged operations and decisions stay with admins
	RoleReadonly Role = "readonly"
)

func (r Role) Valid() bool { return r == RoleAdmin || r == RoleOperator || r == RoleReadonly }

// Rank orders the roles (higher = more rights) so that a person in several directory groups gets the highest.
func (r Role) Rank() int {
	switch r {
	case RoleAdmin:
		return 3
	case RoleOperator:
		return 2
	case RoleReadonly:
		return 1
	}
	return 0
}

var (
	ErrNotFound     = errors.New("user not found")
	ErrEmailTaken   = errors.New("email already in use")
	ErrNotLocal     = errors.New("this user signs in with the directory: it has no local password")
	ErrAlreadySetup = errors.New("administrator account already exists")
)

type User struct {
	ID           int64     `json:"id"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"-"`
	Role         Role      `json:"role"`
	Active       bool      `json:"active"`
	CreatedAt    time.Time `json:"created_at"`
	RealmID      *int64    `json:"realm_id"` // nil = local account
	TokenVersion int       `json:"-"`
	RealmEnabled bool      `json:"-"`
	// MustChangePassword blocks everything but the password change (generated first-admin password).
	MustChangePassword bool `json:"must_change_password"`
	Access                  // limits given by the directory groups; none for local accounts
}

type Repository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

const cols = `id, email, password_hash, role, active, created_at, realm_id, token_version, must_change_password, folder_ids, sections`

type scanner interface{ Scan(dest ...any) error }

func scanUser(row scanner) (*User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.Role, &u.Active, &u.CreatedAt, &u.RealmID, &u.TokenVersion, &u.MustChangePassword, &u.FolderIDs, &u.Sections)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	u.RealmEnabled = true
	return &u, err
}

func scan(row pgx.Row) (*User, error) { return scanUser(row) }

// GetByEmail prefers the local account when a directory account has the same name.
func (r *Repository) GetByEmail(ctx context.Context, email string) (*User, error) {
	return scan(r.db.QueryRow(ctx, `SELECT `+cols+` FROM users WHERE lower(email) = lower($1) ORDER BY realm_id NULLS FIRST LIMIT 1`, email))
}

func (r *Repository) GetByID(ctx context.Context, id int64) (*User, error) {
	var u User
	err := r.db.QueryRow(ctx, `
		SELECT u.id, u.email, u.password_hash, u.role, u.active, u.created_at, u.realm_id, u.token_version, u.must_change_password, u.folder_ids, u.sections,
		       COALESCE(ar.enabled, TRUE)
		FROM users u
		LEFT JOIN auth_realms ar ON ar.id = u.realm_id
		WHERE u.id = $1`, id).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.Role, &u.Active, &u.CreatedAt, &u.RealmID, &u.TokenVersion, &u.MustChangePassword, &u.FolderIDs, &u.Sections, &u.RealmEnabled,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

func (r *Repository) Count(ctx context.Context) (n int, err error) {
	err = r.db.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return
}

// CreateInitialAdmin creates the first local administrator atomically, failing with ErrAlreadySetup
// if any user already exists. The transaction-scoped advisory lock prevents concurrent requests
// from creating more than one initial admin on a fresh database.
func (r *Repository) CreateInitialAdmin(ctx context.Context, email, passwordHash string) (*User, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(78945612301)`); err != nil {
		return nil, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, ErrAlreadySetup
	}
	u, err := scan(tx.QueryRow(ctx,
		`INSERT INTO users (email, password_hash, role) VALUES ($1, $2, $3) RETURNING `+cols,
		email, passwordHash, RoleAdmin))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return u, nil
}

func (r *Repository) Create(ctx context.Context, email, passwordHash string, role Role) (*User, error) {
	u, err := scan(r.db.QueryRow(ctx,
		`INSERT INTO users (email, password_hash, role) VALUES ($1, $2, $3) RETURNING `+cols,
		email, passwordHash, role))
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return nil, ErrEmailTaken
	}
	return u, err
}

func (r *Repository) List(ctx context.Context) ([]User, error) {
	rows, err := r.db.Query(ctx, `SELECT `+cols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// Update changes the role and/or the active flag (nil = leave as it is).
func (r *Repository) Update(ctx context.Context, id int64, role *Role, active *bool) (*User, error) {
	return scan(r.db.QueryRow(ctx,
		`UPDATE users SET role = COALESCE($2, role), active = COALESCE($3, active) WHERE id = $1 RETURNING `+cols,
		id, role, active))
}

// SetPassword only applies to local accounts: a directory user has no password here.
// It also increments token_version to invalidate existing sessions immediately.
func (r *Repository) SetPassword(ctx context.Context, id int64, hash string) error {
	tag, err := r.db.Exec(ctx, `UPDATE users SET password_hash = $2, must_change_password = FALSE, token_version = token_version + 1 WHERE id = $1 AND realm_id IS NULL`, id, hash)
	if err == nil && tag.RowsAffected() == 0 {
		if _, gerr := r.GetByID(ctx, id); gerr != nil {
			return gerr
		}
		return ErrNotLocal
	}
	return err
}

// RequirePasswordChange makes the user choose a new password before doing anything else.
func (r *Repository) RequirePasswordChange(ctx context.Context, id int64) error {
	_, err := r.db.Exec(ctx, `UPDATE users SET must_change_password = TRUE WHERE id = $1`, id)
	return err
}

// BumpTokenVersion invalidates all active session cookies for the given user.
func (r *Repository) BumpTokenVersion(ctx context.Context, id int64) error {
	_, err := r.db.Exec(ctx, `UPDATE users SET token_version = token_version + 1 WHERE id = $1`, id)
	return err
}

// ActiveLocalAdmins counts the local administrators who can still sign in: the last one must never be demoted or
// disabled, or nobody could manage OpsGate when the directory is unreachable.
func (r *Repository) ActiveLocalAdmins(ctx context.Context) (n int, err error) {
	err = r.db.QueryRow(ctx, `SELECT count(*) FROM users WHERE role = 'admin' AND active AND realm_id IS NULL`).Scan(&n)
	return
}

func (r *Repository) CountByRealm(ctx context.Context, realmID int64) (n int, err error) {
	err = r.db.QueryRow(ctx, `SELECT count(*) FROM users WHERE realm_id = $1`, realmID).Scan(&n)
	return
}

// UpsertExternal creates the directory user at the first sign-in and refreshes role, limits, DN and groups at the next ones.
// A local account, or one of another directory, with the same login is a different account. It never switches a disabled user back on.
func (r *Repository) UpsertExternal(ctx context.Context, realmID int64, login, dn string, groups []string, role Role, access Access) (*User, error) {
	return scan(r.db.QueryRow(ctx, `
		INSERT INTO users (email, password_hash, role, realm_id, external_dn, directory_groups, folder_ids, sections) VALUES ($1, '', $2, $3, $4, $5, $6, $7)
		ON CONFLICT (lower(email), COALESCE(realm_id, 0)) DO UPDATE SET role = EXCLUDED.role, external_dn = EXCLUDED.external_dn,
		  directory_groups = EXCLUDED.directory_groups, folder_ids = EXCLUDED.folder_ids, sections = EXCLUDED.sections
		RETURNING `+cols, login, role, realmID, dn, groups, access.FolderIDs, access.Sections))
}
