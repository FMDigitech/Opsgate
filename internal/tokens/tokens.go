// Package tokens gestisce i token API dei client MCP. Il token in chiaro esiste solo alla creazione;
// nel database resta l'hash SHA-256 (il token è casuale a 256 bit, quindi un hash veloce basta).
package tokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Livelli di strumenti: read < exec < privileged.
const (
	LevelRead       = "read"
	LevelExec       = "exec"
	LevelPrivileged = "privileged"
)

const prefix = "ogt_"

var (
	ErrNotFound = errors.New("token not found")
	ErrInvalid  = errors.New("invalid input")
)

func ValidLevel(l string) bool { return l == LevelRead || l == LevelExec || l == LevelPrivileged }

// MaxClass is the highest command class a token of this level can run or queue.
func MaxClass(level string) policy.Class {
	switch level {
	case LevelPrivileged:
		return policy.Destructive
	case LevelExec:
		return policy.Write
	}
	return policy.Read
}

type Token struct {
	ID         int64      `json:"id"`
	UserID     int64      `json:"user_id"`
	Name       string     `json:"name"`
	Level      string     `json:"level"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
	ExpiresAt  *time.Time `json:"expires_at"` // solo token OAuth; il refresh lo rinnova
}

type Store struct{ db *pgxpool.Pool }

func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

func hash(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

const cols = `id, user_id, name, level, created_at, last_used_at, revoked_at, expires_at`

func scan(row pgx.Row) (*Token, error) {
	var t Token
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.Level, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt, &t.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &t, err
}

// Create genera un token; il valore in chiaro è restituito una sola volta.
func (s *Store) Create(ctx context.Context, userID int64, name, level string) (plain string, t *Token, err error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || !ValidLevel(level) {
		return "", nil, ErrInvalid
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	plain = prefix + base64.RawURLEncoding.EncodeToString(b)
	t, err = scan(s.db.QueryRow(ctx,
		`INSERT INTO api_tokens (user_id, name, token_hash, level) VALUES ($1,$2,$3,$4) RETURNING `+cols,
		userID, name, hash(plain), level))
	return plain, t, err
}

// Lookup trova un token attivo dal valore in chiaro e ne aggiorna l'ultimo uso.
func (s *Store) Lookup(ctx context.Context, plain string) (*Token, error) {
	if !strings.HasPrefix(plain, prefix) {
		return nil, ErrNotFound
	}
	return scan(s.db.QueryRow(ctx,
		`UPDATE api_tokens SET last_used_at = now() WHERE token_hash = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now()) RETURNING `+cols, hash(plain)))
}

func (s *Store) List(ctx context.Context) ([]Token, error) {
	rows, err := s.db.Query(ctx, `SELECT `+cols+` FROM api_tokens ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.Level, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt, &t.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Revoke disattiva il token e ne restituisce il nome (per l'audit).
func (s *Store) Revoke(ctx context.Context, id int64) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `UPDATE api_tokens SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}
