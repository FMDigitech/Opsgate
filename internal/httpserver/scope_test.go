package httpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
)

// world is a host with something of every kind attached to it; every name starts with the same word, so that a leak
// shows up as that word in an answer.
type world struct{ folder, host, target, check, job, run int64 }

func (e *env) id(t *testing.T, sql string, args ...any) (id int64) {
	t.Helper()
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&id); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return
}

func (e *env) sql(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (e *env) addWorld(t *testing.T, admin *http.Cookie, word string, parent *int64) (w world) {
	t.Helper()
	w.folder = e.id(t, `INSERT INTO host_folders (name, parent_id) VALUES ($1, $2) RETURNING id`, word+"-folder", parent)
	_, b := e.do(t, "POST", "/api/credentials", map[string]string{"name": word + "-cred", "kind": "password", "secret": sshxtest.Password}, admin)
	var c struct{ ID int64 }
	json.Unmarshal(b, &c)
	w.host = e.addHost(t, admin, word+"-host", "trusted", c.ID, sshxtest.Start(t))
	group := e.id(t, `INSERT INTO groups (name) VALUES ($1) RETURNING id`, word+"-group")
	e.sql(t, `UPDATE hosts SET folder_id = $2, group_id = $3 WHERE id = $1`, w.host, w.folder, group)
	tag := e.id(t, `INSERT INTO tags (name, color) VALUES ($1, '#112233') RETURNING id`, word+"-tag")
	e.sql(t, `INSERT INTO host_tags (host_id, tag_id) VALUES ($1, $2)`, w.host, tag)
	w.target = e.id(t, `INSERT INTO monitor_targets (name, kind, host_id, last_status) VALUES ($1, 'agent', $2, 'error') RETURNING id`, word+"-target", w.host)
	w.check = e.id(t, `INSERT INTO service_checks (name, kind, target_id, last_status) VALUES ($1, 'tcp', $2, 'down') RETURNING id`, word+"-check", w.target)
	rule := e.id(t, `INSERT INTO alert_rules (name, check_id, metric) VALUES ($1, $2, 'service_down') RETURNING id`, word+"-rule", w.check)
	e.sql(t, `INSERT INTO alert_rule_states (rule_id, check_id, state, breach_count, last_fired_at) VALUES ($1, $2, 'firing', 1, now())`, rule, w.check)
	e.sql(t, `INSERT INTO alert_events (rule_id, rule_name, check_id, metric, severity, status, message) VALUES ($1, $2, $3, 'service_down', 'warning', 'firing', 'x')`, rule, word+"-rule", w.check)
	bt := e.id(t, `INSERT INTO backup_targets (name, kind, config) VALUES ($1, 'local', '{"path":"x"}') RETURNING id`, word+"-store")
	w.job = e.id(t, `INSERT INTO backup_jobs (name, host_id, source_kind, target_id, last_backup_status) VALUES ($1, $2, 'directory', $3, 'failed') RETURNING id`, word+"-job", w.host, bt)
	w.run = e.id(t, `INSERT INTO backup_runs (job_id, trigger, status, error) VALUES ($1, 'manual', 'failed', $2) RETURNING id`, w.job, word+"-error")
	e.sql(t, `INSERT INTO backup_verifications (job_id, run_id, trigger, status) VALUES ($1, $2, 'manual', 'failed')`, w.job, w.run)
	e.sql(t, `INSERT INTO command_runs (batch_id, host_id, command, status, started_at, duration_ms) VALUES ('b', $1, $2, 'failed', now(), 1)`, w.host, word+"-command")
	return w
}

// limit gives a local account the limits a directory group would give; nil = no limit.
func (e *env) limit(t *testing.T, email, role string, folders []int64, sections []string) {
	t.Helper()
	e.sql(t, `UPDATE users SET role = $2, folder_ids = $3, sections = $4 WHERE email = $1`, email, role, folders, sections)
}

var allSections = []string{"hosts", "monitoring", "containers", "kubernetes", "proxmox", "backups", "audit", "ai", "credentials"}

func TestFolderLimitHoldsOnEveryRouteAndTool(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	parent := e.id(t, `INSERT INTO host_folders (name) VALUES ('top') RETURNING id`)
	mine, theirs := e.addWorld(t, admin, "mine", &parent), e.addWorld(t, admin, "theirs", nil)
	// hosts in no folder, and checks or alerts tied to nothing, belong to nobody
	loose := e.addWorld(t, admin, "theirsloose", nil)
	e.sql(t, `UPDATE hosts SET folder_id = NULL WHERE id = $1`, loose.host)
	e.sql(t, `INSERT INTO service_checks (name, kind) VALUES ('theirs-url', 'http')`)
	e.sql(t, `INSERT INTO alert_channels (name, kind) VALUES ('theirs-channel', 'webhook')`)
	e.limit(t, readerEmail, "operator", []int64{parent}, allSections) // the folder above: what is below is included
	me := e.login(t, readerEmail, readerPass)

	// every GET route, asked with the ids of the other host: nothing of it may come back
	src, _ := os.ReadFile("server.go")
	tried, seen := 0, map[string]string{}
	for _, m := range regexp.MustCompile(`"GET (/api/[^"]*)", s\.(authed|operator)\(`).FindAllStringSubmatch(string(src), -1) {
		path, id := m[1], theirs.host
		switch {
		case strings.Contains(path, "monitoring/"):
			id = theirs.target
		case strings.Contains(path, "backups/"):
			id = theirs.run
		}
		url := strings.NewReplacer("{id}", fmt.Sprint(id), "{name}", "web", "{vmid}", "100", "{upid}", "x").Replace(path)
		if strings.Contains(path, "/files") {
			url += "?path=/"
		}
		r, b := e.do(t, "GET", url, nil, me)
		if strings.Contains(string(b), "theirs") {
			t.Errorf("GET %s leaks: %d %.300s", url, r.StatusCode, b)
		}
		if strings.Contains(path, "{id}") && r.StatusCode == 200 && !strings.HasSuffix(path, "/logs") {
			t.Errorf("GET %s answered 200: %.200s", url, b)
		}
		tried, seen[path] = tried+1, string(b)
	}
	if tried < 35 {
		t.Fatalf("only %d routes tried", tried)
	}
	for _, p := range []string{"/api/hosts", "/api/folders", "/api/groups", "/api/tags", "/api/credentials", "/api/containers", "/api/backups/targets", "/api/backups/jobs",
		"/api/backups/runs", "/api/backups/verifications", "/api/monitoring/overview", "/api/monitoring/targets", "/api/monitoring/checks", "/api/monitoring/rules", "/api/monitoring/events", "/api/dashboard", "/api/dashboard/fleet"} {
		if !strings.Contains(seen[p], "mine") {
			t.Errorf("GET %s does not show the own host: %.300s", p, seen[p])
		}
	}
	if !strings.Contains(seen["/api/dashboard"], `"total":1`) {
		t.Errorf("dashboard counts the hosts of others: %.300s", seen["/api/dashboard"])
	}
	if r, b := e.do(t, "GET", fmt.Sprintf("/api/hosts/%d/runs", mine.host), nil, me); r.StatusCode != 200 || !strings.Contains(string(b), "mine-command") {
		t.Errorf("own runs: %d %s", r.StatusCode, b)
	}

	// what changes something, on the other host: refused as if it did not exist
	for _, c := range []struct{ method, path string }{
		{"PUT", fmt.Sprintf("/api/hosts/%d/files/upload?path=/tmp/opsgate-x", theirs.host)},
		{"POST", fmt.Sprintf("/api/hosts/%d/files/mkdir", theirs.host)},
		{"POST", fmt.Sprintf("/api/hosts/%d/files/rename", theirs.host)},
		{"POST", fmt.Sprintf("/api/hosts/%d/files/delete", theirs.host)},
		{"POST", fmt.Sprintf("/api/backups/jobs/%d/run", theirs.job)},
		{"POST", fmt.Sprintf("/api/backups/jobs/%d/verify", theirs.job)},
		{"POST", fmt.Sprintf("/api/backups/runs/%d/verify", theirs.run)},
		{"POST", fmt.Sprintf("/api/monitoring/targets/%d/poll", theirs.target)},
		{"POST", fmt.Sprintf("/api/monitoring/checks/%d/run", theirs.check)},
	} {
		if r, b := e.do(t, c.method, c.path, map[string]string{"path": "/tmp/opsgate-x", "to": "/tmp/opsgate-y"}, me); r.StatusCode != 404 {
			t.Errorf("%s %s: %d %s", c.method, c.path, r.StatusCode, b)
		}
	}
	if _, v := e.exec(t, me, []int64{mine.host, theirs.host, loose.host}, "echo hello"); len(v.Results) != 3 || v.Results[0].Status != "ok" ||
		v.Results[1].Error != "host not found" || v.Results[2].Error != "host not found" {
		t.Errorf("exec: %+v", v)
	}
	if _, b := e.do(t, "POST", fmt.Sprintf("/api/hosts/%d/containers/web/start", theirs.host), nil, me); !strings.Contains(string(b), "host not found") {
		t.Errorf("container action: %s", b)
	}

	// the same through a token
	tok := e.newToken(t, admin, "limited", "privileged")
	e.sql(t, `UPDATE api_tokens SET user_id = (SELECT id FROM users WHERE email = $1)`, readerEmail)
	for _, tool := range []string{"list_hosts", "host_stats", "run_command", "get_logs", "list_dir", "read_file", "list_containers", "container_logs", "list_backup_jobs", "list_backups",
		"get_backup_verifications", "run_backup", "verify_backup", "fleet_overview", "metric_history", "recent_errors", "list_services", "list_alerts", "audit_recent", "list_pending_approvals"} {
		for _, args := range []map[string]any{{}, {"host": "theirs-host", "job": "theirs-job", "target": "theirs-target", "command": "echo hello", "path": "/", "container": "web"}, {"run_id": theirs.run}} {
			out, _ := e.tool(t, tok, tool, args)
			// a refusal, and the own audit entry about it, quote the name that was asked for
			if out = regexp.MustCompile(`\\?"theirs-(host|target|job)\\?"`).ReplaceAllString(out, ""); strings.Contains(out, "theirs") {
				t.Errorf("tool %s %v leaks: %.300s", tool, args, out)
			}
		}
	}

	// an approval asked on a host that then leaves the folder does not run any more
	e.sql(t, `INSERT INTO approvals (user_id, via, host_id, command, class, timeout_seconds) SELECT id, 'ui', $2, 'echo approved', 'read', 30 FROM users WHERE email = $1`, readerEmail, mine.host)
	ap := e.id(t, `SELECT max(id) FROM approvals`)
	e.sql(t, `UPDATE hosts SET folder_id = $2 WHERE id = $1`, mine.host, theirs.folder)
	if _, b := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", ap), map[string]string{}, admin); !strings.Contains(string(b), "host not found") {
		t.Errorf("approved after the host left the folder: %s", b)
	}
	// a deleted folder leaves nothing, not everything
	e.sql(t, `UPDATE host_folders SET parent_id = NULL`)
	e.sql(t, `DELETE FROM host_folders WHERE id = $1`, parent)
	if _, b := e.do(t, "GET", "/api/hosts", nil, me); strings.TrimSpace(string(b)) != "[]" {
		t.Errorf("hosts after the folder was deleted: %s", b)
	}
}

func TestSectionLimitHoldsOnRoutesAndTools(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	e.addWorld(t, admin, "mine", nil)
	me := e.login(t, readerEmail, readerPass)
	paths := map[string]string{"/api/hosts": "hosts", "/api/folders": "hosts", "/api/monitoring/overview": "monitoring", "/api/containers": "containers", "/api/k8s/clusters": "kubernetes",
		"/api/pve/servers": "proxmox", "/api/backups/jobs": "backups", "/api/audit": "audit", "/api/ai/settings": "ai", "/api/chat/sessions": "ai", "/api/credentials": "credentials"}
	for _, only := range append(allSections, "") {
		sections := []string{}
		if only != "" {
			sections = append(sections, only)
		}
		e.limit(t, readerEmail, "operator", nil, sections)
		for path, section := range paths {
			want := 403
			if section == only {
				want = 200
			}
			if r, b := e.do(t, "GET", path, nil, me); r.StatusCode != want {
				t.Errorf("sections %v, GET %s: %d %.200s", sections, path, r.StatusCode, b)
			}
		}
		_, b := e.do(t, "GET", "/api/dashboard", nil, me)
		var d struct {
			Hosts, Backups, Monitoring map[string]any
			Audit                      []any `json:"recent_audit"`
		}
		json.Unmarshal(b, &d)
		if (d.Hosts["total"] != 0.0) != (only == "hosts") || (d.Backups["jobs_total"] != 0.0) != (only == "backups") ||
			(d.Monitoring["targets_total"] != 0.0) != (only == "monitoring") || (len(d.Audit) > 0) != (only == "audit") {
			t.Errorf("sections %v, dashboard: %s", sections, b)
		}
		if _, b := e.do(t, "GET", "/api/dashboard/fleet", nil, me); strings.Contains(string(b), "mine") != (only == "hosts" || only == "monitoring") {
			t.Errorf("sections %v, fleet: %s", sections, b)
		}
	}
	if !hasAudit(e.auditEntries(t), "access.denied", "denied", readerEmail) {
		t.Error("a refused section is not in the audit log")
	}

	tok := e.newToken(t, admin, "limited", "privileged")
	e.sql(t, `UPDATE api_tokens SET user_id = (SELECT id FROM users WHERE email = $1)`, readerEmail)
	e.limit(t, readerEmail, "readonly", nil, []string{"monitoring"})
	_, out := e.rpc(t, tok, "tools/list", nil)
	if list := rpcJSON(out); !strings.Contains(list, "fleet_overview") || strings.Contains(list, `"run_command"`) || strings.Contains(list, `"pve_overview"`) {
		t.Errorf("tools/list: %s", list)
	}
	if text, bad := e.tool(t, tok, "list_hosts", nil); !bad || strings.Contains(text, "mine") {
		t.Errorf("list_hosts without the section: %s", text)
	}
	if text, _ := e.tool(t, tok, "recent_errors", nil); strings.Contains(text, "mine-command") || strings.Contains(text, "mine-error") || !strings.Contains(text, "mine-target") {
		t.Errorf("recent_errors shows other sections: %s", text)
	}
}
