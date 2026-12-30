package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/coder/websocket"
)

// The agents that manage containers keep a WebSocket open to OpsGate (see agentapi/channel.go). Who may ask what is
// decided before getting here: this only replaces SSH as the way to reach Docker.

var errAgentGone = errors.New("the agent of this host went away: the action may still finish on the host")

// agentHub holds the open lines. shortcut: in the memory of this process, share them if OpsGate ever runs in more copies.
type agentHub struct {
	mu        sync.Mutex
	conns     map[int64]*agentConn // by inventory host
	terminals map[string]*agentTerminal
}

type agentConn struct {
	ws       *websocket.Conn
	token    string
	targetID int64
	gone     context.Context

	mu      sync.Mutex
	waiting map[string]chan agentapi.Response
}

// agentTerminal waits for the WebSocket that the agent opens for one shell.
type agentTerminal struct {
	targetID int64
	ws       chan *websocket.Conn
	done     chan struct{}
}

// agentChannel is called by an agent installed with the management of containers.
func (s *Server) agentChannel(w http.ResponseWriter, r *http.Request) {
	t, ok := s.agentTarget(w, r)
	if !ok {
		return
	}
	var cfg monitor.AgentConfig
	if json.Unmarshal(t.Config, &cfg) != nil || !agentapi.ContainersURL(cfg.URL) || t.HostID == nil {
		writeErr(w, 403, "managing containers needs a host of the inventory and an https or private address of OpsGate")
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(8 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	c := &agentConn{ws: ws, token: token, targetID: t.ID, gone: ctx, waiting: map[string]chan agentapi.Response{}}

	host := *t.HostID
	s.agents.mu.Lock()
	old := s.agents.conns[host]
	s.agents.conns[host] = c
	s.agents.mu.Unlock()
	if old != nil {
		old.ws.CloseNow()
	}
	defer func() {
		s.agents.mu.Lock()
		if s.agents.conns[host] == c {
			delete(s.agents.conns, host)
		}
		s.agents.mu.Unlock()
	}()

	go keepAlive(ctx, cancel, ws.Ping)
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var resp agentapi.Response
		if json.Unmarshal(b, &resp) != nil {
			return
		}
		c.mu.Lock()
		if answer := c.waiting[resp.ID]; answer != nil {
			answer <- resp // has room for one, and is removed with it
			delete(c.waiting, resp.ID)
		}
		c.mu.Unlock()
	}
}

// agentFor gives the line to the agent of a host, nil if there is none. The token is looked at every time: one that
// was replaced, or an agent moved to another host or deleted, must not go on.
func (s *Server) agentFor(ctx context.Context, hostID int64) *agentConn {
	s.agents.mu.Lock()
	c := s.agents.conns[hostID]
	s.agents.mu.Unlock()
	if c == nil {
		return nil
	}
	if t, err := s.Monitor.Store.AgentTarget(ctx, c.token); err != nil || t.HostID == nil || *t.HostID != hostID {
		if ctx.Err() == nil {
			c.ws.CloseNow()
		}
		return nil
	}
	return c
}

// ask sends a request and waits for its answer. A refusal of Docker is in Response.Error.
func (c *agentConn) ask(ctx context.Context, req agentapi.Request) (*agentapi.Response, error) {
	if req.ID == "" {
		req.ID = randomID()
	}
	answer := make(chan agentapi.Response, 1)
	c.mu.Lock()
	c.waiting[req.ID] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, req.ID)
		c.mu.Unlock()
	}()
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	// Not the context of the caller: a WebSocket is closed when a write is interrupted, and this one serves everybody.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := c.ws.Write(wctx, websocket.MessageText, b); err != nil {
		return nil, errAgentGone
	}
	select {
	case resp := <-answer:
		return &resp, nil
	case <-c.gone.Done():
		return nil, errAgentGone
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// openTerminal asks for a shell in a container and gives the WebSocket connected to it. close must be called.
func (s *Server) openTerminal(ctx context.Context, c *agentConn, req agentapi.Request) (ws *websocket.Conn, closeIt func(), err error) {
	req.ID, req.Op = randomID(), agentapi.OpTerminal
	term := &agentTerminal{targetID: c.targetID, ws: make(chan *websocket.Conn, 1), done: make(chan struct{})}
	s.agents.mu.Lock()
	s.agents.terminals[req.ID] = term
	s.agents.mu.Unlock()
	closeIt = func() {
		s.agents.mu.Lock()
		delete(s.agents.terminals, req.ID)
		s.agents.mu.Unlock()
		close(term.done)
	}
	resp, err := c.ask(ctx, req)
	if err == nil && resp.Error != "" {
		err = errors.New(resp.Error)
	}
	if err == nil {
		select {
		case ws = <-term.ws:
			return ws, closeIt, nil
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	closeIt()
	return nil, nil, err
}

// agentTerminalStream is called by an agent that has opened the shell asked by openTerminal.
func (s *Server) agentTerminalStream(w http.ResponseWriter, r *http.Request) {
	t, ok := s.agentTarget(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	s.agents.mu.Lock()
	term := s.agents.terminals[id]
	if term != nil && term.targetID == t.ID {
		delete(s.agents.terminals, id) // once
	} else {
		term = nil
	}
	s.agents.mu.Unlock()
	if term == nil {
		writeErr(w, 404, "nobody asked for this terminal")
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 << 10)
	term.ws <- ws
	<-term.done
}

// pipe passes on the messages of a WebSocket to another until one of them ends.
func pipe(ctx context.Context, cancel context.CancelFunc, dst, src *websocket.Conn) {
	defer cancel()
	defer dst.Close(websocket.StatusNormalClosure, "") // before cancel, which cuts it: the page tells an exit from a failure
	for {
		typ, b, err := src.Read(ctx)
		if err != nil || dst.Write(ctx, typ, b) != nil {
			return
		}
	}
}
