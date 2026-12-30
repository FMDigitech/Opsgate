package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) requireMonitor(w http.ResponseWriter) bool {
	if s.Monitor == nil {
		writeErr(w, 503, "monitoring service not configured")
		return false
	}
	return true
}

func writeMonitorErr(w http.ResponseWriter, s *Server, err error) {
	switch {
	case errors.Is(err, monitor.ErrNotFound):
		writeErr(w, 404, "not found")
	case errors.Is(err, monitor.ErrNameTaken):
		writeErr(w, 409, "name already in use")
	case errors.Is(err, monitor.ErrInvalid):
		writeErr(w, 400, err.Error())
	default:
		s.Log.Error("monitor handler", "error", err)
		writeErr(w, 500, "internal error")
	}
}

// --- Overview ---

func (s *Server) monitoringOverview(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	ov, err := s.buildFleetOverview(r.Context(), u)
	if err != nil {
		s.Log.Error("monitoring overview", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, ov)
}

func (s *Server) buildFleetOverview(ctx context.Context, u *users.User) (map[string]any, error) {
	targets, err := s.monitorTargets(ctx, u)
	if err != nil {
		return nil, err
	}
	checks, err := s.monitorChecks(ctx, u)
	if err != nil {
		return nil, err
	}
	rules, err := s.alertRules(ctx, u)
	if err != nil {
		return nil, err
	}
	events, err := s.alertEvents(ctx, u, "", 20)
	if err != nil {
		return nil, err
	}
	problems, err := s.monitorProblems(ctx, u)
	if err != nil {
		return nil, err
	}

	var targetsOK, targetsErr, checksUp, checksDown, firing int
	for _, t := range targets {
		if t.LastStatus == "ok" {
			targetsOK++
		} else if t.LastStatus == "error" {
			targetsErr++
		}
	}
	for _, c := range checks {
		if c.LastStatus == "up" {
			checksUp++
		} else if c.LastStatus == "down" {
			checksDown++
		}
	}
	for _, rl := range rules {
		if rl.Enabled {
			firing += len(rl.Firing)
		}
	}

	return map[string]any{
		"summary": map[string]int{
			"targets_total": len(targets),
			"targets_ok":    targetsOK,
			"targets_error": targetsErr,
			"checks_total":  len(checks),
			"checks_up":     checksUp,
			"checks_down":   checksDown,
			"rules_total":   len(rules),
			"alerts_firing": firing + len(problems),
		},
		"problems":      problems,
		"targets":       targets,
		"checks":        checks,
		"rules":         rules,
		"recent_events": events,
	}, nil
}

// --- Targets ---

func (s *Server) listMonitorTargets(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	list, err := s.monitorTargets(r.Context(), u)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createMonitorTarget(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	var req monitor.TargetInput
	if !decode(w, r, &req) {
		return
	}
	cfgJSON, enabled, err := monitor.ValidateTarget(&req, false)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	t, err := s.Monitor.Store.CreateTarget(r.Context(), req, cfgJSON, enabled, u.ID)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.target_create", t.Name, audit.OutcomeOK, map[string]any{"target_id": t.ID, "kind": t.Kind})
	writeJSON(w, 201, t)
}

func (s *Server) updateMonitorTarget(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req monitor.TargetInput
	if !decode(w, r, &req) {
		return
	}
	cfgJSON, enabled, err := monitor.ValidateTarget(&req, true)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	cur, err := s.Monitor.Store.GetTarget(r.Context(), id)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	if cur.Kind != req.Kind && (cur.Kind == monitor.KindAgent || req.Kind == monitor.KindAgent) {
		writeErr(w, 400, "a target cannot switch to or from the agent: add a new one")
		return
	}
	t, err := s.Monitor.Store.UpdateTarget(r.Context(), id, req, cfgJSON, enabled)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.target_update", t.Name, audit.OutcomeOK, map[string]any{"target_id": t.ID, "kind": t.Kind})
	writeJSON(w, 200, t)
}

func (s *Server) deleteMonitorTarget(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Monitor.Store.DeleteTarget(r.Context(), id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.target_delete", strconv.FormatInt(id, 10), audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) pollMonitorTarget(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.canUseTarget(r.Context(), u, id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	t, snap, err := s.Monitor.PollTarget(ctx, id)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	outcome := audit.OutcomeOK
	if !snap.Reachable {
		outcome = audit.OutcomeError
	}
	s.record(r, u, "monitor.poll", t.Name, outcome, map[string]any{"target_id": t.ID, "kind": t.Kind, "reachable": snap.Reachable})
	writeJSON(w, 200, t)
}

func (s *Server) monitorTargetMetrics(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.canUseTarget(r.Context(), u, id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	if _, err := s.Monitor.Store.GetTarget(r.Context(), id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	dur := monitor.ParseTimeframe(r.URL.Query().Get("timeframe"))
	list, err := s.Monitor.Store.ListSamples(r.Context(), id, time.Now().UTC().Add(-dur), 500)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

// --- Service checks ---

func (s *Server) listServiceChecks(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	list, err := s.monitorChecks(r.Context(), u)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createServiceCheck(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	var req monitor.ServiceCheckInput
	if !decode(w, r, &req) {
		return
	}
	cfgJSON, enabled, err := monitor.ValidateServiceCheck(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	chk, err := s.Monitor.Store.CreateCheck(r.Context(), req, cfgJSON, enabled, u.ID)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.check_create", chk.Name, audit.OutcomeOK, map[string]any{"check_id": chk.ID, "kind": chk.Kind})
	writeJSON(w, 201, chk)
}

func (s *Server) updateServiceCheck(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req monitor.ServiceCheckInput
	if !decode(w, r, &req) {
		return
	}
	cfgJSON, enabled, err := monitor.ValidateServiceCheck(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	chk, err := s.Monitor.Store.UpdateCheck(r.Context(), id, req, cfgJSON, enabled)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.check_update", chk.Name, audit.OutcomeOK, map[string]any{"check_id": chk.ID, "kind": chk.Kind})
	writeJSON(w, 200, chk)
}

func (s *Server) deleteServiceCheck(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Monitor.Store.DeleteCheck(r.Context(), id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.check_delete", strconv.FormatInt(id, 10), audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runServiceCheck(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.canUseCheck(r.Context(), u, id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	chk, err := s.Monitor.RunCheck(ctx, id)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	outcome := audit.OutcomeOK
	if chk.LastStatus != "up" {
		outcome = audit.OutcomeError
	}
	s.record(r, u, "monitor.check_run", chk.Name, outcome, map[string]any{"check_id": chk.ID, "status": chk.LastStatus, "latency_ms": chk.LastLatencyMs})
	writeJSON(w, 200, chk)
}

// --- Alert channels ---

func (s *Server) listAlertChannels(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	if u.FolderLimited() { // where alerts are sent concerns the whole fleet
		writeJSON(w, 200, []monitor.AlertChannel{})
		return
	}
	list, err := s.Monitor.Store.ListChannels(r.Context())
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	if u.Role != users.RoleAdmin {
		for i := range list {
			switch list[i].Kind {
			case monitor.ChannelWebhook:
				var cfg monitor.WebhookChannelConfig
				if json.Unmarshal(list[i].Config, &cfg) == nil {
					if pu, err := url.Parse(cfg.URL); err == nil && pu.Host != "" {
						cfg.URL = pu.Scheme + "://" + pu.Host + "/***"
					}
					if len(cfg.Headers) > 0 {
						redacted := make(map[string]string, len(cfg.Headers))
						for k := range cfg.Headers {
							redacted[k] = "***"
						}
						cfg.Headers = redacted
					}
					if b, err := json.Marshal(cfg); err == nil {
						list[i].Config = b
					}
				}
			case monitor.ChannelSlack, monitor.ChannelDiscord, monitor.ChannelNtfy:
				var m map[string]any
				if json.Unmarshal(list[i].Config, &m) == nil {
					if rawURL, ok := m["url"].(string); ok {
						if pu, err := url.Parse(rawURL); err == nil && pu.Host != "" {
							m["url"] = pu.Scheme + "://" + pu.Host + "/***"
						}
					}
					if b, err := json.Marshal(m); err == nil {
						list[i].Config = b
					}
				}
			}
		}
	}
	writeJSON(w, 200, list)
}

func (s *Server) createAlertChannel(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	var req monitor.AlertChannelInput
	if !decode(w, r, &req) {
		return
	}
	cfgJSON, enabled, err := monitor.ValidateChannel(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ch, err := s.Monitor.Store.CreateChannel(r.Context(), req, cfgJSON, enabled, u.ID)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.channel_create", ch.Name, audit.OutcomeOK, map[string]any{"channel_id": ch.ID, "kind": ch.Kind})
	writeJSON(w, 201, ch)
}

func (s *Server) updateAlertChannel(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req monitor.AlertChannelInput
	if !decode(w, r, &req) {
		return
	}
	cfgJSON, enabled, err := monitor.ValidateChannel(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ch, err := s.Monitor.Store.UpdateChannel(r.Context(), id, req, cfgJSON, enabled)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.channel_update", ch.Name, audit.OutcomeOK, map[string]any{"channel_id": ch.ID, "kind": ch.Kind})
	writeJSON(w, 200, ch)
}

func (s *Server) deleteAlertChannel(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Monitor.Store.DeleteChannel(r.Context(), id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.channel_delete", strconv.FormatInt(id, 10), audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testAlertChannel(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.Monitor.TestChannel(ctx, id); err != nil {
		if errors.Is(err, monitor.ErrNotFound) {
			writeErr(w, 404, "not found")
			return
		}
		s.record(r, u, "monitor.channel_test", strconv.FormatInt(id, 10), audit.OutcomeError, map[string]any{"error": err.Error()})
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.record(r, u, "monitor.channel_test", strconv.FormatInt(id, 10), audit.OutcomeOK, nil)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- Alert rules & events ---

func (s *Server) listAlertRules(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	list, err := s.alertRules(r.Context(), u)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createAlertRule(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	var req monitor.AlertRuleInput
	if !decode(w, r, &req) {
		return
	}
	enabled, err := monitor.ValidateRule(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rl, err := s.Monitor.Store.CreateRule(r.Context(), req, enabled, u.ID)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.rule_create", rl.Name, audit.OutcomeOK, map[string]any{"rule_id": rl.ID, "metric": rl.Metric})
	writeJSON(w, 201, rl)
}

func (s *Server) updateAlertRule(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req monitor.AlertRuleInput
	if !decode(w, r, &req) {
		return
	}
	enabled, err := monitor.ValidateRule(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rl, err := s.Monitor.Store.UpdateRule(r.Context(), id, req, enabled)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.rule_update", rl.Name, audit.OutcomeOK, map[string]any{"rule_id": rl.ID, "metric": rl.Metric})
	writeJSON(w, 200, rl)
}

func (s *Server) deleteAlertRule(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Monitor.Store.DeleteRule(r.Context(), id); err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	s.record(r, u, "monitor.rule_delete", strconv.FormatInt(id, 10), audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listAlertEvents(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireMonitor(w) {
		return
	}
	status := r.URL.Query().Get("status")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.alertEvents(r.Context(), u, status, limit)
	if err != nil {
		writeMonitorErr(w, s, err)
		return
	}
	writeJSON(w, 200, list)
}

// --- MCP helpers ---

func (s *Server) resolveMonitorTarget(ctx context.Context, u *users.User, ref string) (*monitor.Target, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("target name or id is required")
	}
	targets, err := s.monitorTargets(ctx, u)
	if err != nil {
		return nil, err
	}
	for i := range targets {
		t := &targets[i]
		if strings.EqualFold(t.Name, ref) || strconv.FormatInt(t.ID, 10) == ref ||
			(t.HostName != "" && strings.EqualFold(t.HostName, ref)) {
			return t, nil
		}
	}
	return nil, fmt.Errorf("unknown monitoring target %q (use fleet_overview)", ref)
}

func (s *Server) mcpMonitorTool(ctx context.Context, u *users.User, name, targetRef, timeframe, status string, limit int) (any, error) {
	if s.Monitor == nil {
		return nil, errors.New("monitoring service not configured")
	}
	switch name {
	case "fleet_overview":
		ov, err := s.buildFleetOverview(ctx, u)
		if err != nil {
			return nil, err
		}
		hosts, _ := s.hostsFor(ctx, u)
		ov["hosts_count"] = len(hosts)
		if s.Backups != nil && u.CanUse("backups") {
			jobs, _ := s.backupJobs(ctx, u)
			ov["backup_jobs_count"] = len(jobs)
		}
		return ov, nil

	case "metric_history":
		t, err := s.resolveMonitorTarget(ctx, u, targetRef)
		if err != nil {
			return nil, err
		}
		dur := monitor.ParseTimeframe(timeframe)
		samples, err := s.Monitor.Store.ListSamples(ctx, t.ID, time.Now().UTC().Add(-dur), 200)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"target":    t.Name,
			"kind":      t.Kind,
			"timeframe": timeframe,
			"samples":   samples,
		}, nil

	case "recent_errors":
		out := map[string]any{}
		events, _ := s.alertEvents(ctx, u, "firing", limit)
		out["firing_alerts"] = events

		targets, _ := s.monitorTargets(ctx, u)
		var badTargets []monitor.Target
		for _, t := range targets {
			if t.LastStatus == "error" {
				badTargets = append(badTargets, t)
			}
		}
		out["unreachable_targets"] = badTargets
		out["problem_services"], _ = s.monitorProblems(ctx, u)

		checks, _ := s.monitorChecks(ctx, u)
		var badChecks []monitor.ServiceCheck
		for _, c := range checks {
			if c.LastStatus == "down" {
				badChecks = append(badChecks, c)
			}
		}
		out["down_checks"] = badChecks

		if s.Runs != nil {
			failedRuns, _ := s.failedRunsFor(ctx, u, limit)
			out["failed_commands"] = failedRuns
		}
		if s.Backups != nil && u.CanUse("backups") {
			runs, _ := s.backupRuns(ctx, u, 0, limit)
			var failedBackups []any
			for _, br := range runs {
				if br.Status == "failed" {
					failedBackups = append(failedBackups, br)
				}
			}
			out["failed_backups"] = failedBackups
		}
		return out, nil

	case "list_services":
		checks, err := s.monitorChecks(ctx, u)
		if err != nil {
			return nil, err
		}
		res := map[string]any{"checks": checks}
		if strings.TrimSpace(targetRef) != "" {
			t, err := s.resolveMonitorTarget(ctx, u, targetRef)
			if err != nil {
				return nil, err
			}
			res["target"] = t.Name
			if t.LastSnapshot != nil {
				res["systemd_units"] = t.LastSnapshot.SystemdUnits
				res["listening_ports"] = t.LastSnapshot.ListeningPorts
			}
		} else {
			targets, _ := s.monitorTargets(ctx, u)
			var summaries []map[string]any
			for _, t := range targets {
				if t.LastSnapshot != nil && (len(t.LastSnapshot.SystemdUnits) > 0 || len(t.LastSnapshot.ListeningPorts) > 0) {
					var failedUnits []monitor.SystemdUnit
					for _, unit := range t.LastSnapshot.SystemdUnits {
						if unit.Active == "failed" {
							failedUnits = append(failedUnits, unit)
						}
					}
					summaries = append(summaries, map[string]any{
						"target":          t.Name,
						"systemd_total":   len(t.LastSnapshot.SystemdUnits),
						"systemd_failed":  failedUnits,
						"listening_ports": t.LastSnapshot.ListeningPorts,
					})
				}
			}
			res["hosts"] = summaries
		}
		return res, nil

	case "list_alerts":
		rules, err := s.alertRules(ctx, u)
		if err != nil {
			return nil, err
		}
		events, err := s.alertEvents(ctx, u, status, limit)
		if err != nil {
			return nil, err
		}
		return map[string]any{"rules": rules, "events": events}, nil
	}
	return nil, fmt.Errorf("unknown monitoring tool %q", name)
}
