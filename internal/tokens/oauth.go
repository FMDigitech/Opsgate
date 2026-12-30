package tokens

// Parte OAuth 2.1 dei token: client registrati dinamicamente, codici di autorizzazione monouso (PKCE S256)
// e rotazione del refresh token. Il token di accesso è una riga di api_tokens.
// shortcut: il refresh token non ha una scadenza propria (vale finché non lo si revoca dalla pagina dei token);
// da aggiungere una scadenza per inattività se serve.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	AccessTTL     = time.Hour
	codeTTL       = 10 * time.Minute
	refreshPrefix = "ogr_"
)

var ErrGrant = errors.New("invalid grant")

type Client struct {
	ID           string
	Name         string
	RedirectURIs []string
}

func random(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// validRedirect: solo https, oppure http su loopback (client desktop come Claude Code). Niente frammenti.
func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 500 || u.Host == "" || u.Fragment != "" || u.User != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := u.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

func (s *Store) RegisterClient(ctx context.Context, name string, redirectURIs []string) (*Client, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Unnamed client"
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	if len(redirectURIs) == 0 || len(redirectURIs) > 5 {
		return nil, ErrInvalid
	}
	for _, u := range redirectURIs {
		if !validRedirect(u) {
			return nil, ErrInvalid
		}
	}
	id, err := random("ogc_")
	if err != nil {
		return nil, err
	}
	// La registrazione è aperta (lo vuole il protocollo): i client mai usati dopo un giorno non restano a crescere.
	if _, err := s.db.Exec(ctx, `DELETE FROM oauth_clients c WHERE created_at < now() - interval '1 day'
		AND NOT EXISTS (SELECT 1 FROM api_tokens t WHERE t.client_id = c.id)`); err != nil {
		return nil, err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO oauth_clients (id, name, redirect_uris) VALUES ($1,$2,$3)`, id, name, redirectURIs)
	return &Client{ID: id, Name: name, RedirectURIs: redirectURIs}, err
}

func (s *Store) Client(ctx context.Context, id string) (*Client, error) {
	var c Client
	err := s.db.QueryRow(ctx, `SELECT id, name, redirect_uris FROM oauth_clients WHERE id = $1`, id).Scan(&c.ID, &c.Name, &c.RedirectURIs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

// NewCode crea il codice di autorizzazione (monouso, 10 minuti); il valore in chiaro non è salvato.
func (s *Store) NewCode(ctx context.Context, clientID string, userID int64, level, redirectURI, challenge string) (string, error) {
	if !ValidLevel(level) {
		return "", ErrInvalid
	}
	code, err := random("")
	if err != nil {
		return "", err
	}
	s.db.Exec(ctx, `DELETE FROM oauth_codes WHERE expires_at < now()`)
	_, err = s.db.Exec(ctx, `INSERT INTO oauth_codes (code_hash, client_id, user_id, level, redirect_uri, code_challenge, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, hash(code), clientID, userID, level, redirectURI, challenge, time.Now().Add(codeTTL))
	return code, err
}

// Exchange consuma il codice (anche se poi un controllo fallisce: un codice si usa una volta sola) e
// emette access e refresh token. Verifica client, redirect_uri e PKCE.
func (s *Store) Exchange(ctx context.Context, code, clientID, redirectURI, verifier string) (access, refresh string, t *Token, err error) {
	var userID int64
	var level, redirect, challenge string
	err = s.db.QueryRow(ctx, `DELETE FROM oauth_codes WHERE code_hash = $1 AND client_id = $2 AND expires_at > now()
		RETURNING user_id, level, redirect_uri, code_challenge`, hash(code), clientID).Scan(&userID, &level, &redirect, &challenge)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil, ErrGrant
	} else if err != nil {
		return "", "", nil, err
	}
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	if redirect != redirectURI || verifier == "" || subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) != 1 {
		return "", "", nil, ErrGrant
	}
	var allowed bool
	if err := s.db.QueryRow(ctx, `
		SELECT u.active AND (u.realm_id IS NULL OR COALESCE(ar.enabled, FALSE))
		FROM users u
		LEFT JOIN auth_realms ar ON ar.id = u.realm_id
		WHERE u.id = $1`, userID).Scan(&allowed); err != nil || !allowed {
		return "", "", nil, ErrGrant
	}
	c, err := s.Client(ctx, clientID)
	if err != nil {
		return "", "", nil, err
	}
	if access, err = random(prefix); err != nil {
		return "", "", nil, err
	}
	if refresh, err = random(refreshPrefix); err != nil {
		return "", "", nil, err
	}
	t, err = scan(s.db.QueryRow(ctx, `INSERT INTO api_tokens (user_id, name, token_hash, level, expires_at, refresh_hash, client_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING `+cols,
		userID, "OAuth: "+c.Name, hash(access), level, time.Now().Add(AccessTTL), hash(refresh), clientID))
	return access, refresh, t, err
}

// Refresh ruota access e refresh token sulla stessa riga: il vecchio refresh smette di valere subito.
func (s *Store) Refresh(ctx context.Context, clientID, oldRefresh string) (access, refresh string, err error) {
	if !strings.HasPrefix(oldRefresh, refreshPrefix) {
		return "", "", ErrGrant
	}
	if access, err = random(prefix); err != nil {
		return "", "", err
	}
	if refresh, err = random(refreshPrefix); err != nil {
		return "", "", err
	}
	tag, err := s.db.Exec(ctx, `UPDATE api_tokens t SET token_hash = $1, refresh_hash = $2, expires_at = $3
		FROM users u
		LEFT JOIN auth_realms ar ON ar.id = u.realm_id
		WHERE t.user_id = u.id
		  AND t.refresh_hash = $4 AND t.client_id = $5 AND t.revoked_at IS NULL
		  AND u.active = TRUE AND (u.realm_id IS NULL OR COALESCE(ar.enabled, FALSE) = TRUE)`,
		hash(access), hash(refresh), time.Now().Add(AccessTTL), hash(oldRefresh), clientID)
	if err != nil {
		return "", "", err
	}
	if tag.RowsAffected() == 0 {
		return "", "", ErrGrant
	}
	return access, refresh, nil
}
