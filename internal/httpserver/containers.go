package httpserver

// Docker (M4): una vista di tutti i container di tutti gli host, log e start/stop/restart/kill.
// Si passa dall'agent dell'host se è collegato e autorizzato (agent_channel.go), altrimenti da SSH.
// L'elenco usa comandi fissi di sola lettura (nessun input utente nel comando); log e azioni passano
// da execBatch, quindi policy, coda e audit sono quelli di sempre.

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/docker"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/sshx"
	"github.com/FMDigitech/opsgate/internal/users"
)

const (
	snapshotTimeout = 25 * time.Second
	// Below the 60s after which the HTTP server (and most reverse proxies) drop the response:
	// a hung container must produce an error on the page, not a request that never answers.
	actionTimeout = 55 * time.Second
)

// transient: the connection dropped (reset, sshd MaxStartups...). Wrong credentials, a changed host
// key and timeouts are not worth a second try.
func transient(err error) bool {
	var ne net.Error
	return errors.Is(err, io.EOF) || (errors.As(err, &ne) && !ne.Timeout())
}

type hostDocker struct {
	HostID   int64  `json:"host_id"`
	HostName string `json:"host_name"`
	Profile  string `json:"profile"`
	Error    string `json:"error,omitempty"`
	Agent    bool   `json:"agent"` // reached through its agent, not over SSH
	docker.Snapshot
}

func (s *Server) dockerSnapshot(r *http.Request, u *users.User, via string, h *inventory.Host, quick bool) hostDocker {
	out := hostDocker{HostID: h.ID, HostName: h.Name, Profile: h.Profile, Snapshot: docker.Parse("")}
	ctx, cancel := context.WithTimeout(r.Context(), snapshotTimeout)
	defer cancel()
	fail := func(msg string) hostDocker {
		out.Error = msg
		s.record(r, u, "docker.list", h.Name, audit.OutcomeError, map[string]any{"error": msg, "via": via})
		return out
	}
	if agent := s.agentFor(ctx, h.ID); agent != nil {
		out.Agent = true
		resp, err := agent.ask(ctx, agentapi.Request{Op: agentapi.OpSnapshot, Quick: quick})
		switch {
		case err != nil:
			return fail(errText(err))
		case resp.Error != "" || resp.Snapshot == nil:
			return fail(clip(cmp.Or(resp.Error, "no list from the agent"), 300))
		}
		out.Snapshot = *resp.Snapshot
		s.record(r, u, "docker.list", h.Name, audit.OutcomeOK, map[string]any{"via": via, "containers": len(out.Containers), "channel": "agent"})
		return out
	}
	client, _, err := s.connect(ctx, r, u, h)
	if err != nil && transient(err) {
		time.Sleep(500 * time.Millisecond)
		client, _, err = s.connect(ctx, r, u, h)
	}
	if err != nil {
		return fail(errText(err))
	}
	defer client.Close()
	cmd := docker.SnapshotCommand
	if quick {
		cmd = docker.QuickCommand
	}
	res, err := sshx.Run(ctx, client, cmd)
	if err != nil {
		return fail(errText(err))
	}
	out.Snapshot = docker.Parse(res.Stdout)
	if len(out.Containers) == 0 && len(out.Images) == 0 && strings.TrimSpace(res.Stderr) != "" {
		return fail(clip(strings.TrimSpace(strings.SplitN(res.Stderr, "\n", 2)[0]), 300))
	}
	if res.Truncated { // shortcut: l'output di un comando è limitato a 64 KiB (~250 container per host)
		out.Error = "output truncated: some containers may be missing"
	}
	s.record(r, u, "docker.list", h.Name, audit.OutcomeOK, map[string]any{"via": via, "containers": len(out.Containers)})
	return out
}

// dockerOverview interroga in parallelo gli host indicati (tutti se hostID == 0); quick = senza statistiche.
func (s *Server) dockerOverview(w http.ResponseWriter, r *http.Request, u *users.User, via string, hostID int64, quick bool) ([]hostDocker, error) {
	hosts, err := s.hostsFor(r.Context(), u)
	if err != nil {
		return nil, err
	}
	var picked []inventory.Host
	for _, h := range hosts {
		if hostID == 0 || h.ID == hostID {
			picked = append(picked, h)
		}
	}
	extendWriteDeadline(w, snapshotTimeout*time.Duration(len(picked)/execParallel+1))
	out := make([]hostDocker, len(picked))
	sem := make(chan struct{}, execParallel)
	var wg sync.WaitGroup
	for i := range picked {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = s.dockerSnapshot(r, u, via, &picked[i], quick)
		}()
	}
	wg.Wait()
	return out, nil
}

// listContainers: ?hosts=1 gives only the names of the hosts, without contacting them; ?host= asks one, so that the page
// does not wait for the slowest; ?quick=1 leaves out the statistics.
func (s *Server) listContainers(w http.ResponseWriter, r *http.Request, u *users.User) {
	q := r.URL.Query()
	if q.Get("hosts") == "1" {
		hosts, err := s.hostsFor(r.Context(), u)
		if err != nil {
			s.Log.Error("containers", "error", err)
			writeErr(w, 500, "internal error")
			return
		}
		out := make([]hostDocker, len(hosts))
		for i, h := range hosts {
			out[i] = hostDocker{HostID: h.ID, HostName: h.Name, Profile: h.Profile, Snapshot: docker.Parse("")}
		}
		writeJSON(w, 200, out)
		return
	}
	var host int64
	if v := q.Get("host"); v != "" {
		var err error
		if host, err = strconv.ParseInt(v, 10, 64); err != nil || host < 1 {
			writeErr(w, 400, "invalid host")
			return
		}
	}
	out, err := s.dockerOverview(w, r, u, "ui", host, q.Get("quick") == "1")
	if err != nil {
		s.Log.Error("containers", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, out)
}

// containerLogs: sola lettura, aperto anche all'utente sola lettura.
func (s *Server) containerLogs(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	cmd, err := docker.LogsCommand(r.PathValue("name"), tail)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	_, _, results := s.execBatch(r, u, []int64{id}, cmd, 30*time.Second, execOpts{via: "ui", maxClass: policy.Read})
	writeJSON(w, 200, results[0])
}

// containerAction: un admin dalla UI esegue subito; per gli altri decide la policy (kill è distruttivo).
func (s *Server) containerAction(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	cmd, err := docker.ActionCommand(r.PathValue("action"), r.PathValue("name"))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// Closing the page must not cut the action (and its audit entry) in half.
	r = r.WithContext(context.WithoutCancel(r.Context()))
	_, _, results := s.execBatch(r, u, []int64{id}, cmd, actionTimeout, execOpts{via: "ui", maxClass: uiClass(u)})
	if results[0].Error == "timeout" {
		results[0].Error = "no answer from Docker within " + actionTimeout.String() + ": the action may still finish on the host, or the container is hung"
	}
	writeJSON(w, 200, results[0])
}

// containerStats refreshes a single host without polling every server in the inventory.
func (s *Server) containerStats(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !docker.ValidName(name) {
		writeErr(w, 400, "invalid container name")
		return
	}
	h, err := s.hostFor(r.Context(), u, id)
	if err != nil {
		s.inventoryErr(w, "get host", err)
		return
	}
	extendWriteDeadline(w, snapshotTimeout)
	snapshot := s.dockerSnapshot(r, u, "ui", h, false)
	for _, c := range snapshot.Containers {
		if c.Name == name || c.ID == name {
			writeJSON(w, 200, c)
			return
		}
	}
	if snapshot.Error != "" {
		writeErr(w, 502, snapshot.Error)
		return
	}
	writeErr(w, 404, "container not found, refresh the list")
}
