// Package ai contiene le impostazioni dell'assistente (chiave API cifrata) e i client dei provider LLM.
package ai

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	ProviderAnthropic = "anthropic"
	ProviderOpenAI    = "openai" // qualunque endpoint compatibile OpenAI: OpenAI, Ollama, LM Studio…
)

var (
	ErrNotConfigured = errors.New("the AI assistant is not configured")
	ErrInvalid       = errors.New("invalid AI settings")
)

// Config è la configurazione con la chiave in chiaro: resta nel backend, mai verso il browser o l'audit.
type Config struct {
	Provider, BaseURL, Model, APIKey string
	ClearKey                         bool // solo in Save: toglie la chiave salvata
}

type Store struct {
	db  *pgxpool.Pool
	box *crypto.Box
}

func NewStore(db *pgxpool.Pool, box *crypto.Box) *Store { return &Store{db: db, box: box} }

func DefaultBaseURL(provider string) string {
	if provider == ProviderAnthropic {
		return "https://api.anthropic.com"
	}
	return "https://api.openai.com/v1"
}

func (s *Store) Get(ctx context.Context) (*Config, error) {
	var c Config
	var sealed string
	err := s.db.QueryRow(ctx, `SELECT provider, base_url, model, api_key FROM ai_settings`).Scan(&c.Provider, &c.BaseURL, &c.Model, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotConfigured
	}
	if err != nil {
		return nil, err
	}
	if sealed != "" {
		key, err := s.box.Open(sealed)
		if err != nil {
			return nil, err
		}
		c.APIKey = string(key)
	}
	return &c, nil
}

// Save salva le impostazioni. APIKey vuota = tiene la chiave già salvata (la UI non la rimanda mai).
// ClearKey toglie la chiave salvata (per passare a un server locale senza chiave).
func (s *Store) Save(ctx context.Context, c Config) error {
	if c.Provider != ProviderAnthropic && c.Provider != ProviderOpenAI {
		return fmt.Errorf("%w: provider must be anthropic or openai", ErrInvalid)
	}
	if c.BaseURL == "" {
		c.BaseURL = DefaultBaseURL(c.Provider)
	}
	if u, err := url.Parse(c.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%w: base URL must be http(s)://host…", ErrInvalid)
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.Model == "" || len(c.Model) > 200 || len(c.APIKey) > 4096 {
		return fmt.Errorf("%w: model is required and the key must be under 4096 characters", ErrInvalid)
	}
	if c.ClearKey && c.APIKey != "" {
		return fmt.Errorf("%w: send a new key or ask to clear it, not both", ErrInvalid)
	}
	sealed := ""
	if c.APIKey != "" {
		var err error
		if sealed, err = s.box.Seal([]byte(c.APIKey)); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO ai_settings (id, provider, base_url, model, api_key) VALUES (TRUE, $1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET provider = $1, base_url = $2, model = $3, updated_at = now(),
			api_key = CASE WHEN $5 THEN '' WHEN $4 = '' THEN ai_settings.api_key ELSE $4 END`,
		c.Provider, c.BaseURL, c.Model, sealed, c.ClearKey)
	return err
}
