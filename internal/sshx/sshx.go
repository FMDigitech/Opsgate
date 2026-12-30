// Package sshx apre connessioni SSH (chiave o password) con verifica dell'host key TOFU
// ed esegue comandi con timeout e output limitato.
package sshx

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	dialTimeout      = 10 * time.Second
	handshakeTimeout = 15 * time.Second
	// MaxOutput è il limite per stdout e per stderr di un singolo comando.
	MaxOutput = 64 << 10
)

var ErrHostKeyChanged = errors.New("host key changed: possible man-in-the-middle; if the host was reinstalled, reset its host key")

type Target struct {
	Addr       string // host:port
	User       string
	Kind       string // "ssh_key" o "password"
	Secret     []byte
	Passphrase []byte                // opzionale per chiavi SSH cifrate
	KnownKey   string                // impronta già fissata; vuota al primo collegamento
	Trust      func(fp string) error // chiamata al primo collegamento per fissare l'impronta
}

func (t Target) auth() ([]ssh.AuthMethod, error) {
	if t.Kind == "ssh_key" {
		var (
			signer ssh.Signer
			err    error
		)
		if len(t.Passphrase) > 0 {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(t.Secret, t.Passphrase)
		} else {
			signer, err = ssh.ParsePrivateKey(t.Secret)
		}
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	pw := string(t.Secret)
	return []ssh.AuthMethod{
		ssh.Password(pw),
		// molti server accettano la password solo via keyboard-interactive
		ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
			answers := make([]string, len(qs))
			for i := range answers {
				answers[i] = pw
			}
			return answers, nil
		}),
	}, nil
}

func (t Target) hostKeyCallback() ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		if t.KnownKey == "" {
			if t.Trust != nil {
				return t.Trust(fp)
			}
			return errors.New("ssh host key verification required")
		}
		if subtle.ConstantTimeCompare([]byte(fp), []byte(t.KnownKey)) != 1 {
			return ErrHostKeyChanged
		}
		return nil
	}
}

func Dial(ctx context.Context, t Target) (*ssh.Client, error) {
	methods, err := t.auth()
	if err != nil {
		return nil, err
	}
	cfg := &ssh.ClientConfig{User: t.User, Auth: methods, HostKeyCallback: t.hostKeyCallback(), Timeout: dialTimeout}
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", t.Addr)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(handshakeTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	conn.SetDeadline(deadline) // l'handshake non deve poter restare appeso
	c, chans, reqs, err := ssh.NewClientConn(conn, t.Addr, cfg)
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

type Result struct {
	Stdout, Stderr string
	Truncated      bool
	ExitCode       int
	Duration       time.Duration
}

// Run esegue il comando; un exit code diverso da 0 NON è un errore. Errore = connessione, timeout o annullamento.
func Run(ctx context.Context, c *ssh.Client, command string) (*Result, error) {
	return RunStdin(ctx, c, command, "")
}

// RunStdin è Run con un testo sullo stdin del comando (usato per la password di `sudo -S`).
func RunStdin(ctx context.Context, c *ssh.Client, command, stdin string) (*Result, error) {
	// On a dead connection NewSession waits forever: the caller's timeout must cover it too.
	var sess *ssh.Session
	opened := make(chan error, 1)
	go func() {
		s, err := c.NewSession()
		sess = s
		opened <- err
	}()
	select {
	case err := <-opened:
		if err != nil {
			return nil, err
		}
	case <-ctx.Done(): // the goroutine ends when the caller closes the client
		return nil, ctx.Err()
	}
	defer sess.Close()
	var out, errOut limitedBuffer
	sess.Stdout, sess.Stderr = &out, &errOut
	if stdin != "" {
		// Non sess.Stdin: se il comando finisce senza leggere (es. sudo con NOPASSWD) la libreria
		// restituirebbe EOF come errore anche se il comando è riuscito. Qui l'errore di scrittura si ignora.
		w, err := sess.StdinPipe()
		if err != nil {
			return nil, err
		}
		go func() {
			w.Write([]byte(stdin))
			w.Close()
		}()
	}

	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- sess.Run(command) }()
	var runErr error
	select {
	case runErr = <-done:
	case <-ctx.Done():
		sess.Close()
		return nil, ctx.Err()
	}

	res := &Result{Stdout: out.String(), Stderr: errOut.String(), Truncated: out.truncated || errOut.truncated, Duration: time.Since(start)}
	var exit *ssh.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exit):
		res.ExitCode = exit.ExitStatus()
	default:
		return nil, runErr
	}
	return res, nil
}

// limitedBuffer scarta tutto oltre MaxOutput senza bloccare il comando remoto.
type limitedBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := MaxOutput - b.buf.Len(); n > room {
		b.truncated = true
		p = p[:max(room, 0)]
	}
	b.buf.Write(p)
	return n, nil // dichiara sempre tutto scritto: altrimenti ssh interrompe la sessione
}

func (b *limitedBuffer) String() string { return b.buf.String() }
