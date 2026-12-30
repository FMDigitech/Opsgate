package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/k8s"
	"github.com/FMDigitech/opsgate/internal/users"
	"github.com/coder/websocket"
)

func (s *Server) clusterManagement(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Managed *bool `json:"managed"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Managed == nil {
		writeErr(w, 400, "choose a management mode")
		return
	}
	name, err := s.K8s.SetManaged(r.Context(), id, *body.Managed)
	if errors.Is(err, k8s.ErrNotFound) {
		writeErr(w, 404, "cluster not found")
		return
	}
	if err != nil {
		writeErr(w, 500, "could not update cluster")
		return
	}
	s.record(r, u, "k8s.management", name, audit.OutcomeOK, map[string]any{"managed": *body.Managed})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) podAction(action string) func(http.ResponseWriter, *http.Request, *users.User) {
	return func(w http.ResponseWriter, r *http.Request, u *users.User) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		t := k8s.Target{Namespace: r.PathValue("namespace"), Pod: r.PathValue("pod"), UID: q.Get("uid")}
		if !t.Valid() {
			writeErr(w, 400, "invalid pod reference")
			return
		}
		cfg, cluster, err := s.K8s.Config(r.Context(), id)
		if err != nil {
			writeErr(w, 404, "cluster unavailable")
			return
		}
		target := cluster + "/" + t.Namespace + "/" + t.Pod
		container := q.Get("container")
		details := map[string]any{"uid": t.UID, "container": container}
		if (action == "restart" || action == "kill" || action == "terminal") && !cfg.Managed {
			s.record(r, u, "k8s."+action, target, audit.OutcomeDenied, details)
			writeErr(w, 403, "pod actions are disabled on this cluster")
			return
		}
		if action == "terminal" {
			s.podTerminal(w, r, u, cfg, target, t, container)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		var result any
		outcome := audit.OutcomeOK
		switch action {
		case "logs":
			var logs string
			var truncated bool
			logs, truncated, err = cfg.Logs(ctx, t, container, queryInt(r, "tail", 200, 1, 1000), q.Get("previous") == "true")
			result = map[string]any{"stdout": logs, "truncated": truncated}
		case "stats":
			result, err = cfg.PodMetrics(ctx, t)
		case "restart":
			// Admin manual UI action (route is admin-only): evict immediately without queuing an approval.
			if err = cfg.Restart(ctx, t, true); err == nil {
				result = execResult{
					HostName: target,
					Status:   "ok",
					Stdout:   "Eviction accepted. Refresh Kubernetes to check the replacement pod.",
				}
			}
		case "kill":
			if err = cfg.Kill(ctx, t); err == nil {
				result = execResult{HostName: target, Status: "ok", Stdout: "Pod force deleted."}
			}
		}
		if err != nil {
			s.record(r, u, "k8s."+action, target, audit.OutcomeError, details)
			writeErr(w, 502, errText(err))
			return
		}
		s.record(r, u, "k8s."+action, target, outcome, details)
		writeJSON(w, 200, result)
	}
}

func (s *Server) approvedRestart(r *http.Request, requester *users.User, a *approvals.Approval, by string) execResult {
	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	res := execResult{HostName: a.HostName, Status: "error"}
	var t k8s.Target
	cfg, _, err := s.K8s.Config(ctx, a.ClusterID)
	if err == nil {
		if requester.Role != users.RoleAdmin || json.Unmarshal(a.Op, &t) != nil || !t.Valid() {
			err = errors.New("invalid restart request or permissions")
		} else {
			res.HostName += "/" + t.Namespace + "/" + t.Pod
			err = cfg.Restart(ctx, t, true)
		}
	}
	outcome := audit.OutcomeError
	if err != nil {
		res.Error = errText(err)
	} else {
		res.Status = "ok"
		res.Stdout = "Eviction accepted. Refresh Kubernetes to check the replacement pod."
		outcome = audit.OutcomeOK
	}
	res.DurationMS = int(time.Since(started).Milliseconds())
	s.record(r, requester, "k8s.restart", res.HostName, outcome, map[string]any{"approval_id": a.ID, "approved_by": by, "uid": t.UID})
	return res
}

func (s *Server) podTerminal(w http.ResponseWriter, r *http.Request, u *users.User, cfg *k8s.Config, target string, t k8s.Target, container string) {
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Time{})
	rc.SetWriteDeadline(time.Time{})
	browser, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer browser.CloseNow()
	browser.SetReadLimit(64 << 10)
	shell := r.URL.Query().Get("shell")
	if shell == "" {
		shell = "sh"
	}
	target += "/" + container
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	dial, stop := context.WithTimeout(ctx, 20*time.Second)
	upstream, err := cfg.OpenShell(dial, t, container, shell)
	stop()
	if err != nil {
		s.record(r, u, "k8s.terminal.open", target, audit.OutcomeError, nil)
		browser.Close(websocket.StatusInternalError, clip(errText(err), 116))
		return
	}
	defer upstream.CloseNow()
	if s.record(r, u, "k8s.terminal.open", target, audit.OutcomeOK, map[string]any{"uid": t.UID, "shell": shell}) != nil {
		return
	}
	started := time.Now()
	defer func() {
		s.record(r.WithContext(context.WithoutCancel(r.Context())), u, "k8s.terminal.close", target, audit.OutcomeOK, map[string]any{"seconds": int(time.Since(started).Seconds())})
	}()
	sendSize := func(cols, rows int) error {
		size, _ := json.Marshal(struct{ Width, Height int }{min(cols, 500), min(rows, 200)})
		return upstream.Write(ctx, websocket.MessageBinary, append([]byte{4}, size...))
	}
	if sendSize(queryInt(r, "cols", 80, 20, 500), queryInt(r, "rows", 24, 5, 200)) != nil {
		return
	}
	go keepAlive(ctx, cancel, browser.Ping, func(ctx context.Context) error {
		upstream.Ping(ctx) // traffic for idle proxies; a missing reply does not end the session
		return nil
	})
	// The browser may only send terminal input and resize events, never raw Kubernetes channels.
	go func() {
		defer cancel()
		for {
			typ, data, err := browser.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				if upstream.Write(ctx, websocket.MessageBinary, append([]byte{0}, data...)) != nil {
					return
				}
			} else {
				var m struct {
					Type       string
					Cols, Rows int
				}
				if json.Unmarshal(data, &m) == nil && m.Type == "resize" && m.Cols > 0 && m.Rows > 0 {
					if sendSize(m.Cols, m.Rows) != nil {
						return
					}
				}
			}
		}
	}()
	for {
		_, data, err := upstream.Read(ctx)
		if err != nil {
			browser.Close(websocket.StatusNormalClosure, "Pod session closed")
			return
		}
		if len(data) < 2 {
			continue
		}
		switch data[0] {
		case 1, 2:
			if browser.Write(ctx, websocket.MessageBinary, data[1:]) != nil {
				return
			}
		case 3:
			var status struct{ Status, Message string }
			if json.Unmarshal(data[1:], &status) == nil && status.Status == "Success" {
				browser.Close(websocket.StatusNormalClosure, "")
				return
			}
			browser.Close(websocket.StatusInternalError, clip(status.Message, 116))
			return
		}
	}
}
