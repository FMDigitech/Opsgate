package directory

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"

	"github.com/jcmturner/gokrb5/v8/types"
)

func testSealer(t *testing.T) *sealer {
	t.Helper()
	s, err := newSealer(types.EncryptionKey{KeyType: 18, KeyValue: bytes.Repeat([]byte{7}, 32)}, flagSubkey, 41)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fromServer builds a sealed token as Windows sends it: filler bytes and a rotated body.
func fromServer(t *testing.T, s *sealer, msg string, seq uint64, ec, rrc int) []byte {
	t.Helper()
	h := header(flagAcceptor|flagSealed|flagSubkey, seq)
	binary.BigEndian.PutUint16(h[4:], uint16(ec))
	plain := append(append([]byte(msg), make([]byte, ec)...), h...)
	_, ct, err := s.et.EncryptMessage(s.key, plain, usageAcceptorSeal)
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(h[6:], uint16(rrc))
	cut := len(ct) - rrc
	return append(append(h, ct[cut:]...), ct[:cut]...)
}

func TestSealerOpen(t *testing.T) {
	s := testSealer(t)
	first := fromServer(t, s, "hello", 9, 0, 28)
	if got, err := s.open(first, true); err != nil || string(got) != "hello" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := s.open(first, true); err == nil {
		t.Error("a repeated message was accepted")
	}
	if _, err := s.open(fromServer(t, s, "late", 11, 0, 0), true); err == nil {
		t.Error("a missing message went unnoticed")
	}
	good := fromServer(t, s, "again", 10, 3, 5)
	for i := range good {
		if i == 6 || i == 7 { // the rotation count is not protected by itself, but a wrong one breaks the body
			continue
		}
		bad := bytes.Clone(good)
		bad[i] ^= 1
		if _, err := s.open(bad, true); err == nil {
			t.Fatalf("byte %d changed, still accepted", i)
		}
	}
	for n := range good {
		if _, err := s.open(good[:n], true); err == nil {
			t.Fatalf("cut at %d, still accepted", n)
		}
	}
	if _, err := s.open(good, false); err == nil {
		t.Error("a sealed message passed as a signed one")
	}
	if got, err := s.open(good, true); err != nil || string(got) != "again" {
		t.Errorf("%q %v", got, err)
	}
	mine, err := s.seal([]byte("secret"))
	if err != nil || bytes.Contains(mine, []byte("secret")) {
		t.Errorf("seal: %v", err)
	}
	if _, err := s.open(mine, true); err == nil {
		t.Error("our own message, sent back, was accepted")
	}
	if _, err := newSealer(types.EncryptionKey{KeyType: 23, KeyValue: make([]byte, 16)}, 0, 0); err == nil {
		t.Error("RC4 accepted")
	}
}

// After the handshake, clear bytes from someone on the network must never reach the LDAP library.
func TestSealedConnRefusesClearText(t *testing.T) {
	ldapMsg := []byte{0x30, 3, 1, 1, 1}
	for name, c := range map[string]struct {
		after []byte
		want  string
	}{
		"sealed": {nil, "data"},
		"clear":  {append([]byte{}, append(ldapMsg, ldapMsg...)...), ""},
	} {
		client, server := net.Pipe()
		s := testSealer(t)
		sc := &sealedConn{Conn: client, seal: s, final: make(chan struct{}), maxSend: 1024}
		close(sc.final)
		after := c.after
		if after == nil {
			tok := fromServer(t, s, "data", 1, 0, 0)
			after = append(binary.BigEndian.AppendUint32(nil, uint32(len(tok))), tok...)
		}
		go func() { server.Write(append(bytes.Clone(ldapMsg), after...)); server.Close() }()
		buf := make([]byte, 64)
		if n, err := sc.Read(buf); err != nil || !bytes.Equal(buf[:n], ldapMsg) {
			t.Fatalf("%s: handshake answer: %x %v", name, buf[:n], err)
		}
		n, err := sc.Read(buf)
		if string(buf[:n]) != c.want || (c.want == "") != (err != nil) || err == io.EOF {
			t.Errorf("%s: %q %v", name, buf[:n], err)
		}
		client.Close()
	}
}

func TestServiceName(t *testing.T) {
	for in, want := range map[string]string{"svc": "svc", "svc@corp.test": "svc", "svc@CORP.TEST": "svc", `CORP\svc`: "svc", "CN=svc,DC=corp,DC=test": "", "svc@other.test": "", "": ""} {
		r := Realm{BaseDN: "DC=corp,DC=test", BindDN: in}
		if got, err := r.serviceName(); got != want || (want == "") != (err != nil) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}
