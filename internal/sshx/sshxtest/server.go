// Package sshxtest è un server SSH in-process per i test: accetta la password "pw" e risponde a "exec".
//
//	"<cmd>"           -> stdout "ran:<cmd>\n", exit 0
//	contiene "fail"   -> stderr "boom\n", exit 3
//	contiene "slow"   -> attende 400ms prima di rispondere
//	contiene "flood"  -> scrive 200 KB su stdout (test del troncamento)
//
// Supporta anche il sottosistema sftp (sul filesystem reale).
package sshxtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const Password = "pw"

type Server struct {
	Addr        string // 127.0.0.1:porta
	Fingerprint string // impronta SHA256 dell'host key

	// ExecHandler, if set, handles exec requests with access to stdin/stdout/stderr.
	ExecHandler func(cmd string, stdin io.Reader, stdout, stderr io.Writer) int

	mu      sync.Mutex
	replies map[string]string
}

// Reply fa rispondere con out ai comandi che contengono substr (prima delle risposte fisse).
func (s *Server) Reply(substr, out string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replies == nil {
		s.replies = map[string]string{}
	}
	s.replies[substr] = out
}

func (s *Server) reply(cmd string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.replies {
		if strings.Contains(cmd, k) {
			return v, true
		}
	}
	return "", false
}

func Start(t testing.TB) *Server {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if string(pw) == Password {
			return nil, nil
		}
		return nil, ssh.ErrNoAuth
	}}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	srv := &Server{Addr: ln.Addr().String(), Fingerprint: ssh.FingerprintSHA256(signer.PublicKey())}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.serve(conn, cfg)
		}
	}()
	return srv
}

func (s *Server) serve(conn net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			nc.Reject(ssh.UnknownChannelType, "only sessions")
			continue
		}
		ch, creqs, err := nc.Accept()
		if err != nil {
			return
		}
		go s.handleSession(ch, creqs)
	}
}

func (s *Server) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range reqs {
		if req.Type == "subsystem" && strings.HasSuffix(string(req.Payload), "sftp") {
			req.Reply(true, nil)
			if srv, err := sftp.NewServer(ch); err == nil {
				srv.Serve() // lavora sul filesystem reale: i test usano t.TempDir()
			}
			return
		}
		if req.Type == "pty-req" || req.Type == "window-change" {
			req.Reply(true, nil)
			continue
		}
		if req.Type != "exec" {
			req.Reply(false, nil)
			continue
		}
		var p struct{ Cmd string }
		ssh.Unmarshal(req.Payload, &p)
		req.Reply(true, nil)
		if s.ExecHandler != nil {
			code := s.ExecHandler(p.Cmd, ch, ch, ch.Stderr())
			ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
			return
		}
		status := uint32(0)
		if strings.Contains(p.Cmd, "slow") {
			time.Sleep(400 * time.Millisecond)
		}
		out, custom := s.reply(p.Cmd)
		switch {
		case custom:
			ch.Write([]byte(out))
		case strings.Contains(p.Cmd, "docker ps -a"): // elenco container (M4): una risposta fissa, nessun Docker vero
			ch.Write([]byte(DockerSnapshot))
		case strings.Contains(p.Cmd, "flood"):
			ch.Write([]byte(strings.Repeat("x", 200<<10)))
		case strings.Contains(p.Cmd, "fail"):
			ch.Stderr().Write([]byte("boom\n"))
			status = 3
		default:
			ch.Write([]byte("ran:" + p.Cmd + "\n"))
		}
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		return
	}
}

// DockerSnapshot è l'output che il server di test dà al comando di scoperta Docker.
const DockerSnapshot = "abc123|web|nginx:1|running|Up 2 hours|0.0.0.0:80->80/tcp|shop\n" +
	"def456|worker|app:2|exited|Exited (1) 1 hour ago||shop\n@@@\n" +
	"abc123|0.50%|12MiB / 1GiB|25kB / 4kB|1MB / 2MB|8\n@@@\nnginx:1|1a2b|190MB\n@@@\ndata|local\n"
