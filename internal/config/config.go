// Package config legge la configurazione dall'ambiente. Nessun file .env: in Docker si usa l'ambiente.
package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type Config struct {
	Addr          string
	DatabaseURL   string
	DataDir       string
	WebDir        string
	AgentDir      string
	MasterKey     []byte // chiave di installazione, ≥32 byte
	AdminEmail    string
	AdminPassword string // optional: empty = create first admin from the web UI on first visit
	SessionTTL    time.Duration
	TrustProxy    bool // fidati di X-Forwarded-For/Proto (solo dietro un reverse proxy)
	LogLevel      slog.Level
}

// InitialAdminFile holds the generated first-admin credentials until the next start or the first password change.
func (c *Config) InitialAdminFile() string { return filepath.Join(c.DataDir, "initial-admin.txt") }

func Load() (*Config, error) {
	c := &Config{
		Addr:          env("OPSGATE_ADDR", ":8080"),
		DatabaseURL:   os.Getenv("DATABASE_URL"),
		DataDir:       env("OPSGATE_DATA_DIR", "./data"),
		WebDir:        env("OPSGATE_WEB_DIR", "web/out"),
		AgentDir:      env("OPSGATE_AGENT_DIR", "bin/agent"),
		AdminEmail:    env("OPSGATE_ADMIN_EMAIL", "admin@opsgate.local"),
		AdminPassword: os.Getenv("OPSGATE_ADMIN_PASSWORD"),
		TrustProxy:    envBool("OPSGATE_TRUST_PROXY"),
	}
	if c.DatabaseURL == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	hours, err := strconv.Atoi(env("OPSGATE_SESSION_HOURS", "12"))
	if err != nil || hours <= 0 {
		return nil, errors.New("OPSGATE_SESSION_HOURS must be a positive integer")
	}
	c.SessionTTL = time.Duration(hours) * time.Hour
	if err := c.LogLevel.UnmarshalText([]byte(env("LOG_LEVEL", "info"))); err != nil {
		return nil, fmt.Errorf("LOG_LEVEL: %w", err)
	}
	if c.MasterKey, err = loadMasterKey(c.DataDir); err != nil {
		return nil, err
	}
	return c, nil
}

// loadMasterKey: OPSGATE_SECRET_KEY (base64, ≥32 byte) oppure <data>/secret.key, creato al primo avvio.
// Perdere questo file significa perdere l'accesso alle credenziali salvate: va nel backup del volume.
func loadMasterKey(dataDir string) ([]byte, error) {
	if v := os.Getenv("OPSGATE_SECRET_KEY"); v != "" {
		key, err := base64.StdEncoding.DecodeString(v)
		if err != nil || len(key) < 32 {
			return nil, errors.New("OPSGATE_SECRET_KEY must be base64 of at least 32 bytes (openssl rand -base64 32)")
		}
		return key, nil
	}
	path := filepath.Join(dataDir, "secret.key")
	data, err := os.ReadFile(path)
	if err == nil {
		key, err := base64.StdEncoding.DecodeString(string(data))
		if err != nil || len(key) < 32 {
			return nil, fmt.Errorf("%s is corrupt", path)
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	// O_EXCL: se due processi partono insieme, il secondo fallisce invece di sovrascrivere la chiave.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.WriteString(base64.StdEncoding.EncodeToString(key)); err != nil {
		return nil, err
	}
	return key, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string) bool {
	b, _ := strconv.ParseBool(os.Getenv(key))
	return b
}
