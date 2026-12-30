package pve

import (
	"context"
	"errors"
	"time"

	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound  = errors.New("server not found")
	ErrNameTaken = errors.New("name already in use")
)

type Server struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	Fingerprint string    `json:"fingerprint"`
	CanOperate  bool      `json:"can_operate"`
	CreatedAt   time.Time `json:"created_at"`
}

// Store keeps the tokens sealed with the installation key; they never leave the server.
type Store struct {
	db  *pgxpool.Pool
	box *crypto.Box
}

func NewStore(db *pgxpool.Pool, box *crypto.Box) *Store { return &Store{db: db, box: box} }

func (s *Store) seal(token string) (any, error) {
	if token == "" {
		return nil, nil
	}
	return s.box.Seal([]byte(token))
}

func (s *Store) Create(ctx context.Context, name string, cfg Config, createdBy int64) (*Server, error) {
	if name == "" || len(name) > 100 {
		return nil, errors.Join(ErrInvalid, errors.New("name must be 1-100 characters"))
	}
	mon, err := s.box.Seal([]byte(cfg.MonitorToken))
	if err != nil {
		return nil, err
	}
	ops, err := s.seal(cfg.OpsToken)
	if err != nil {
		return nil, err
	}
	v := Server{Name: name, URL: cfg.URL, Fingerprint: cfg.Fingerprint, CanOperate: cfg.OpsToken != ""}
	err = s.db.QueryRow(ctx, `INSERT INTO pve_servers (name,url,fingerprint,monitor_token,ops_token,ssh_host_key,created_by) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id, created_at`,
		name, cfg.URL, cfg.Fingerprint, mon, ops, cfg.SSHHostKey, createdBy).Scan(&v.ID, &v.CreatedAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return nil, ErrNameTaken
	}
	return &v, err
}

func (s *Store) List(ctx context.Context) ([]Server, error) {
	rows, err := s.db.Query(ctx, `SELECT id,name,url,fingerprint,ops_token IS NOT NULL,created_at FROM pve_servers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Server{}
	for rows.Next() {
		var v Server
		if err := rows.Scan(&v.ID, &v.Name, &v.URL, &v.Fingerprint, &v.CanOperate, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Config returns the connection settings and the server name (for the audit).
func (s *Store) Config(ctx context.Context, id int64) (*Config, string, error) {
	var name, url, fp, mon, sshFP string
	var ops *string
	err := s.db.QueryRow(ctx, `SELECT name,url,fingerprint,monitor_token,ops_token,ssh_host_key FROM pve_servers WHERE id=$1`, id).Scan(&name, &url, &fp, &mon, &ops, &sshFP)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	cfg := &Config{URL: url, Fingerprint: fp, SSHHostKey: sshFP}
	m, err := s.box.Open(mon)
	if err != nil {
		return nil, "", err
	}
	cfg.MonitorToken = string(m)
	if ops != nil {
		o, err := s.box.Open(*ops)
		if err != nil {
			return nil, "", err
		}
		cfg.OpsToken = string(o)
	}
	return cfg, name, nil
}

// SetOpsToken replaces the operations token; empty removes it.
func (s *Store) SetOpsToken(ctx context.Context, id int64, token string) (string, error) {
	sealed, err := s.seal(token)
	if err != nil {
		return "", err
	}
	var name string
	err = s.db.QueryRow(ctx, `UPDATE pve_servers SET ops_token=$2 WHERE id=$1 RETURNING name`, id, sealed).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

// SetSSHHostKey pins the SSH host key fingerprint for a Proxmox server (TOFU on first permission refresh for legacy servers).
func (s *Store) SetSSHHostKey(ctx context.Context, id int64, fp string) error {
	_, err := s.db.Exec(ctx, `UPDATE pve_servers SET ssh_host_key = $2 WHERE id = $1 AND ssh_host_key = ''`, id, fp)
	return err
}

func (s *Store) Delete(ctx context.Context, id int64) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `DELETE FROM pve_servers WHERE id=$1 RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}
