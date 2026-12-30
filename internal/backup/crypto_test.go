package backup

import (
	"bytes"
	"crypto/rand"
	"errors"
	"testing"
)

func TestEncryptDecryptStreamRoundTrip(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)

	sizes := []int{0, 1, 17, streamChunkSize - 1, streamChunkSize, streamChunkSize + 1, streamChunkSize*3 + 123}
	for _, sz := range sizes {
		plain := make([]byte, sz)
		_, _ = rand.Read(plain)

		var enc bytes.Buffer
		pLen, cLen, err := EncryptStream(key, bytes.NewReader(plain), &enc)
		if err != nil {
			t.Fatalf("size %d encrypt: %v", sz, err)
		}
		if pLen != int64(sz) || cLen != int64(enc.Len()) {
			t.Fatalf("size %d lengths: pLen=%d cLen=%d buf=%d", sz, pLen, cLen, enc.Len())
		}

		var dec bytes.Buffer
		n, err := DecryptStream(key, bytes.NewReader(enc.Bytes()), &dec)
		if err != nil {
			t.Fatalf("size %d decrypt: %v", sz, err)
		}
		if n != int64(sz) || !bytes.Equal(dec.Bytes(), plain) {
			t.Fatalf("size %d mismatch", sz)
		}
	}
}

func TestDecryptStreamDetectsTamperTruncationAndWrongKey(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	wrong := make([]byte, 32)
	_, _ = rand.Read(wrong)

	plain := bytes.Repeat([]byte("opsgate-backup-data-"), 5000) // multiple chunks
	var enc bytes.Buffer
	if _, _, err := EncryptStream(key, bytes.NewReader(plain), &enc); err != nil {
		t.Fatal(err)
	}
	raw := enc.Bytes()

	// Wrong key
	if _, err := DecryptStream(wrong, bytes.NewReader(raw), &bytes.Buffer{}); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt for wrong key, got %v", err)
	}

	// Truncated after first chunk
	if _, err := DecryptStream(key, bytes.NewReader(raw[:len(raw)-20]), &bytes.Buffer{}); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt for truncation, got %v", err)
	}

	// Trailing garbage
	withGarbage := append(append([]byte{}, raw...), 0x42)
	if _, err := DecryptStream(key, bytes.NewReader(withGarbage), &bytes.Buffer{}); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt for trailing bytes, got %v", err)
	}

	// Bit flip in ciphertext
	tampered := append([]byte{}, raw...)
	tampered[len(tampered)/2] ^= 0x01
	if _, err := DecryptStream(key, bytes.NewReader(tampered), &bytes.Buffer{}); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("expected ErrDecrypt for bit flip, got %v", err)
	}
}
