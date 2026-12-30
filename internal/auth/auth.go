// Package auth: password (bcrypt), sessioni (JWT HS256 in cookie HttpOnly) e controllo dei ruoli.
// Logica portata da fmops, con in più il confronto a tempo quasi costante per email sconosciute.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/FMDigitech/opsgate/internal/users"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	bcryptCost  = 12
	MinPassword = 12
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInactive           = errors.New("user inactive")
)

// dummyHash fa spendere a bcrypt lo stesso tempo anche quando l'email non esiste.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("opsgate-dummy"), bcryptCost)

// LocalRealm is the realm number of the accounts kept in OpsGate; directories start from 1.
const LocalRealm = 0

// External checks a login against the company directory (Active Directory / LDAP).
// realm picks one directory; nil tries them all. It returns ErrInvalidCredentials for every refusal except a disabled user (ErrInactive).
type External interface {
	Authenticate(ctx context.Context, realm *int64, login, password string) (*users.User, error)
}

type Service struct {
	users    *users.Repository
	secret   []byte
	ttl      time.Duration
	external External // nil: local accounts only
}

// SetExternal enables directory sign-in; call it before the server starts.
func (s *Service) SetExternal(e External) { s.external = e }

func NewService(repo *users.Repository, secret []byte, ttl time.Duration) *Service {
	return &Service{users: repo, secret: secret, ttl: ttl}
}

func (s *Service) TTL() time.Duration { return s.ttl }

func HashPassword(password string) (string, error) {
	if len(password) < MinPassword {
		return "", fmt.Errorf("password must be at least %d characters", MinPassword)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return string(h), err
}

// Authenticate verifica email e password. Email inesistente e password errata danno lo stesso errore.
// A local account is checked here; a directory account or an unknown login goes to the directory, if there is one.
// realm is where the person chose to sign in: LocalRealm, a directory, or nil to find out from the name.
func (s *Service) Authenticate(ctx context.Context, realm *int64, email, password string) (*users.User, error) {
	inDirectory := realm != nil && *realm != LocalRealm
	u, err := s.users.GetByEmail(ctx, email)
	if err != nil && !errors.Is(err, users.ErrNotFound) {
		return nil, err
	}
	if err != nil || u.RealmID != nil || inDirectory { // not a local account
		if s.external != nil && (realm == nil || inDirectory) {
			extUser, extErr := s.external.Authenticate(ctx, realm, email, password)
			if errors.Is(extErr, ErrInvalidCredentials) {
				// Match bcrypt cost so unknown logins cannot be distinguished from local accounts by timing.
				bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
			}
			return extUser, extErr
		}
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return nil, ErrInvalidCredentials
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		return nil, ErrInvalidCredentials
	}
	if !u.Active {
		return u, ErrInactive
	}
	return u, nil
}

type sessionClaims struct {
	Ver int `json:"ver,omitempty"`
	jwt.RegisteredClaims
}

func (s *Service) IssueToken(userID int64, version ...int) (string, error) {
	ver := 1
	if len(version) > 0 && version[0] > 0 {
		ver = version[0]
	}
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, sessionClaims{
		Ver: ver,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.FormatInt(userID, 10),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(s.ttl)),
		},
	}).SignedString(s.secret)
}

func (s *Service) parseSession(token string) (int64, int, error) {
	claims := &sessionClaims{}
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return s.secret, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil {
		return 0, 0, err
	}
	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil {
		return 0, 0, err
	}
	ver := claims.Ver
	if ver == 0 {
		ver = 1
	}
	return id, ver, nil
}

func (s *Service) ParseToken(token string) (int64, error) {
	id, _, err := s.parseSession(token)
	return id, err
}

// UserFromToken restituisce l'utente del token, ricaricandolo dal DB: ruolo, stato attivo, realm e token_version sono sempre aggiornati.
func (s *Service) UserFromToken(ctx context.Context, token string) (*users.User, error) {
	id, ver, err := s.parseSession(token)
	if err != nil {
		return nil, err
	}
	u, err := s.users.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !u.Active || (u.RealmID != nil && !u.RealmEnabled) || ver != u.TokenVersion {
		return nil, ErrInactive
	}
	return u, nil
}

// CSRFToken computes a deterministic HMAC-SHA256 token bound to the user, session version, and action scope.
func (s *Service) CSRFToken(userID int64, tokenVersion int, scope string) string {
	mac := hmac.New(sha256.New, s.secret)
	fmt.Fprintf(mac, "opsgate-csrf:v1:%d:%d:%s", userID, tokenVersion, scope)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Service) ValidCSRF(userID int64, tokenVersion int, scope, token string) bool {
	if token == "" {
		return false
	}
	want := s.CSRFToken(userID, tokenVersion, scope)
	return hmac.Equal([]byte(want), []byte(token))
}
