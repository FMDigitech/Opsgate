package httpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/users"
)

const maxAgentReport = 512 << 10

// --- Agent ---

func (s *Server) agentInstall(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	io.WriteString(w, monitor.AgentInstallScript)
}

// agentBinary gives the program that the installer puts on the host. Public, as the installer: no secret in it.
func (s *Server) agentBinary(w http.ResponseWriter, r *http.Request) {
	arch := r.PathValue("arch")
	if arch != "amd64" && arch != "arm64" {
		writeErr(w, 404, "no agent for this architecture")
		return
	}
	path := filepath.Join(s.AgentDir, "opsgate-agent-linux-"+arch)
	f, err := os.Open(path)
	if err != nil {
		s.Log.Error("agent program not found", "error", err)
		writeErr(w, 404, "this OpsGate comes without the agent program")
		return
	}
	defer f.Close()
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute)) // slow lines
	w.Header().Set("Content-Type", "application/octet-stream")
	if sig, err := os.ReadFile(path + ".sig"); err == nil {
		w.Header().Set("X-OpsGate-Signature", strings.TrimSpace(string(sig)))
	}
	http.ServeContent(w, r, "", time.Time{}, f)
}

// agentTarget is the host whose agent is calling.
func (s *Server) agentTarget(w http.ResponseWriter, r *http.Request) (*monitor.Target, bool) {
	if !s.requireMonitor(w) {
		return nil, false
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	t, err := s.Monitor.Store.AgentTarget(r.Context(), token)
	if errors.Is(err, monitor.ErrAgentToken) {
		writeErr(w, 401, "unauthorized")
		return nil, false
	}
	if err != nil {
		writeMonitorErr(w, s, err)
		return nil, false
	}
	return t, true
}

// agentConfig tells an agent what to do; it asks at start, then finds the same in the answer to each report.
func (s *Server) agentConfig(w http.ResponseWriter, r *http.Request) {
	if t, ok := s.agentTarget(w, r); ok {
		s.writeAgentConfig(w, r, t)
	}
}

func (s *Server) writeAgentConfig(w http.ResponseWriter, r *http.Request, t *monitor.Target) {
	cfg, err := s.Monitor.Store.AgentSettings(r.Context(), t)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // it may hold passwords
	writeJSON(w, 200, cfg)
}

func (s *Server) agentReport(w http.ResponseWriter, r *http.Request) {
	t, ok := s.agentTarget(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, 400, "report not readable or too large")
		return
	}
	// An agent that hangs up must not leave a report half stored.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 50*time.Second)
	defer cancel()
	if err := s.Monitor.Ingest(ctx, t, string(body)); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.writeAgentConfig(w, r, t)
}

// agentUpdatable tells whether this OpsGate has signed agents to offer.
func (s *Server) agentUpdatable() bool {
	for _, arch := range []string{"amd64", "arm64"} {
		if _, err := os.Stat(filepath.Join(s.AgentDir, "opsgate-agent-linux-"+arch+".sig")); err != nil {
			return false
		}
	}
	return true
}

func (s *Server) agentRelease(w http.ResponseWriter, _ *http.Request, _ *users.User) {
	writeJSON(w, 200, map[string]any{"version": agentapi.Version, "signed": s.agentUpdatable()})
}

// updateAgents asks the agents of the given hosts to move to the version that comes with this OpsGate.
func (s *Server) updateAgents(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	var req struct {
		TargetIDs []int64 `json:"target_ids"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !s.agentUpdatable() {
		writeErr(w, 400, "this OpsGate was built without signed agents: run a new install command on the host instead")
		return
	}
	for _, id := range req.TargetIDs {
		err := s.canUseTarget(r.Context(), u, id)
		var t *monitor.Target
		if err == nil {
			t, err = s.Monitor.Store.GetTarget(r.Context(), id)
		}
		if err == nil {
			err = s.Monitor.Store.RequestAgentUpdate(r.Context(), t)
		}
		if err != nil {
			writeMonitorErr(w, s, err)
			return
		}
		s.record(r, u, "monitor.agent_update", t.Name, audit.OutcomeOK, map[string]any{"target_id": id, "version": agentapi.Version})
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Databases asked by the agent ---

func (s *Server) listDatabases(w http.ResponseWriter, r *http.Request, u *users.User) {
	t, ok := s.visibleTarget(w, r, u)
	if !ok {
		return
	}
	list, err := s.Monitor.Store.Databases(r.Context(), t.ID)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	secure, err := s.Monitor.Store.SecureAgent(r.Context(), t)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, map[string]any{"databases": list, "secure": secure})
}

// saveDatabase serves both POST (no database in the path) and PUT.
func (s *Server) saveDatabase(w http.ResponseWriter, r *http.Request, u *users.User) {
	t, ok := s.visibleTarget(w, r, u)
	if !ok {
		return
	}
	if t.Kind != monitor.KindAgent {
		writeErr(w, 400, "databases need the agent")
		return
	}
	var req monitor.Database
	if !decode(w, r, &req) {
		return
	}
	req.ID, req.TargetID = 0, t.ID
	if r.Method == http.MethodPut {
		id, err := strconv.ParseInt(r.PathValue("db"), 10, 64)
		if err != nil || id <= 0 {
			writeErr(w, 400, "invalid id")
			return
		}
		req.ID = id
	}
	secure, err := s.Monitor.Store.SecureAgent(r.Context(), t)
	if err == nil {
		err = s.Monitor.Store.SaveDatabase(r.Context(), &req, secure)
	}
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.database_save", t.Name+" / "+req.Name, audit.OutcomeOK, map[string]any{"target_id": t.ID, "engine": req.Engine,
		"host": req.Host, "port": req.Port, "username": req.Username})
	writeJSON(w, 200, req)
}

func (s *Server) deleteDatabase(w http.ResponseWriter, r *http.Request, u *users.User) {
	t, ok := s.visibleTarget(w, r, u)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("db"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid id")
		return
	}
	name, err := s.Monitor.Store.DeleteDatabase(r.Context(), t.ID, id)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.database_delete", t.Name+" / "+name, audit.OutcomeOK, map[string]any{"target_id": t.ID})
	w.WriteHeader(http.StatusNoContent)
}

// agentCommand makes a new token: the agent installed with the previous one stops being accepted.
func (s *Server) agentCommand(w http.ResponseWriter, r *http.Request, u *users.User) {
	t, ok := s.visibleTarget(w, r, u)
	if !ok {
		return
	}
	containers := r.URL.Query().Get("containers") == "1"
	cmd, err := s.Monitor.Store.AgentCommand(r.Context(), t.ID, containers)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.agent_token", t.Name, audit.OutcomeOK, map[string]any{"target_id": t.ID, "containers": containers})
	writeJSON(w, 200, map[string]string{"command": cmd})
}

// --- Services and levels ---

func (s *Server) visibleTarget(w http.ResponseWriter, r *http.Request, u *users.User) (*monitor.Target, bool) {
	if !s.requireMonitor(w) {
		return nil, false
	}
	id, ok := pathID(w, r)
	if !ok {
		return nil, false
	}
	err := s.canUseTarget(r.Context(), u, id)
	var t *monitor.Target
	if err == nil {
		t, err = s.Monitor.Store.GetTarget(r.Context(), id)
	}
	if err != nil {
		writeMonitorErr(w, s, err)
		return nil, false
	}
	return t, true
}

func (s *Server) listTargetServices(w http.ResponseWriter, r *http.Request, u *users.User) {
	t, ok := s.visibleTarget(w, r, u)
	if !ok {
		return
	}
	list, err := s.Monitor.Store.ListServices(r.Context(), t.ID)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) updateTargetServices(w http.ResponseWriter, r *http.Request, u *users.User) {
	t, ok := s.visibleTarget(w, r, u)
	if !ok {
		return
	}
	var req []monitor.ServiceSetting
	if !decode(w, r, &req) {
		return
	}
	err := s.Monitor.Store.SetServices(r.Context(), t.ID, req)
	if err == nil {
		s.record(r, u, "monitor.services_update", t.Name, audit.OutcomeOK, map[string]any{"target_id": t.ID, "services": req})
		err = s.Monitor.Reevaluate(r.Context(), t)
	}
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.listTargetServices(w, r, u)
}

// acceptServices puts everything new on the given hosts under monitoring.
func (s *Server) acceptServices(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	var req struct {
		TargetIDs      []int64 `json:"target_ids"`
		ForgetVanished bool    `json:"forget_vanished"`
	}
	if !decode(w, r, &req) {
		return
	}
	for _, id := range req.TargetIDs {
		err := s.canUseTarget(r.Context(), u, id)
		var t *monitor.Target
		if err == nil {
			t, err = s.Monitor.Store.GetTarget(r.Context(), id)
		}
		if err == nil {
			var added, removed int64
			if added, removed, err = s.Monitor.Store.AcceptServices(r.Context(), id, req.ForgetVanished); err == nil {
				s.record(r, u, "monitor.services_accept", t.Name, audit.OutcomeOK, map[string]any{"target_id": id, "monitored": added, "removed": removed})
				err = s.Monitor.Reevaluate(r.Context(), t)
			}
		}
		if err != nil {
			writeMonitorErr(w, s, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listServiceRules(w http.ResponseWriter, r *http.Request, _ *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	list, err := s.Monitor.Store.ServiceRules(r.Context())
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

// saveServiceRule serves both POST (no id in the path) and PUT.
func (s *Server) saveServiceRule(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	var req monitor.ServiceRule
	if !decode(w, r, &req) {
		return
	}
	req.ID = 0
	if r.Method == http.MethodPut {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		req.ID = id
	}
	if err := s.Monitor.Store.SaveServiceRule(r.Context(), &req); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.service_rule_save", req.Kind+" "+req.Item, audit.OutcomeOK, map[string]any{"rule": req})
	writeJSON(w, 200, req)
}

func (s *Server) deleteServiceRule(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Monitor.Store.DeleteServiceRule(r.Context(), id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.service_rule_delete", fmt.Sprint(id), audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) serviceHistory(w http.ResponseWriter, r *http.Request, u *users.User) {
	t, ok := s.visibleTarget(w, r, u)
	if !ok {
		return
	}
	q := r.URL.Query()
	since := time.Now().UTC().Add(-monitor.ParseTimeframe(q.Get("timeframe")))
	list, err := s.Monitor.Store.ServiceHistory(r.Context(), t.ID, q.Get("key"), since, 300)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) listProblems(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	list, err := s.monitorProblems(r.Context(), u)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) listThresholds(w http.ResponseWriter, r *http.Request, _ *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	list, err := s.Monitor.Store.Thresholds(r.Context())
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) updateThresholds(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	var req monitor.Threshold
	if !decode(w, r, &req) {
		return
	}
	if err := s.Monitor.Store.SetThreshold(r.Context(), req); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.thresholds_update", req.Kind, audit.OutcomeOK, map[string]any{"warn": req.Warn, "crit": req.Crit, "attempts": req.Attempts})
	w.WriteHeader(http.StatusNoContent)
}
