package k8s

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
	ErrNotFound  = errors.New("cluster not found")
	ErrNameTaken = errors.New("cluster name already in use")
)

type Cluster struct {
	Managed   bool      `json:"managed"`
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Server    string    `json:"server"`
	CreatedAt time.Time `json:"created_at"`
}

// Store keeps kubeconfigs sealed with the installation key; they never leave the server.
type Store struct {
	db  *pgxpool.Pool
	box *crypto.Box
}

func NewStore(db *pgxpool.Pool, box *crypto.Box) *Store { return &Store{db: db, box: box} }

func (s *Store) Create(ctx context.Context, name, kubeconfig string, createdBy int64, managed bool) (*Cluster, error) {
	if name == "" || len(name) > 100 {
		return nil, errors.Join(ErrInvalid, errors.New("name must be 1-100 characters"))
	}
	if len(kubeconfig) > 256<<10 {
		return nil, errors.Join(ErrInvalid, errors.New("kubeconfig too large"))
	}
	cfg, err := ParseKubeconfig([]byte(kubeconfig))
	if err != nil {
		return nil, err
	}
	sealed, err := s.box.Seal([]byte(kubeconfig))
	if err != nil {
		return nil, err
	}
	c := Cluster{Name: name, Server: cfg.Server, Managed: managed}
	err = s.db.QueryRow(ctx, `INSERT INTO k8s_clusters (name, server, kubeconfig, created_by,managed) VALUES ($1,$2,$3,$4,$5) RETURNING id, created_at`,
		name, cfg.Server, sealed, createdBy, managed).Scan(&c.ID, &c.CreatedAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return nil, ErrNameTaken
	}
	return &c, err
}

func (s *Store) List(ctx context.Context) ([]Cluster, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, server, created_at,managed FROM k8s_clusters ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Cluster{}
	for rows.Next() {
		var c Cluster
		if err := rows.Scan(&c.ID, &c.Name, &c.Server, &c.CreatedAt, &c.Managed); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Config returns the connection settings of a cluster and its name (for the audit).
func (s *Store) Config(ctx context.Context, id int64) (*Config, string, error) {
	var name, sealed string
	var managed bool
	err := s.db.QueryRow(ctx, `SELECT name, kubeconfig,managed FROM k8s_clusters WHERE id = $1`, id).Scan(&name, &sealed, &managed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	raw, err := s.box.Open(sealed)
	if err != nil {
		return nil, "", err
	}
	cfg, err := ParseKubeconfig(raw)
	if err == nil {
		cfg.Managed = managed
	}
	return cfg, name, err
}

// Delete returns the name of the removed cluster (for the audit).
func (s *Store) Delete(ctx context.Context, id int64) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `DELETE FROM k8s_clusters WHERE id = $1 RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

func (s *Store) SetManaged(ctx context.Context, id int64, managed bool) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `UPDATE k8s_clusters SET managed=$2 WHERE id=$1 RETURNING name`, id, managed).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}
