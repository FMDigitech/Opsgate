package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/docker"
)

// channel keeps a line open to OpsGate, over which it can ask what agentapi.Request says and nothing else.
func (a *agent) channel(ctx context.Context) {
	if !agentapi.ContainersURL(a.URL) {
		log.Print("containers are not managed: that needs an https address of OpsGate, or its private IP address over http")
		return
	}
	wait := time.Second
	for {
		started := time.Now()
		err := a.serve(ctx, dockerSocket)
		if time.Since(started) > time.Minute {
			wait = time.Second
		}
		log.Printf("line for the containers closed, trying again in %s: %v", wait, err)
		time.Sleep(wait)
		wait = min(2*wait, 30*time.Second)
	}
}

func (a *agent) dial(ctx context.Context, path string) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, a.URL+path, &websocket.DialOptions{
		HTTPClient: a.client, HTTPHeader: http.Header{"Authorization": {"Bearer " + a.Token}},
	})
	if err == nil {
		ws.SetReadLimit(64 << 10)
	}
	return ws, err
}

func (a *agent) serve(ctx context.Context, e engine) error {
	ws, err := a.dial(ctx, "/api/agent/channel")
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	log.Print("line for the containers open")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go ping(ctx, cancel, ws)
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		var req agentapi.Request
		if err := json.Unmarshal(b, &req); err != nil {
			return err
		}
		go func() {
			// Not tied to the line: a restart that has begun is finished even if OpsGate goes away.
			opCtx, stop := context.WithTimeout(context.Background(), 55*time.Second)
			defer stop()
			resp := a.answer(opCtx, e, req)
			resp.ID = req.ID
			b, _ := json.Marshal(resp)
			ws.Write(ctx, websocket.MessageText, b)
		}()
	}
}

// ping finds out that the line is dead, which a silent network does not tell.
func ping(ctx context.Context, cancel context.CancelFunc, ws *websocket.Conn) {
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
		pctx, stop := context.WithTimeout(ctx, 30*time.Second)
		err := ws.Ping(pctx)
		stop()
		if err != nil {
			return
		}
	}
}

// answer does one request. OpsGate checks them too, but this program runs as root and trusts nobody.
func (a *agent) answer(ctx context.Context, e engine, req agentapi.Request) (resp agentapi.Response) {
	var err error
	switch {
	case req.Op == agentapi.OpSnapshot:
		resp.Snapshot, err = e.snapshot(ctx, req.Quick)
	case !docker.ValidName(req.Container):
		err = errors.New("invalid container name")
	case req.Op == agentapi.OpLogs:
		var stdout, stderr tailBuffer
		stdout, stderr, err = e.logs(ctx, req.Container, min(max(req.Tail, 1), 1000))
		clean := func(t tailBuffer) string { return strings.ReplaceAll(string(t.b), "\x00", "") } // PostgreSQL takes no NUL
		resp.Stdout, resp.Stderr, resp.Truncated = clean(stdout), clean(stderr), stdout.cut || stderr.cut
	case req.Op == agentapi.OpTerminal:
		err = a.terminal(ctx, e, req)
	case docker.ValidAction(req.Op):
		if err = e.call(ctx, http.MethodPost, "/containers/"+req.Container+"/"+req.Op, nil, nil); err == nil {
			resp.Stdout = req.Container + "\n"
		}
	default:
		err = errors.New("this agent cannot do that")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		resp.Error = "no answer from Docker"
	} else if err != nil {
		resp.Error = err.Error()
	}
	return resp
}

// terminal opens a shell and a WebSocket for it, then leaves them connected to each other.
func (a *agent) terminal(ctx context.Context, e engine, req agentapi.Request) error {
	if req.Shell != "sh" && req.Shell != "bash" {
		return errors.New("invalid shell")
	}
	sh, err := e.shell(ctx, req.Container, req.Shell)
	if err != nil {
		return err
	}
	ws, err := a.dial(ctx, "/api/agent/terminal/"+url.PathEscape(req.ID))
	if err != nil {
		sh.Close()
		return err
	}
	e.resize(ctx, sh, req.Cols, req.Rows)
	live, cancel := context.WithCancel(context.Background())
	go func() { // container -> OpsGate
		defer cancel()
		buf := make([]byte, 32<<10)
		for {
			n, err := sh.out.Read(buf)
			if n > 0 && ws.Write(live, websocket.MessageBinary, buf[:n]) != nil {
				return
			}
			if err != nil {
				ws.Close(websocket.StatusNormalClosure, "")
				return
			}
		}
	}()
	go func() { // OpsGate -> container
		defer cancel()
		for {
			typ, b, err := ws.Read(live)
			if err != nil {
				return
			}
			var size agentapi.Resize
			if typ == websocket.MessageBinary {
				if _, err := sh.Write(b); err != nil {
					return
				}
			} else if json.Unmarshal(b, &size) == nil && size.Type == "resize" {
				e.resize(live, sh, size.Cols, size.Rows)
			}
		}
	}()
	go ping(live, cancel, ws)
	go func() {
		<-live.Done()
		// Docker leaves the shell running when nobody is connected any more: Ctrl-C and Ctrl-D end it.
		// shortcut: a program that ignores both stays, signal its process if that turns out to matter.
		sh.SetWriteDeadline(time.Now().Add(2 * time.Second))
		sh.Write([]byte{3})
		time.Sleep(200 * time.Millisecond)
		sh.Write([]byte{4})
		time.Sleep(200 * time.Millisecond)
		sh.Close()
		ws.CloseNow()
	}()
	return nil
}
