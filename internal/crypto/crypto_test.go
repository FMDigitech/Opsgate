package crypto

import (
	"bytes"
	"strings"
	"testing"
)

func box(t *testing.T, seed string) *Box {
	t.Helper()
	b, err := NewBox(Derive([]byte("master-key-for-tests-0123456789"), seed))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundTrip(t *testing.T) {
	b := box(t, "a")
	sealed, err := b.Seal([]byte("segreto"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "segreto") {
		t.Fatal("ciphertext contains plaintext")
	}
	got, err := b.Open(sealed)
	if err != nil || !bytes.Equal(got, []byte("segreto")) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestOpenNeverFallsBackToPlaintext(t *testing.T) {
	b := box(t, "a")
	sealed, _ := b.Seal([]byte("x"))
	tampered := sealed[:len(sealed)-2] + "AA"
	for name, in := range map[string]string{
		"plaintext": "password123",
		"tampered":  tampered,
		"wrongkey":  func() string { s, _ := box(t, "b").Seal([]byte("x")); return s }(),
		"empty":     "",
		"short":     "v1:AAAA",
	} {
		if got, err := b.Open(in); err == nil {
			t.Errorf("%s: expected error, got %q", name, got)
		}
	}
}

func TestNewBoxRejectsBadKeyLength(t *testing.T) {
	if _, err := NewBox([]byte("short")); err == nil {
		t.Fatal("expected error")
	}
}

func TestDeriveSeparatesPurposes(t *testing.T) {
	m := []byte("master")
	if bytes.Equal(Derive(m, "jwt"), Derive(m, "enc")) {
		t.Fatal("same key for different purposes")
	}
}
