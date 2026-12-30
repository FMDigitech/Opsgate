package httpserver_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
)

func TestFleetMap(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	_, b := e.do(t, "POST", "/api/credentials", map[string]string{"name": "cred", "kind": "password", "secret": sshxtest.Password}, admin)
	var c struct{ ID int64 }
	json.Unmarshal(b, &c)
	addr := sshxtest.Start(t)
	target := func(name, status, containers string) int64 {
		host := e.addHost(t, admin, name, "trusted", c.ID, addr)
		return e.id(t, `INSERT INTO monitor_targets (name, kind, host_id, last_status, last_snapshot) VALUES ($1, 'agent', $2, $3, $4::jsonb) RETURNING id`,
			name, host, status, `{"collected_at":"2026-01-01T00:00:00Z","reachable":true,"containers":[`+containers+`]}`)
	}
	target("busy", "ok", `{"name":"a","state":"running","status":"Up"},{"name":"b","state":"running","status":"Up (unhealthy)"},{"name":"c","state":"exited"}`)
	target("lost", "error", `{"name":"a","state":"running"}`)
	full := target("full", "ok", "")
	e.sql(t, `INSERT INTO monitor_services (target_id, key, kind, name, phase, state, changed_at) VALUES ($1, 'fs:/', 'disk', 'Disk', 'monitored', 'warn', now())`, full)
	e.sql(t, `INSERT INTO monitor_services (target_id, key, kind, name, phase, state, changed_at) VALUES ($1, 'port:1', 'port', 'Port', 'new', 'crit', now())`, full)
	checked := target("checked", "ok", "")
	e.sql(t, `INSERT INTO service_checks (name, kind, target_id, last_status) VALUES ('site', 'http', $1, 'down')`, checked)
	e.addHost(t, admin, "plain", "trusted", c.ID, addr)
	e.sql(t, `INSERT INTO monitor_targets (name, kind, last_status) VALUES ('uninstalled', 'agent', ''), ('switch', 'snmp', 'ok')`)

	f := newFakePVE(t)
	resp, b := e.do(t, "POST", "/api/pve/servers", map[string]any{"name": "lab", "url": f.URL, "monitor_token": pveMonitorTok}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("server: %d %s", resp.StatusCode, b)
	}

	read := func() string {
		t.Helper()
		_, b := e.do(t, "GET", "/api/dashboard/fleet", nil, admin)
		var list []struct {
			Kind, Name, State, Detail string
			Items                     struct{ OK, Warn, Crit, Off int }
		}
		if err := json.Unmarshal(b, &list); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		var out []string
		for _, n := range list {
			out = append(out, fmt.Sprintf("%s %s %s %q %v", n.Kind, n.Name, n.State, n.Detail, n.Items))
		}
		return strings.Join(out, "\n")
	}
	want := `host busy warn "1 container failing" {1 0 1 1}
host checked crit "site is down" {0 0 0 0}
host full warn "1 warning" {0 0 0 0}
host lost crit "not reachable" {0 0 0 1}
host plain unknown "" {0 0 0 0}
host switch ok "" {0 0 0 0}
proxmox lab ok "" {1 0 0 1}`
	if got := read(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	before := len(e.auditEntries(t))
	f.Close() // the last answer is kept, so the server is not asked again by every open page
	if got := read(); got != want {
		t.Errorf("second read:\n%s", got)
	}
	if after := len(e.auditEntries(t)); after != before {
		t.Errorf("the map wrote %d audit entries", after-before)
	}
}
