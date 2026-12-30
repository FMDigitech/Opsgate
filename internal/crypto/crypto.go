// Package crypto cifra i segreti a riposo (AES-256-GCM).
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

const prefix = "v1:"

// ErrInvalid è l'unico errore di Open: non distingue di proposito tra formato errato e chiave sbagliata.
var ErrInvalid = errors.New("crypto: invalid ciphertext")

type Box struct{ aead cipher.AEAD }

// NewBox richiede una chiave di esattamente 32 byte.
func NewBox(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, errors.New("crypto: key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal restituisce "v1:" + base64(nonce|ciphertext).
func (b *Box) Seal(plain []byte) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return prefix + base64.StdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, plain, nil)), nil
}

// Open decifra. A differenza di fmops, se il dato non è valido NON restituisce mai il testo in chiaro.
func (b *Box) Open(s string) ([]byte, error) {
	raw, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return nil, ErrInvalid
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(data) < b.aead.NonceSize() {
		return nil, ErrInvalid
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, data[:n], data[n:], nil)
	if err != nil {
		return nil, ErrInvalid
	}
	return plain, nil
}

// Derive ricava una sottochiave da 32 byte per uno scopo (HMAC-SHA256), così una sola chiave
// di installazione serve sia per la cifratura sia per firmare le sessioni.
func Derive(master []byte, purpose string) []byte {
	m := hmac.New(sha256.New, master)
	m.Write([]byte(purpose))
	return m.Sum(nil)
}
