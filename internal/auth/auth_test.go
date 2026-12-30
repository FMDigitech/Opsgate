package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func svc(secret string, ttl time.Duration) *Service {
	return &Service{secret: []byte(secret), ttl: ttl}
}

func TestTokenRoundTrip(t *testing.T) {
	s := svc("secret-secret-secret-secret-123456", time.Hour)
	tok, err := s.IssueToken(42)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := s.ParseToken(tok); err != nil || id != 42 {
		t.Fatalf("id=%d err=%v", id, err)
	}
}

func TestTokenRejected(t *testing.T) {
	good := svc("secret-secret-secret-secret-123456", time.Hour)
	cases := map[string]string{}
	cases["other secret"], _ = svc("another-secret-another-secret-12345", time.Hour).IssueToken(1)
	cases["expired"], _ = svc("secret-secret-secret-secret-123456", -time.Minute).IssueToken(1)
	cases["garbage"] = "not.a.token"
	// alg=none: classico bypass se la libreria non fissa l'algoritmo.
	cases["alg none"], _ = jwt.NewWithClaims(jwt.SigningMethodNone, jwt.RegisteredClaims{
		Subject: "1", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	// senza scadenza
	cases["no exp"], _ = jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{Subject: "1"}).SignedString(good.secret)

	for name, tok := range cases {
		if _, err := good.ParseToken(tok); err == nil {
			t.Errorf("%s: token accepted", name)
		}
	}
}

func TestHashPasswordEnforcesMinLength(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if h, err := HashPassword("long-enough-password"); err != nil || h == "" {
		t.Fatalf("err=%v", err)
	}
}
