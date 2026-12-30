package directory

import (
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/crypto/etype"
	"github.com/jcmturner/gokrb5/v8/types"
)

// GSS-API wrap tokens (RFC 4121 section 4.2) and the SASL frames that carry them (RFC 4752): the Kerberos library only
// signs, while everything OpsGate exchanges with a domain controller must also be encrypted.
const (
	sealHeader = 16
	maxFrame   = 0xA00000 // the largest frame accepted, the same limit Windows uses

	flagAcceptor = 1 // sent by the server
	flagSealed   = 2
	flagSubkey   = 4 // protected with the key the server chose

	usageAcceptorSeal  = 22
	usageInitiatorSeal = 24
)

var errToken = errors.New("the directory sent a damaged or forged Kerberos message")

type sealer struct {
	key              []byte
	et               etype.EType
	subkey           byte // flagSubkey or 0
	sendSeq, recvSeq uint64
	recvStarted      bool
}

func newSealer(key types.EncryptionKey, subkey byte, sendSeq uint64) (*sealer, error) {
	et, err := crypto.GetEtype(key.KeyType)
	if err != nil {
		return nil, err
	}
	if len(key.KeyValue) != et.GetKeyByteSize() {
		return nil, errToken
	}
	if et.GetConfounderByteSize() != 16 { // RC4 and DES use other, weaker formats
		return nil, errors.New("the directory did not agree on AES encryption for Kerberos")
	}
	return &sealer{key: key.KeyValue, et: et, subkey: subkey, sendSeq: sendSeq}, nil
}

func header(flags byte, seq uint64) []byte {
	h := []byte{5, 4, flags, 0xff, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint64(h[8:], seq)
	return h
}

// seal encrypts and signs one message for the server.
func (s *sealer) seal(msg []byte) ([]byte, error) {
	h := header(flagSealed|s.subkey, s.sendSeq)
	_, ct, err := s.et.EncryptMessage(s.key, append(append([]byte{}, msg...), h...), usageInitiatorSeal)
	if err != nil {
		return nil, err
	}
	s.sendSeq++
	return append(h, ct...), nil
}

// sign protects a message without hiding it: only the last step of the handshake uses it.
func (s *sealer) sign(msg []byte) ([]byte, error) {
	h := header(s.subkey, s.sendSeq)
	sum, err := s.et.GetChecksumHash(s.key, append(append([]byte{}, msg...), h...), usageInitiatorSeal)
	if err != nil {
		return nil, err
	}
	s.sendSeq++
	binary.BigEndian.PutUint16(h[4:], uint16(len(sum)))
	return append(append(h, msg...), sum...), nil
}

// open checks a token from the server and returns its content. sealed says which kind is acceptable: never the other one.
func (s *sealer) open(tok []byte, sealed bool) ([]byte, error) {
	want := flagAcceptor | s.subkey
	if sealed {
		want |= flagSealed
	}
	if len(tok) < sealHeader || tok[0] != 5 || tok[1] != 4 || tok[2] != want || tok[3] != 0xff {
		return nil, errToken
	}
	ec, rrc, seq := int(binary.BigEndian.Uint16(tok[4:])), int(binary.BigEndian.Uint16(tok[6:])), binary.BigEndian.Uint64(tok[8:])
	if s.recvStarted && seq != s.recvSeq { // repeated, reordered or missing message
		return nil, errToken
	}
	body := tok[sealHeader:]
	if len(body) == 0 {
		return nil, errToken
	}
	rrc %= len(body)
	body = append(append([]byte{}, body[rrc:]...), body[:rrc]...) // undo the server's rotation
	h := header(tok[2], seq)
	var msg []byte
	if sealed {
		if len(body) < s.et.GetConfounderByteSize()+sealHeader+s.et.GetHMACBitLength()/8 {
			return nil, errToken
		}
		plain, err := s.et.DecryptMessage(s.key, body, usageAcceptorSeal)
		binary.BigEndian.PutUint16(h[4:], uint16(ec))
		if err != nil || len(plain) < sealHeader+ec || subtle.ConstantTimeCompare(plain[len(plain)-sealHeader:], h) != 1 {
			return nil, errToken
		}
		msg = plain[:len(plain)-sealHeader-ec]
	} else {
		n := len(body) - ec
		if ec != s.et.GetHMACBitLength()/8 || n < 0 || !s.et.VerifyChecksum(s.key, append(append([]byte{}, body[:n]...), h...), body[n:], usageAcceptorSeal) {
			return nil, errToken
		}
		msg = body[:n]
	}
	s.recvSeq, s.recvStarted = seq+1, true
	return msg, nil
}

// sealedConn sits between the LDAP library and the socket. The handshake passes in clear, one whole LDAP message at a
// time; the answer that ends it is the last clear message, and anything after that must be a sealed frame. Bytes slipped
// in by someone on the network right after the handshake are therefore never read as LDAP.
type sealedConn struct {
	net.Conn
	seal    *sealer
	final   chan struct{} // closed when the client sends its last handshake message
	sealed  bool          // reader side: the last clear message was delivered
	sending bool          // writer side: the last clear message was sent
	maxSend int
	plain   []byte
	err     error
}

func (c *sealedConn) Read(p []byte) (int, error) {
	for len(c.plain) == 0 {
		if c.err == nil {
			c.plain, c.err = c.next()
		}
		if c.err != nil {
			return 0, c.err
		}
	}
	n := copy(p, c.plain)
	c.plain = c.plain[n:]
	return n, nil
}

func (c *sealedConn) next() ([]byte, error) {
	if c.sealed {
		size := make([]byte, 4)
		if _, err := io.ReadFull(c.Conn, size); err != nil {
			return nil, err
		}
		n := binary.BigEndian.Uint32(size)
		if n < sealHeader || n > maxFrame {
			return nil, errToken
		}
		tok := make([]byte, n)
		if _, err := io.ReadFull(c.Conn, tok); err != nil {
			return nil, err
		}
		return c.seal.open(tok, true)
	}
	msg, err := readBER(c.Conn)
	if err != nil {
		return nil, err
	}
	select {
	case <-c.final:
		c.sealed = true
	default:
	}
	return msg, nil
}

// readBER reads exactly one LDAP message (a BER SEQUENCE) of the handshake.
func readBER(r io.Reader) ([]byte, error) {
	msg := make([]byte, 2, 512)
	if _, err := io.ReadFull(r, msg); err != nil {
		return nil, err
	}
	n := int(msg[1])
	if msg[0] != 0x30 || n == 0x80 || n > 0x84 {
		return nil, errToken
	}
	if n > 0x80 {
		long := make([]byte, n-0x80)
		if _, err := io.ReadFull(r, long); err != nil {
			return nil, err
		}
		msg, n = append(msg, long...), 0
		for _, b := range long {
			n = n<<8 | int(b)
		}
	}
	if n > 1<<20 {
		return nil, errToken
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return append(msg, body...), nil
}

func (c *sealedConn) Write(p []byte) (int, error) {
	select {
	case <-c.final:
	default:
		return c.Conn.Write(p)
	}
	if !c.sending { // the LDAP library writes one whole message at a time: this is the end of the handshake
		c.sending = true
		return c.Conn.Write(p)
	}
	for done := 0; done < len(p); {
		n := min(len(p)-done, c.maxSend)
		tok, err := c.seal.seal(p[done : done+n])
		if err != nil {
			return done, err
		}
		frame := binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(tok)), uint32(len(tok)))
		if _, err := c.Conn.Write(append(frame, tok...)); err != nil {
			return done, fmt.Errorf("directory connection: %w", err)
		}
		done += n
	}
	return len(p), nil
}
