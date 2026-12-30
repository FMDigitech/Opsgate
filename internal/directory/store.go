package directory

import (
	"context"
	"errors"
	"time"

	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/FMDigitech/opsgate/internal/users"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound  = errors.New("directory not found")
	ErrNameTaken = errors.New("name already in use")
	ErrInUse     = errors.New("people have signed in with this directory: disable it instead of deleting it")
)

// Mapping gives the members of one directory group a role, optionally limited to some folders and sections.
type Mapping struct {
	GroupDN string     `json:"group_dn"`
	Role    users.Role `json:"role"`
	users.Access
}

// View is a realm as the API shows it: never the service account password.
type View struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	Fingerprint string    `json:"fingerprint"`
	BaseDN      string    `json:"base_dn"`
	BindDN      string    `json:"bind_dn"`
	UserFilter  string    `json:"user_filter"`
	Nested      bool      `json:"nested"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	Mappings    []Mapping `json:"mappings"`
	Users       int       `json:"users"` // people who have signed in through this directory
}

type Store struct {
	db  *pgxpool.Pool
	box *crypto.Box
}

func NewStore(db *pgxpool.Pool, box *crypto.Box) *Store { return &Store{db: db, box: box} }

func (s *Store) Create(ctx context.Context, r Realm, createdBy int64) (*View, error) {
	sealed, err := s.box.Seal([]byte(r.BindSecret))
	if err != nil {
		return nil, err
	}
	var id int64
	err = s.db.QueryRow(ctx, `INSERT INTO auth_realms (name,url,fingerprint,base_dn,bind_dn,bind_secret,user_filter,nested,created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		r.Name, r.URL, r.Fingerprint, r.BaseDN, r.BindDN, sealed, r.UserFilter, r.Nested, createdBy).Scan(&id)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return nil, ErrNameTaken
	}
	if err != nil {
		return nil, err
	}
	return s.View(ctx, id)
}

const viewCols = `id,name,url,fingerprint,base_dn,bind_dn,user_filter,nested,enabled,created_at,(SELECT count(*) FROM users u WHERE u.realm_id = auth_realms.id)`

func scanView(row pgx.Row) (*View, error) {
	var v View
	err := row.Scan(&v.ID, &v.Name, &v.URL, &v.Fingerprint, &v.BaseDN, &v.BindDN, &v.UserFilter, &v.Nested, &v.Enabled, &v.CreatedAt, &v.Users)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	v.Mappings = []Mapping{}
	return &v, err
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func mappings(ctx context.Context, db querier, id int64) ([]Mapping, error) {
	rows, err := db.Query(ctx, `SELECT group_dn, role, folder_ids, sections FROM realm_group_roles WHERE realm_id = $1 ORDER BY group_dn`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Mapping{}
	for rows.Next() {
		var m Mapping
		if err := rows.Scan(&m.GroupDN, &m.Role, &m.FolderIDs, &m.Sections); err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

func (s *Store) View(ctx context.Context, id int64) (*View, error) {
	v, err := scanView(s.db.QueryRow(ctx, `SELECT `+viewCols+` FROM auth_realms WHERE id = $1`, id))
	if err != nil {
		return nil, err
	}
	v.Mappings, err = mappings(ctx, s.db, id)
	return v, err
}

func (s *Store) List(ctx context.Context) ([]View, error) {
	rows, err := s.db.Query(ctx, `SELECT `+viewCols+` FROM auth_realms ORDER BY name`)
	if err != nil {
		return nil, err
	}
	out := []View{}
	for rows.Next() {
		v, err := scanView(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *v)
	}
	rows.Close()
	for i := range out {
		if out[i].Mappings, err = mappings(ctx, s.db, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}

const realmCols = `id,name,url,fingerprint,base_dn,bind_dn,bind_secret,user_filter,nested,enabled`

func (s *Store) open(row pgx.Row) (*Realm, error) {
	var r Realm
	var sealed string
	err := row.Scan(&r.ID, &r.Name, &r.URL, &r.Fingerprint, &r.BaseDN, &r.BindDN, &sealed, &r.UserFilter, &r.Nested, &r.Enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	plain, err := s.box.Open(sealed)
	r.BindSecret = string(plain)
	return &r, err
}

// Realm returns one realm with its service account password in clear (server side only).
func (s *Store) Realm(ctx context.Context, id int64) (*Realm, error) {
	return s.open(s.db.QueryRow(ctx, `SELECT `+realmCols+` FROM auth_realms WHERE id = $1`, id))
}

// Enabled returns the realms people can sign in with, with the mapping of each, in creation order.
func (s *Store) Enabled(ctx context.Context) ([]Realm, map[int64][]Mapping, error) {
	rows, err := s.db.Query(ctx, `SELECT `+realmCols+` FROM auth_realms WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	var out []Realm
	for rows.Next() {
		r, err := s.open(rows)
		if err != nil {
			rows.Close()
			return nil, nil, err
		}
		out = append(out, *r)
	}
	rows.Close()
	maps := map[int64][]Mapping{}
	for _, r := range out {
		if maps[r.ID], err = mappings(ctx, s.db, r.ID); err != nil {
			return nil, nil, err
		}
	}
	return out, maps, rows.Err()
}

func (s *Store) SetEnabled(ctx context.Context, id int64, enabled bool) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `UPDATE auth_realms SET enabled = $2 WHERE id = $1 RETURNING name`, id, enabled).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

// SetMappings replaces the group-to-role list of a realm in one transaction, and applies it to the people who already
// signed in: a limit added now must not wait for their next sign-in. Folders that do not exist are dropped.
func (s *Store) SetMappings(ctx context.Context, id int64, list []Mapping) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if tag, err := tx.Exec(ctx, `DELETE FROM realm_group_roles WHERE realm_id = $1`, id); err != nil {
		return err
	} else if tag.RowsAffected() == 0 { // nothing to delete is fine, but the realm itself must exist
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM auth_realms WHERE id = $1)`, id).Scan(&ok); err != nil || !ok {
			return errors.Join(ErrNotFound, err)
		}
	}
	for _, m := range list {
		if _, err := tx.Exec(ctx, `INSERT INTO realm_group_roles (realm_id, group_dn, role, folder_ids, sections)
			VALUES ($1, $2, $3, CASE WHEN $4::bigint[] IS NOT NULL THEN ARRAY(SELECT id FROM host_folders WHERE id = ANY($4) ORDER BY id) END, $5)
			ON CONFLICT (realm_id, group_dn) DO UPDATE SET role = EXCLUDED.role, folder_ids = EXCLUDED.folder_ids, sections = EXCLUDED.sections`,
			id, NormDN(m.GroupDN), m.Role, m.FolderIDs, m.Sections); err != nil {
			return err
		}
	}
	if err := refreshAccess(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// refreshAccess recomputes role and limits of the people of a realm from the groups seen at their last sign-in. Who is
// in no mapped group any more is left with nothing and signed out; the next sign-in is refused.
func refreshAccess(ctx context.Context, tx pgx.Tx, realmID int64) error {
	list, err := mappings(ctx, tx, realmID) // as saved, without the folders that do not exist
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id, directory_groups FROM users WHERE realm_id = $1 FOR UPDATE`, realmID)
	if err != nil {
		return err
	}
	groups := map[int64][]string{}
	for rows.Next() {
		var id int64
		var g []string
		if err := rows.Scan(&id, &g); err != nil {
			rows.Close()
			return err
		}
		groups[id] = g
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, g := range groups {
		role, access, ok := ResolveRole(g, list)
		if !ok {
			role, access = users.RoleReadonly, users.Access{FolderIDs: []int64{}, Sections: []string{}}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET role = $2, folder_ids = $3, sections = $4, token_version = token_version + $5 WHERE id = $1`,
			id, role, access.FolderIDs, access.Sections, map[bool]int{true: 0, false: 1}[ok]); err != nil {
			return err
		}
	}
	return nil
}

// Delete refuses while people who signed in through the realm still exist: removing it would remove their history.
func (s *Store) Delete(ctx context.Context, id int64) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `DELETE FROM auth_realms WHERE id = $1 RETURNING name`, id).Scan(&name)
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", ErrNotFound
	case errors.As(err, &pg) && pg.Code == "23001", errors.As(err, &pg) && pg.Code == "23503":
		return "", ErrInUse
	}
	return name, err
}
