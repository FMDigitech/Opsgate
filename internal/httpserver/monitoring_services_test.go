package httpserver_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FMDigitech/opsgate/internal/monitor"
)

func agentReport(rootPct int, dataMounted bool) string {
	df := fmt.Sprintf("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 1000000 %d 0 0%% /\nrpool/vm 2000000 200000 0 10%% /tank\n/dev/loop3 100 100 0 100%% /snap/core/1\n", rootPct*10000)
	if dataMounted {
		df += "/dev/sdb1 1000000 100000 0 10% /data\n"
	}
	return "===AGENT===\n1\n===SYS===\nweb-01\nLinux 6.1\nDebian GNU/Linux 12\n===CPUS===\n2\n===CPU1===\ncpu 1000 0 200 8800 0\n===CPU2===\ncpu 1100 0 250 9650 0\n" +
		"===MEM===\nMemTotal: 1000 kB\nMemAvailable: 500 kB\nSwapTotal: 100 kB\nSwapFree: 75 kB\n===LOAD===\n0.50 0 0\n===UPTIME===\n100.0 1\n" +
		"===NET===\n eth0: 2000000 1 0 0 0 0 0 0 1000000 1 0 0 0 0 0 0\n veth12: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\n===DISK===\n" + df +
		"===INODES===\nFilesystem Inodes IUsed IFree IUse% Mounted on\n/dev/sda1 1000 20 980 2% /\n===DISKIO===\n8 0 sda 1 0 100 1 1 0 100 1 0 500 1\n8 1 sda1 1 0 100 1 1 0 100 1 0 500 1\n" +
		"===LINKS===\neth0 up\n===SYSTEMD===\nnginx.service loaded active running web\nuser@0.service loaded active running session\nidle.service loaded inactive dead idle\n===PORTS===\nLISTEN 0 1 0.0.0.0:443 0.0.0.0:* users:((\"nginx\",pid=1,fd=1))\nLISTEN 0 1 [::]:443 [::]:*\n"
}

// An agent reports, the services are discovered one by one, a person picks and tunes them, the alerts follow.
func TestAgentServices(t *testing.T) {
	e := setup(t)
	admin, reader := e.login(t, adminEmail, adminPass), e.login(t, readerEmail, readerPass)

	alerts := make(chan map[string]any, 20)
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var ev map[string]any
		_ = json.NewDecoder(r.Body).Decode(&ev)
		alerts <- ev
	}))
	defer hook.Close()
	expect := func(status, name string) {
		t.Helper()
		select {
		case ev := <-alerts:
			if ev["status"] != status || ev["rule_name"] != "web-01 · "+name {
				t.Fatalf("want %s %q, got %v", status, name, ev)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no alert for %s %q", status, name)
		}
	}
	quiet := func() {
		t.Helper()
		select {
		case ev := <-alerts:
			t.Fatalf("unexpected alert: %v", ev)
		case <-time.After(300 * time.Millisecond):
		}
	}
	must := func(status int, method, path string, body any, c *http.Cookie, out any) {
		t.Helper()
		resp, b := e.do(t, method, path, body, c)
		if resp.StatusCode != status {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	must(201, "POST", "/api/monitoring/channels", map[string]any{"name": "hook", "kind": "webhook", "config": map[string]any{"url": hook.URL}}, admin, nil)

	for _, bad := range []string{"https://ops.example/'; id", "ftp://ops.example", "https://u:p@ops.example"} {
		must(400, "POST", "/api/monitoring/targets", map[string]any{"name": "x", "kind": "agent", "config": map[string]any{"url": bad}}, admin, nil)
	}
	var target monitor.Target
	must(201, "POST", "/api/monitoring/targets", map[string]any{"name": "web-01", "kind": "agent", "config": map[string]any{"url": "https://ops.example/"}}, admin, &target)
	base := fmt.Sprintf("/api/monitoring/targets/%d", target.ID)

	newToken := func() string {
		var out struct{ Command string }
		must(200, "POST", base+"/agent", nil, admin, &out)
		if !strings.HasPrefix(out.Command, "curl -fsSL 'https://ops.example/api/agent/install.sh' | sudo sh -s -- 'https://ops.example' 'oga_") {
			t.Fatalf("command: %s", out.Command)
		}
		return strings.Trim(out.Command[strings.LastIndex(out.Command, " ")+1:], "'")
	}
	must(403, "POST", base+"/agent", nil, reader, nil)
	old := newToken()
	token := newToken()

	answer := `{"interval_sec":60,"modules":["systemd","ports","docker","raid","smart"]}`
	report := func(token, body string) int {
		t.Helper()
		// one minute goes by
		e.sql(t, `UPDATE monitor_targets SET last_collected_at = last_collected_at - interval '1 minute'`)
		e.sql(t, `UPDATE metric_samples SET collected_at = collected_at - interval '1 minute'`)
		req, _ := http.NewRequest("POST", e.ts.URL+"/api/agent/report", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if b, _ := io.ReadAll(resp.Body); resp.StatusCode == 200 && strings.TrimSpace(string(b)) != answer {
			t.Fatalf("answer to the agent: %q", b)
		}
		return resp.StatusCode
	}
	for _, bad := range []string{"", old, "oga_999_x", fmt.Sprintf("oga_%d_", target.ID)} {
		if got := report(bad, agentReport(50, true)); got != 401 {
			t.Fatalf("token %q: %d", bad, got)
		}
	}
	if got := report(token, "hello"); got != 400 {
		t.Fatalf("junk report: %d", got)
	}
	if got := report(token, strings.Repeat("x", 600<<10)); got != 400 {
		t.Fatalf("huge report: %d", got)
	}

	services := func() map[string]monitor.Service {
		t.Helper()
		var list []monitor.Service
		must(200, "GET", base+"/services", nil, reader, &list)
		out := map[string]monitor.Service{}
		for _, v := range list {
			out[v.Key] = v
		}
		return out
	}
	report(token, agentReport(50, true))
	report(token, agentReport(50, true))
	got := services()
	// Everything found waits for a decision, with the state it would have; only the host is watched at once.
	for key, state := range map[string]string{"host": "ok", "cpu": "ok", "load": "ok", "mem": "ok", "swap": "ok", "disk:/": "ok", "disk:/data": "ok",
		"disk:/tank": "ok", "inode:/": "ok", "io:sda": "ok", "net:eth0": "ok", "units": "ok", "unit:nginx.service": "ok", "port:443": "ok", "unit:user@0.service": "pending"} {
		if got[key].State != state || got[key].Monitored != (key == "host") || (got[key].Phase == "new") != (key != "host") {
			t.Errorf("%s: %+v", key, got[key])
		}
	}
	if len(got) != 15 {
		t.Errorf("%d services: %v", len(got), got)
	}
	if got["unit:user@0.service"].DisabledRule == nil || got["port:443"].DisabledRule != nil {
		t.Errorf("rules: %+v", got)
	}
	discovery := func(want string) {
		t.Helper()
		var list []monitor.Target
		must(200, "GET", "/api/monitoring/targets", nil, reader, &list)
		if got := fmt.Sprint(list[0].Discovery); got != want {
			t.Fatalf("discovery: %s, want %s", got, want)
		}
	}
	discovery("map[new:13 vanished:0]")
	report(token, agentReport(95, true))
	report(token, agentReport(50, true))
	quiet() // nothing accepted yet

	accept := map[string]any{"target_ids": []int64{target.ID}, "forget_vanished": true}
	must(403, "POST", "/api/monitoring/services/accept", accept, reader, nil)
	must(404, "POST", "/api/monitoring/services/accept", map[string]any{"target_ids": []int64{target.ID + 99}}, admin, nil)
	must(204, "POST", "/api/monitoring/services/accept", accept, admin, nil)
	discovery("map[new:0 vanished:0]")
	for key, v := range services() {
		if hidden := key == "unit:user@0.service"; v.Monitored == hidden || (!hidden && v.State != "ok") {
			t.Errorf("accepted: %+v", v)
		}
	}
	quiet()

	// default levels: 80 / 90
	report(token, agentReport(85, true))
	expect("firing", "Disk /")
	if v := services()["disk:/"]; v.State != "warn" || *v.Value != 85 {
		t.Fatalf("disk: %+v", v)
	}
	var dash struct {
		Monitoring struct{ Problems []monitor.Service }
	}
	must(200, "GET", "/api/dashboard", nil, reader, &dash)
	if len(dash.Monitoring.Problems) != 1 || dash.Monitoring.Problems[0].Key != "disk:/" {
		t.Fatalf("dashboard: %+v", dash)
	}

	// own levels for one disk, another left out
	must(403, "PUT", base+"/services", []any{}, reader, nil)
	must(400, "PUT", base+"/services", []any{map[string]any{"key": "disk:/", "phase": "monitored", "override": true, "warn": 95, "crit": 90}}, admin, nil)
	must(400, "PUT", base+"/services", []any{map[string]any{"key": "disk:/nowhere", "phase": "monitored"}}, admin, nil)
	must(200, "PUT", base+"/services", []any{
		map[string]any{"key": "disk:/", "phase": "monitored", "override": true, "warn": 90, "crit": 97},
		map[string]any{"key": "disk:/tank", "phase": "disabled"},
	}, admin, nil)
	expect("resolved", "Disk /")
	if v := services()["disk:/tank"]; v.Monitored || v.State != "pending" {
		t.Fatalf("disabled disk: %+v", v)
	}

	// a monitored disk disappears
	report(token, agentReport(85, false))
	expect("firing", "Disk /data")
	if v := services()["disk:/data"]; v.State != "crit" || v.Summary != "not mounted" || !v.Vanished {
		t.Fatalf("lost disk: %+v", v)
	}
	discovery("map[new:0 vanished:1]")
	report(token, agentReport(85, true))
	expect("resolved", "Disk /data")

	// removed for good: accepted as gone, then found again as new
	report(token, agentReport(85, false))
	expect("firing", "Disk /data")
	must(204, "POST", "/api/monitoring/services/accept", accept, admin, nil)
	if v, ok := services()["disk:/data"]; ok {
		t.Fatalf("still there: %+v", v)
	}
	report(token, agentReport(85, true))
	if v := services()["disk:/data"]; v.Phase != "new" {
		t.Fatalf("back again: %+v", v)
	}
	quiet()
	if v := services()["disk:/tank"]; v.Phase != "disabled" {
		t.Fatalf("the choice is lost: %+v", v)
	}

	// rules for all hosts: levels by name, own levels win; a disabled service is out at once, and back when the rule goes
	const rules = "/api/monitoring/service-rules"
	must(403, "POST", rules, map[string]any{"action": "disable", "kind": "disk"}, reader, nil)
	for _, bad := range []map[string]any{{"action": "x", "kind": "disk"}, {"action": "disable", "kind": "nope"}, {"action": "levels", "kind": "disk", "warn": 9, "crit": 1}} {
		must(400, "POST", rules, bad, admin, nil)
	}
	must(200, "POST", rules, map[string]any{"action": "levels", "kind": "disk", "item": "/*", "host": "WEB-*", "warn": 5, "crit": 99}, admin, nil)
	if v := services(); *v["disk:/data"].Warn != 5 || v["disk:/data"].LevelRule == nil || *v["disk:/"].Warn != 90 || v["disk:/"].LevelRule != nil {
		t.Fatalf("levels: %+v %+v", v["disk:/data"], v["disk:/"])
	}
	var rule monitor.ServiceRule
	must(200, "POST", rules, map[string]any{"action": "disable", "kind": "unit", "item": "nginx*"}, admin, &rule)
	if v := services()["unit:nginx.service"]; v.Monitored || v.DisabledRule == nil || *v.DisabledRule != rule.ID {
		t.Fatalf("rule: %+v", v)
	}
	path := fmt.Sprintf("%s/%d", rules, rule.ID)
	must(200, "PUT", path, map[string]any{"action": "disable", "kind": "unit", "item": "nginx_*", "host": "*"}, admin, nil) // _ is no wildcard
	if v := services()["unit:nginx.service"]; !v.Monitored {
		t.Fatalf("rule changed: %+v", v)
	}
	must(204, "DELETE", path, nil, admin, nil)
	must(404, "DELETE", path, nil, admin, nil)
	quiet()

	// defaults of a kind
	must(400, "PUT", "/api/monitoring/thresholds", map[string]any{"kind": "nope", "warn": 1, "crit": 2, "attempts": 1}, admin, nil)
	must(400, "PUT", "/api/monitoring/thresholds", map[string]any{"kind": "mem", "warn": 1, "crit": 2, "attempts": 0}, admin, nil)
	must(204, "PUT", "/api/monitoring/thresholds", map[string]any{"kind": "mem", "warn": 40, "crit": nil, "attempts": 2}, admin, nil)
	report(token, agentReport(85, true))
	quiet() // first attempt of two
	if v := services()["mem"]; v.State != "warn" {
		t.Fatalf("above the level but shown as %+v", v)
	}
	report(token, agentReport(85, true))
	expect("firing", "Memory")

	var points []monitor.ServicePoint
	must(200, "GET", base+"/services/history?key=disk:/&timeframe=1h", nil, reader, &points)
	if len(points) < 5 || points[len(points)-1].Value == nil || *points[len(points)-1].Value != 85 {
		t.Fatalf("history: %+v", points)
	}
	must(400, "POST", base+"/poll", nil, admin, nil)
	must(400, "PUT", base, map[string]any{"name": "web-01", "kind": "snmp", "address": "10.0.0.1"}, admin, nil)

	// A module switched off reaches the agent with its next answer; its services pause without a word, then come back.
	must(400, "PUT", base, map[string]any{"name": "web-01", "kind": "agent", "config": map[string]any{"url": "https://ops.example", "modules": []string{"shell"}}}, admin, nil)
	must(200, "PUT", base, map[string]any{"name": "web-01", "kind": "agent", "config": map[string]any{"url": "https://ops.example", "modules": []string{"systemd"}}}, admin, nil)
	answer = `{"interval_sec":60,"modules":["systemd"]}`
	agentGet := func(token string) (int, string) {
		req, _ := http.NewRequest("GET", e.ts.URL+"/api/agent/config", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	if code, body := agentGet(token); code != 200 || body != answer {
		t.Fatalf("configuration: %d %s", code, body)
	}
	if code, _ := agentGet(old); code != 401 {
		t.Fatalf("configuration with an old token: %d", code)
	}
	full := strings.Replace(agentReport(85, true), "===AGENT===\n1\n", "===AGENT===\n2\nmodules systemd ports\n", 1)
	noPorts := strings.Replace(full[:strings.Index(full, "===PORTS===")], "systemd ports", "systemd", 1)
	for range 3 {
		report(token, noPorts)
	}
	quiet()
	if v := services()["port:443"]; !v.Monitored || v.Vanished || v.State != "pending" || !strings.Contains(v.Summary, "module") {
		t.Fatalf("paused port: %+v", v)
	}
	report(token, full)
	report(token, full)
	quiet()
	if v := services()["port:443"]; v.State != "ok" {
		t.Fatalf("port is back: %+v", v)
	}

	// The program goes to the known architectures only.
	for arch, want := range map[string]int{"amd64": 200, "arm64": 404, "..%2fx": 404} {
		if resp, b := e.do(t, "GET", "/api/agent/binary/"+arch, nil, nil); resp.StatusCode != want || (want == 200 && string(b) != "program") {
			t.Fatalf("%s: %d %s", arch, resp.StatusCode, b)
		}
	}

	// The installer is public, holds no token and is valid shell.
	resp, script := e.do(t, "GET", "/api/agent/install.sh", nil, nil)
	if resp.StatusCode != 200 || strings.Contains(string(script), "@@") {
		t.Fatalf("installer: %d", resp.StatusCode)
	}
	cmd := exec.Command("sh", "-n")
	cmd.Stdin = strings.NewReader(string(script))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("installer syntax: %v %s", err, out)
	}
}

// A rule on all hosts keeps a count and a state for each: a healthy host neither resolves nor delays the alert of another.
func TestRuleOnAllHosts(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	alerts := make(chan string, 20)
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var ev struct {
			Status string `json:"status"`
			Target string `json:"target_name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&ev)
		alerts <- ev.Status + " " + ev.Target
	}))
	defer hook.Close()
	must := func(status int, method, path string, body, out any) {
		t.Helper()
		resp, b := e.do(t, method, path, body, admin)
		if resp.StatusCode != status {
			t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	must(201, "POST", "/api/monitoring/channels", map[string]any{"name": "hook", "kind": "webhook", "config": map[string]any{"url": hook.URL}}, nil)
	tokens := map[string]string{}
	for _, name := range []string{"bad", "good"} {
		var target monitor.Target
		must(201, "POST", "/api/monitoring/targets", map[string]any{"name": name, "kind": "agent", "config": map[string]any{"url": "https://ops.example"}}, &target)
		var out struct{ Command string }
		must(200, "POST", fmt.Sprintf("/api/monitoring/targets/%d/agent", target.ID), nil, &out)
		tokens[name] = strings.Trim(out.Command[strings.LastIndex(out.Command, " ")+1:], "'")
	}
	rule := map[string]any{"name": "disk", "metric": "disk_pct", "operator": "gte", "threshold": 85, "consecutive": 2, "severity": "critical"}
	var saved monitor.AlertRule
	must(201, "POST", "/api/monitoring/rules", rule, &saved)
	// The alerts of a rule go out before the agent gets its answer.
	round := func(badPct, goodPct int, want ...string) {
		t.Helper()
		e.sql(t, `UPDATE monitor_targets SET last_collected_at = last_collected_at - interval '1 minute'`)
		e.sql(t, `UPDATE metric_samples SET collected_at = collected_at - interval '1 minute'`)
		for name, pct := range map[string]int{"bad": badPct, "good": goodPct} {
			req, _ := http.NewRequest("POST", e.ts.URL+"/api/agent/report", strings.NewReader(agentReport(pct, true)))
			req.Header.Set("Authorization", "Bearer "+tokens[name])
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("report: %d", resp.StatusCode)
			}
		}
		got := []string{}
		for len(alerts) > 0 {
			got = append(got, <-alerts)
		}
		slices.Sort(got)
		if !slices.Equal(got, append([]string{}, want...)) {
			t.Fatalf("alerts: %v, want %v", got, want)
		}
	}
	firing := func(want ...string) {
		t.Helper()
		var rules []monitor.AlertRule
		must(200, "GET", "/api/monitoring/rules", nil, &rules)
		got := []string{}
		for _, f := range rules[0].Firing {
			got = append(got, f.Name)
		}
		if !slices.Equal(got, append([]string{}, want...)) || (rules[0].State == "firing") != (len(want) > 0) {
			t.Fatalf("firing: %+v, want %v", rules[0], want)
		}
	}
	round(95, 50)
	round(95, 50, "firing bad")
	round(95, 50)
	firing("bad")
	round(95, 95)
	round(95, 95, "firing good")
	firing("bad", "good")
	round(50, 95, "resolved bad")
	firing("good")

	// same subject: the state stays; another one: it starts afresh
	path := fmt.Sprintf("/api/monitoring/rules/%d", saved.ID)
	rule["threshold"] = 90
	must(200, "PUT", path, rule, nil)
	firing("good")
	rule["metric"] = "mem_pct"
	must(200, "PUT", path, rule, nil)
	firing()
}
