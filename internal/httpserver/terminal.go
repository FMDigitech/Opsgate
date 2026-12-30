package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/docker"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/users"
	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// terminal è una shell interattiva via WebSocket. Una shell non si può filtrare con la policy dei comandi
// (root con "su", script, ecc.), quindi è riservata agli admin e agli host trusted.
// Nell'audit finiscono apertura e chiusura della sessione, non i tasti premuti.
func (s *Server) terminal(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	h, err := s.hostFor(r.Context(), u, id)
	if err != nil {
		s.inventoryErr(w, "host get", err)
		return
	}
	action, target, command := "terminal", h.Name, ""
	var inside agentapi.Request
	if n := r.PathValue("name"); n != "" {
		shell := r.URL.Query().Get("shell")
		if shell == "" {
			shell = "sh"
		}
		if !docker.ValidName(n) || (shell != "sh" && shell != "bash") {
			writeErr(w, 400, "invalid container or shell")
			return
		}
		action, target, command = "docker.terminal", h.Name+"/"+n, "docker exec -it "+n+" /bin/"+shell
		inside = agentapi.Request{Container: n, Shell: shell}
	}
	if h.Profile != policy.ProfileTrusted {
		s.record(r, u, action+".open", target, audit.OutcomeDenied, map[string]any{"reason": "host is not trusted"})
		writeErr(w, 403, "the web terminal is only available on trusted hosts")
		return
	}

	// I timeout del server HTTP non valgono per una sessione che resta aperta.
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Time{})
	rc.SetWriteDeadline(time.Time{})
	ws, err := websocket.Accept(w, r, nil) // rifiuta le richieste da un'altra origine
	if err != nil {
		return
	}
	ws.SetReadLimit(64 << 10)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	fail := func(msg string) {
		s.record(r, u, action+".open", target, audit.OutcomeError, map[string]any{"error": msg})
		ws.Close(websocket.StatusInternalError, clip(msg, 120))
	}

	cols, rows := queryInt(r, "cols", 80, 20, 500), queryInt(r, "rows", 24, 5, 200)
	cctx, ccancel := context.WithTimeout(ctx, 20*time.Second)
	if command != "" {
		if agent := s.agentFor(ctx, h.ID); agent != nil {
			inside.Cols, inside.Rows = cols, rows
			remote, closeRemote, err := s.openTerminal(cctx, agent, inside)
			ccancel()
			if err != nil {
				fail(errText(err))
				return
			}
			defer closeRemote()
			defer s.recordTerminal(r, u, action, target, map[string]any{"channel": "agent"})()
			go pipe(ctx, cancel, ws, remote)
			go pipe(ctx, cancel, remote, ws)
			go keepAlive(ctx, cancel, ws.Ping, remote.Ping)
			<-ctx.Done()
			ws.Close(websocket.StatusNormalClosure, "")
			return
		}
	}
	client, credName, err := s.connect(cctx, r, u, h)
	ccancel()
	if err != nil {
		fail(errText(err))
		return
	}
	defer client.Close()
	sess, err := client.NewSession()
	if err != nil {
		fail(err.Error())
		return
	}
	defer sess.Close()

	if err := sess.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}); err != nil {
		fail(err.Error())
		return
	}
	stdin, err1 := sess.StdinPipe()
	stdout, err2 := sess.StdoutPipe()
	if err1 != nil || err2 != nil {
		fail("cannot attach terminal")
		return
	}
	if command == "" {
		err = sess.Shell()
	} else {
		err = sess.Start(command)
	}
	if err != nil {
		fail("cannot start shell")
		return
	}

	defer s.recordTerminal(r, u, action, target, map[string]any{"credential": credName})()

	go func() { // host -> browser
		defer cancel()
		buf := make([]byte, 32<<10)
		for {
			n, err := stdout.Read(buf)
			if n > 0 && ws.Write(ctx, websocket.MessageBinary, buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { // browser -> host: binario = tasti, testo = JSON di controllo
		defer cancel()
		for {
			typ, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				if _, err := stdin.Write(data); err != nil {
					return
				}
				continue
			}
			var m struct {
				Type       string `json:"type"`
				Cols, Rows int
			}
			if json.Unmarshal(data, &m) == nil && m.Type == "resize" && m.Cols > 0 && m.Rows > 0 {
				sess.WindowChange(min(m.Rows, 200), min(m.Cols, 500))
			}
		}
	}()
	go keepAlive(ctx, cancel, ws.Ping, sshPing(client))
	go func() { sess.Wait() }() // l'utente ha scritto "exit"

	<-ctx.Done()
	sess.Close()
	ws.Close(websocket.StatusNormalClosure, "")
}

// recordTerminal writes the opening of a session in the audit log; what it returns writes the end.
func (s *Server) recordTerminal(r *http.Request, u *users.User, action, target string, detail map[string]any) func() {
	s.record(r, u, action+".open", target, audit.OutcomeOK, detail)
	opened := time.Now()
	return func() {
		s.record(r, u, action+".close", target, audit.OutcomeOK, map[string]any{"seconds": int(time.Since(opened).Seconds())})
	}
}

// keepAlive keeps idle sessions open through proxies and NAT, and ends them when the link is dead.
func keepAlive(ctx context.Context, cancel context.CancelFunc, pings ...func(context.Context) error) {
	const every = 30 * time.Second
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, ping := range pings {
			pctx, stop := context.WithTimeout(ctx, every)
			err := ping(pctx)
			stop()
			if err != nil {
				cancel()
				return
			}
		}
	}
}

func sshPing(c *ssh.Client) func(context.Context) error {
	return func(ctx context.Context) error {
		done := make(chan error, 1)
		go func() { // blocks on a dead connection until the client is closed
			_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
			done <- err
		}()
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func queryInt(r *http.Request, key string, def, lo, hi int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil {
		return def
	}
	return min(max(v, lo), hi)
}
