// Package credentials è l'archivio cifrato di chiavi SSH e password. Il segreto non esce mai
// dall'API: solo Reveal lo decifra, ad uso interno (SSH in M1).
package credentials

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/ssh"
)

const (
	KindSSHKey   = "ssh_key"
	KindPassword = "password"
	maxSecret    = 32 << 10
)

var (
	ErrNotFound  = errors.New("credential not found")
	ErrNameTaken = errors.New("credential name already in use")
	ErrInvalid   = errors.New("invalid credential")
	ErrInUse     = errors.New("credential is used by one or more hosts")
)

type Credential struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	Kind          string    `json:"kind"`
	Username      string    `json:"username"`
	HasPassphrase bool      `json:"has_passphrase"`
	HostCount     int       `json:"host_count"`
	CreatedAt     time.Time `json:"created_at"`
}

var reUsername = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]{0,63}$`)

type Store struct {
	db  *pgxpool.Pool
	box *crypto.Box
}

func NewStore(db *pgxpool.Pool, box *crypto.Box) *Store { return &Store{db: db, box: box} }

func validate(name, kind, username, secret, passphrase string) error {
	if name == "" || len(name) > 100 {
		return fmt.Errorf("%w: name must be 1-100 characters", ErrInvalid)
	}
	if username != "" && !reUsername.MatchString(username) {
		return fmt.Errorf("%w: username is not valid", ErrInvalid)
	}
	if secret == "" || len(secret) > maxSecret {
		return fmt.Errorf("%w: secret is empty or too large", ErrInvalid)
	}
	if len(passphrase) > 1024 {
		return fmt.Errorf("%w: passphrase is too large", ErrInvalid)
	}
	switch kind {
	case KindPassword:
		if passphrase != "" {
			return fmt.Errorf("%w: passphrase is only valid for ssh_key", ErrInvalid)
		}
	case KindSSHKey:
		var err error
		if passphrase != "" {
			_, err = ssh.ParsePrivateKeyWithPassphrase([]byte(secret), []byte(passphrase))
		} else {
			_, err = ssh.ParsePrivateKey([]byte(secret))
		}
		if err != nil {
			var missing *ssh.PassphraseMissingError
			if errors.As(err, &missing) {
				return fmt.Errorf("%w: this SSH private key is encrypted; provide its passphrase", ErrInvalid)
			}
			return fmt.Errorf("%w: not a valid SSH private key (or wrong passphrase)", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: kind must be ssh_key or password", ErrInvalid)
	}
	return nil
}

func (s *Store) Create(ctx context.Context, name, kind, username, secret, passphrase string, createdBy int64) (*Credential, error) {
	if err := validate(name, kind, username, secret, passphrase); err != nil {
		return nil, err
	}
	sealed, err := s.box.Seal([]byte(secret))
	if err != nil {
		return nil, err
	}
	sealedPass := ""
	if passphrase != "" {
		if sealedPass, err = s.box.Seal([]byte(passphrase)); err != nil {
			return nil, err
		}
	}
	var c Credential
	err = s.db.QueryRow(ctx,
		`INSERT INTO credentials (name, kind, username, secret, passphrase, created_by) VALUES ($1,$2,$3,$4,$5,$6)
		 RETURNING id, name, kind, username, passphrase <> '', 0, created_at`,
		name, kind, username, sealed, sealedPass, createdBy).Scan(&c.ID, &c.Name, &c.Kind, &c.Username, &c.HasPassphrase, &c.HostCount, &c.CreatedAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return nil, ErrNameTaken
	}
	return &c, err
}

func (s *Store) Get(ctx context.Context, id int64) (*Credential, error) {
	var c Credential
	err := s.db.QueryRow(ctx, `
		SELECT c.id, c.name, c.kind, c.username, c.passphrase <> '',
		       (SELECT count(*) FROM hosts h WHERE h.credential_id = c.id), c.created_at
		FROM credentials c WHERE c.id = $1`, id).
		Scan(&c.ID, &c.Name, &c.Kind, &c.Username, &c.HasPassphrase, &c.HostCount, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

func (s *Store) List(ctx context.Context) ([]Credential, error) {
	rows, err := s.db.Query(ctx, `
		SELECT c.id, c.name, c.kind, c.username, c.passphrase <> '',
		       (SELECT count(*) FROM hosts h WHERE h.credential_id = c.id), c.created_at
		FROM credentials c ORDER BY c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Credential{}
	for rows.Next() {
		var c Credential
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Username, &c.HasPassphrase, &c.HostCount, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Delete restituisce il nome della credenziale eliminata (per l'audit).
func (s *Store) Delete(ctx context.Context, id int64) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `DELETE FROM credentials WHERE id = $1 RETURNING name`, id).Scan(&name)
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", ErrNotFound
	case errors.As(err, &pg) && (pg.Code == "23503" || pg.Code == "23001"): // referenziata da un host (PostgreSQL 18 dà 23001 per RESTRICT)
		return "", ErrInUse
	}
	return name, err
}

// Material restituisce tipo, segreto decifrato, eventuale passphrase e nome per aprire una connessione.
// Chi lo chiama deve registrare l'uso nell'audit log.
func (s *Store) Material(ctx context.Context, id int64) (kind string, secret, passphrase []byte, name string, err error) {
	var sealed, sealedPass string
	err = s.db.QueryRow(ctx, `SELECT kind, secret, passphrase, name FROM credentials WHERE id = $1`, id).Scan(&kind, &sealed, &sealedPass, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil, "", ErrNotFound
	}
	if err != nil {
		return "", nil, nil, "", err
	}
	secret, err = s.box.Open(sealed)
	if err != nil {
		return "", nil, nil, "", err
	}
	if sealedPass != "" {
		if passphrase, err = s.box.Open(sealedPass); err != nil {
			return "", nil, nil, "", err
		}
	}
	return kind, secret, passphrase, name, nil
}

// Reveal decifra il segreto. Chi lo chiama deve registrare l'uso nell'audit log.
func (s *Store) Reveal(ctx context.Context, id int64) ([]byte, error) {
	var sealed string
	err := s.db.QueryRow(ctx, `SELECT secret FROM credentials WHERE id = $1`, id).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.box.Open(sealed)
}
