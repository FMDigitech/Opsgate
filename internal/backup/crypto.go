// Package backup implements scheduled and on-demand backups (PostgreSQL, MySQL, Docker volumes,
// directories) to local, SFTP or S3-compatible targets, with independent automated restore verification.
package backup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	streamMagic     = "OGBK1"
	streamSaltSize  = 32
	streamChunkSize = 64 << 10
)

var ErrDecrypt = errors.New("backup: decryption failed or archive corrupted")

func deriveArchiveKey(master, salt []byte) []byte {
	m := hmac.New(sha256.New, master)
	m.Write(salt)
	m.Write([]byte("ogbk1"))
	return m.Sum(nil)
}

func chunkNonce(idx uint64) []byte {
	var n [12]byte
	binary.BigEndian.PutUint64(n[4:], idx)
	return n[:]
}

func chunkAAD(idx uint64, final bool) []byte {
	var aad [9]byte
	binary.BigEndian.PutUint64(aad[:8], idx)
	if final {
		aad[8] = 1
	}
	return aad[:]
}

// EncryptStream encrypts plaintext from r into w using chunked AES-256-GCM (format OGBK1).
// Returns total plaintext bytes read and total ciphertext bytes written.
func EncryptStream(masterKey []byte, r io.Reader, w io.Writer) (plainBytes, cipherBytes int64, err error) {
	if len(masterKey) != 32 {
		return 0, 0, errors.New("backup: encryption key must be 32 bytes")
	}
	salt := make([]byte, streamSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return 0, 0, err
	}
	block, err := aes.NewCipher(deriveArchiveKey(masterKey, salt))
	if err != nil {
		return 0, 0, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return 0, 0, err
	}

	if n, err := w.Write([]byte(streamMagic)); err != nil {
		return 0, int64(n), err
	} else {
		cipherBytes += int64(n)
	}
	if n, err := w.Write(salt); err != nil {
		return 0, cipherBytes + int64(n), err
	} else {
		cipherBytes += int64(n)
	}

	buf := make([]byte, streamChunkSize)
	var idx uint64
	var hdr [4]byte

	writeChunk := func(plain []byte, final bool) error {
		ct := aead.Seal(nil, chunkNonce(idx), plain, chunkAAD(idx, final))
		binary.BigEndian.PutUint32(hdr[:], uint32(len(ct)))
		if _, err := w.Write(hdr[:]); err != nil {
			return err
		}
		if _, err := w.Write(ct); err != nil {
			return err
		}
		cipherBytes += int64(4 + len(ct))
		idx++
		return nil
	}

	// Read one chunk ahead so we know cleanly which chunk is the final one.
	curLen, readErr := io.ReadFull(r, buf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return 0, cipherBytes, readErr
	}
	if curLen == 0 {
		if err := writeChunk(nil, true); err != nil {
			return 0, cipherBytes, err
		}
		return 0, cipherBytes, nil
	}
	plainBytes += int64(curLen)

	next := make([]byte, streamChunkSize)
	for {
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			if err := writeChunk(buf[:curLen], true); err != nil {
				return plainBytes, cipherBytes, err
			}
			return plainBytes, cipherBytes, nil
		}
		nextLen, nErr := io.ReadFull(r, next)
		if nErr != nil && !errors.Is(nErr, io.EOF) && !errors.Is(nErr, io.ErrUnexpectedEOF) {
			return plainBytes, cipherBytes, nErr
		}
		if nextLen == 0 {
			if err := writeChunk(buf[:curLen], true); err != nil {
				return plainBytes, cipherBytes, err
			}
			return plainBytes, cipherBytes, nil
		}
		if err := writeChunk(buf[:curLen], false); err != nil {
			return plainBytes, cipherBytes, err
		}
		buf, next = next, buf
		curLen, readErr = nextLen, nErr
		plainBytes += int64(curLen)
	}
}

// DecryptStream decrypts an OGBK1 stream from r into w, authenticating chunk order and completeness.
func DecryptStream(masterKey []byte, r io.Reader, w io.Writer) (int64, error) {
	if len(masterKey) != 32 {
		return 0, errors.New("backup: encryption key must be 32 bytes")
	}
	header := make([]byte, len(streamMagic)+streamSaltSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return 0, ErrDecrypt
	}
	if string(header[:len(streamMagic)]) != streamMagic {
		return 0, ErrDecrypt
	}
	salt := header[len(streamMagic):]
	block, err := aes.NewCipher(deriveArchiveKey(masterKey, salt))
	if err != nil {
		return 0, ErrDecrypt
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return 0, ErrDecrypt
	}
	maxCipherChunk := streamChunkSize + aead.Overhead()

	var idx uint64
	var total int64
	var lenBuf [4]byte

	for {
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return total, ErrDecrypt
		}
		ctLen := int(binary.BigEndian.Uint32(lenBuf[:]))
		if ctLen < aead.Overhead() || ctLen > maxCipherChunk {
			return total, ErrDecrypt
		}
		ct := make([]byte, ctLen)
		if _, err := io.ReadFull(r, ct); err != nil {
			return total, ErrDecrypt
		}

		// Try non-final first; if that fails, try final.
		nonce := chunkNonce(idx)
		plain, err := aead.Open(nil, nonce, ct, chunkAAD(idx, false))
		isFinal := false
		if err != nil {
			plain, err = aead.Open(nil, nonce, ct, chunkAAD(idx, true))
			if err != nil {
				return total, ErrDecrypt
			}
			isFinal = true
		}
		if len(plain) > 0 {
			n, wErr := w.Write(plain)
			total += int64(n)
			if wErr != nil {
				return total, fmt.Errorf("write decrypted output: %w", wErr)
			}
		}
		idx++
		if isFinal {
			// Ensure there are no trailing bytes after the final authenticated chunk.
			var extra [1]byte
			if n, err := r.Read(extra[:]); n > 0 || (err != nil && !errors.Is(err, io.EOF)) {
				return total, ErrDecrypt
			}
			return total, nil
		}
	}
}
