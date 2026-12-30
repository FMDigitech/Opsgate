// Package inventory gestisce host, gruppi e tag colorati.
package inventory

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrNameTaken = errors.New("name already in use")
	ErrInvalid   = errors.New("invalid input")
)

type Group struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Tag struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type Host struct {
	FolderID       *int64    `json:"folder_id"`
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	Address        string    `json:"address"`
	Port           int       `json:"port"`
	Username       string    `json:"username"`
	CredentialID   int64     `json:"credential_id"`
	CredentialName string    `json:"credential_name"`
	GroupID        *int64    `json:"group_id"`
	GroupName      *string   `json:"group_name"`
	Profile        string    `json:"profile"`
	HostKey        *string   `json:"host_key"` // impronta fissata al primo collegamento
	Tags           []Tag     `json:"tags"`
	CreatedAt      time.Time `json:"created_at"`
}

type HostInput struct {
	FolderID     *int64  `json:"folder_id"`
	Name         string  `json:"name"`
	Address      string  `json:"address"`
	Port         int     `json:"port"`
	Username     string  `json:"username"`
	CredentialID int64   `json:"credential_id"`
	Password     string  `json:"password"` // opzionale, solo in ingresso: il gestore ne ricava una credenziale
	GroupID      *int64  `json:"group_id"`
	Profile      string  `json:"profile"`
	TagIDs       []int64 `json:"tag_ids"`
}

var (
	reAddress  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.:-]{0,251}[A-Za-z0-9])?$`) // hostname, IPv4, IPv6 senza parentesi
	reUsername = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]{0,63}$`)
	reColor    = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// ValidAddress: hostname or IP, as accepted for hosts.
func ValidAddress(s string) bool { return reAddress.MatchString(s) }

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

func (in *HostInput) Validate() error {
	switch {
	case in.Name == "" || len(in.Name) > 100:
		return invalid("name must be 1-100 characters")
	case !reAddress.MatchString(in.Address):
		return invalid("address must be a hostname or IP")
	case in.Port < 1 || in.Port > 65535:
		return invalid("port must be 1-65535")
	case !reUsername.MatchString(in.Username):
		return invalid("username is not valid")
	case in.CredentialID < 0:
		return invalid("invalid credential")
	case !policy.ValidProfile(in.Profile):
		return invalid("profile must be trusted or restricted")
	case len(in.TagIDs) > 50:
		return invalid("too many tags")
	}
	return nil
}

type Store struct{ db *pgxpool.Pool }

func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

// mapErr traduce gli errori di PostgreSQL più comuni.
func mapErr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return ErrNameTaken
		case "23001":
			return invalid("remove child folders first")
		case "23503":
			return invalid("credential, folder, group or tag does not exist, or the item is still in use")
		case "23514":
			return invalid("value out of range")
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// ---- gruppi ----

func (s *Store) ListGroups(ctx context.Context) ([]Group, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name FROM groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) CreateGroup(ctx context.Context, name string) (*Group, error) {
	if name == "" || len(name) > 100 {
		return nil, invalid("name must be 1-100 characters")
	}
	g := Group{Name: name}
	if err := s.db.QueryRow(ctx, `INSERT INTO groups (name) VALUES ($1) RETURNING id`, name).Scan(&g.ID); err != nil {
		return nil, mapErr(err)
	}
	return &g, nil
}

func (s *Store) DeleteGroup(ctx context.Context, id int64) (name string, err error) {
	err = s.db.QueryRow(ctx, `DELETE FROM groups WHERE id = $1 RETURNING name`, id).Scan(&name)
	return name, mapErr(err)
}

// ---- tag ----

func (s *Store) ListTags(ctx context.Context) ([]Tag, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, color FROM tags ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Color); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CreateTag(ctx context.Context, name, color string) (*Tag, error) {
	if name == "" || len(name) > 50 {
		return nil, invalid("name must be 1-50 characters")
	}
	if !reColor.MatchString(color) {
		return nil, invalid("color must be like #3b82f6")
	}
	t := Tag{Name: name, Color: color}
	if err := s.db.QueryRow(ctx, `INSERT INTO tags (name, color) VALUES ($1, $2) RETURNING id`, name, color).Scan(&t.ID); err != nil {
		return nil, mapErr(err)
	}
	return &t, nil
}

func (s *Store) DeleteTag(ctx context.Context, id int64) (name string, err error) {
	err = s.db.QueryRow(ctx, `DELETE FROM tags WHERE id = $1 RETURNING name`, id).Scan(&name)
	return name, mapErr(err)
}

// ---- host ----

const hostSelect = `
SELECT h.id, h.name, h.address, h.port, h.username, COALESCE(h.credential_id,0), COALESCE(c.name,''), h.folder_id,h.group_id, g.name,
       h.profile, h.host_key, h.created_at,
       COALESCE((SELECT json_agg(json_build_object('id', t.id, 'name', t.name, 'color', t.color) ORDER BY t.name)
                 FROM host_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ht.host_id = h.id), '[]'::json)
FROM hosts h
LEFT JOIN credentials c ON c.id = h.credential_id
LEFT JOIN groups g ON g.id = h.group_id`

func scanHost(row pgx.Row) (*Host, error) {
	var h Host
	err := row.Scan(&h.ID, &h.Name, &h.Address, &h.Port, &h.Username, &h.CredentialID, &h.CredentialName, &h.FolderID,
		&h.GroupID, &h.GroupName, &h.Profile, &h.HostKey, &h.CreatedAt, &h.Tags)
	if err != nil {
		return nil, mapErr(err)
	}
	return &h, nil
}

func (s *Store) GetHost(ctx context.Context, id int64) (*Host, error) {
	return scanHost(s.db.QueryRow(ctx, hostSelect+` WHERE h.id = $1`, id))
}

func (s *Store) ListHosts(ctx context.Context) ([]Host, error) {
	rows, err := s.db.Query(ctx, hostSelect+` ORDER BY h.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Host{}
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *h)
	}
	return out, rows.Err()
}

func (s *Store) CreateHost(ctx context.Context, in HostInput) (*Host, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	var id int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO hosts (name, address, port, username, credential_id, group_id, profile, folder_id)
			 VALUES ($1,$2,$3,$4,NULLIF($5,0),$6,$7,$8) RETURNING id`,
			in.Name, in.Address, in.Port, in.Username, in.CredentialID, in.GroupID, in.Profile, in.FolderID).Scan(&id); err != nil {
			return err
		}
		return setTags(ctx, tx, id, in.TagIDs)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetHost(ctx, id)
}

// UpdateHost sostituisce tutti i campi. Se cambiano indirizzo o porta, l'impronta della chiave si azzera
// (sarà fissata di nuovo al prossimo collegamento).
func (s *Store) UpdateHost(ctx context.Context, id int64, in HostInput) (*Host, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE hosts SET name=$2, address=$3, port=$4, username=$5, credential_id=NULLIF($6,0), group_id=$7, profile=$8, folder_id=$9,
			     host_key = CASE WHEN address = $3 AND port = $4 THEN host_key ELSE NULL END
			 WHERE id=$1`,
			id, in.Name, in.Address, in.Port, in.Username, in.CredentialID, in.GroupID, in.Profile, in.FolderID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return setTags(ctx, tx, id, in.TagIDs)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetHost(ctx, id)
}

func (s *Store) DeleteHost(ctx context.Context, id int64) (name string, err error) {
	err = s.db.QueryRow(ctx, `DELETE FROM hosts WHERE id = $1 RETURNING name`, id).Scan(&name)
	return name, mapErr(err)
}

// TrustHostKey fissa l'impronta solo se non ce n'è già una (primo collegamento). Restituisce true se l'ha fissata.
func (s *Store) TrustHostKey(ctx context.Context, id int64, fingerprint string) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE hosts SET host_key = $2 WHERE id = $1 AND host_key IS NULL`, id, fingerprint)
	return tag.RowsAffected() == 1, err
}

// ResetHostKey cancella l'impronta (host reinstallato): la prossima connessione ne fisserà una nuova.
func (s *Store) ResetHostKey(ctx context.Context, id int64) (name string, err error) {
	err = s.db.QueryRow(ctx, `UPDATE hosts SET host_key = NULL WHERE id = $1 RETURNING name`, id).Scan(&name)
	return name, mapErr(err)
}

func (s *Store) inTx(ctx context.Context, f func(pgx.Tx) error) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func setTags(ctx context.Context, tx pgx.Tx, hostID int64, tagIDs []int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM host_tags WHERE host_id = $1`, hostID); err != nil {
		return err
	}
	if len(tagIDs) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO host_tags (host_id, tag_id) SELECT $1, unnest($2::bigint[]) ON CONFLICT DO NOTHING`, hostID, tagIDs)
	return err
}
