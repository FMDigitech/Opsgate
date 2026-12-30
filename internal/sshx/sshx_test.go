package sshx

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
	"golang.org/x/crypto/ssh"
)

func target(srv *sshxtest.Server) Target {
	return Target{Addr: srv.Addr, User: "u", Kind: "password", Secret: []byte(sshxtest.Password), KnownKey: srv.Fingerprint}
}

func TestDialTrustsOnFirstUseAndPinsAfterwards(t *testing.T) {
	srv := sshxtest.Start(t)
	ctx := context.Background()

	// Senza KnownKey né Trust: rifiutato (fail-closed).
	noVerify := target(srv)
	noVerify.KnownKey = ""
	if _, err := Dial(ctx, noVerify); err == nil {
		t.Fatal("expected error when both KnownKey and Trust are unset")
	}

	// Primo collegamento: l'impronta viene passata a Trust.
	var seen string
	tg := target(srv)
	tg.KnownKey = ""
	tg.Trust = func(fp string) error { seen = fp; return nil }
	c, err := Dial(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if seen != srv.Fingerprint {
		t.Fatalf("trusted %q, server has %q", seen, srv.Fingerprint)
	}

	// Collegamenti successivi con l'impronta nota.
	tg = target(srv)
	tg.KnownKey = srv.Fingerprint
	c, err = Dial(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()

	// Impronta diversa (host cambiato o MITM): rifiutato.
	tg.KnownKey = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if _, err := Dial(ctx, tg); err == nil || !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("expected ErrHostKeyChanged, got %v", err)
	}
}

func TestDialRejectsWrongPasswordAndUnreachable(t *testing.T) {
	srv := sshxtest.Start(t)
	tg := target(srv)
	tg.Secret = []byte("wrong")
	if _, err := Dial(context.Background(), tg); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, err := Dial(context.Background(), Target{Addr: "127.0.0.1:1", User: "u", Kind: "password", Secret: []byte("x")}); err == nil {
		t.Fatal("unreachable host did not fail")
	}
}

func TestRun(t *testing.T) {
	srv := sshxtest.Start(t)
	c, err := Dial(context.Background(), target(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	r, err := Run(context.Background(), c, "echo hi")
	if err != nil || r.Stdout != "ran:echo hi\n" || r.ExitCode != 0 {
		t.Fatalf("ok case: %+v %v", r, err)
	}
	r, err = Run(context.Background(), c, "fail now")
	if err != nil || r.ExitCode != 3 || r.Stderr != "boom\n" {
		t.Fatalf("failing command must be a result, not an error: %+v %v", r, err)
	}
	r, err = Run(context.Background(), c, "flood")
	if err != nil || len(r.Stdout) != MaxOutput || !r.Truncated {
		t.Fatalf("output not truncated: len=%d trunc=%v err=%v", len(r.Stdout), r.Truncated, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Run(ctx, c, "slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
}

// Un comando che finisce senza leggere lo stdin (es. sudo con NOPASSWD) non deve diventare un errore.
func TestRunStdinIgnoresInputTheCommandNeverReads(t *testing.T) {
	srv := sshxtest.Start(t)
	c, err := Dial(context.Background(), target(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	input := "s3cret\n" // come la password di sudo -S: piccola, la gara è tra la scrittura e la chiusura del canale
	for i := 0; i < 500; i++ {
		res, err := RunStdin(context.Background(), c, "echo hi", input)
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("run %d: %v %+v", i, err, res)
		}
	}
}

func TestStreamOutAndStreamIn(t *testing.T) {
	srv := sshxtest.Start(t)
	srv.ExecHandler = func(cmd string, stdin io.Reader, stdout, _ io.Writer) int {
		if strings.HasPrefix(cmd, "dump") {
			_, _ = stdout.Write(bytes.Repeat([]byte("SQL-LINE\n"), 20000)) // > MaxOutput
			return 0
		}
		if strings.HasPrefix(cmd, "restore") {
			b, _ := io.ReadAll(stdin)
			_, _ = stdout.Write([]byte("got:" + string(b)))
			return 0
		}
		return 1
	}
	c, err := Dial(context.Background(), target(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	var out bytes.Buffer
	res, err := StreamOut(context.Background(), c, "dump", "", &out)
	if err != nil || res.ExitCode != 0 || out.Len() != 20000*len("SQL-LINE\n") {
		t.Fatalf("StreamOut: err=%v code=%d len=%d", err, res.ExitCode, out.Len())
	}

	res, err = StreamIn(context.Background(), c, "restore", strings.NewReader("CREATE TABLE x(id int);"))
	if err != nil || res.ExitCode != 0 || res.Stdout != "got:CREATE TABLE x(id int);" {
		t.Fatalf("StreamIn: err=%v res=%+v", err, res)
	}
}

// A dead link (the server accepts the connection, then never answers) must not outlive the timeout.
func TestRunTimesOutWhenTheSessionNeverOpens(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		cfg := &ssh.ServerConfig{NoClientAuth: true}
		cfg.AddHostKey(signer)
		ssh.NewServerConn(conn, cfg) // the channel requests are never served
	}()
	c, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Run(ctx, c, "echo hi"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
}
