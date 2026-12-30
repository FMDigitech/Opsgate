package httpserver_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/monitor"
)

func TestDatabasesAndAgentUpdate(t *testing.T) {
	e := setup(t)
	admin, reader := e.login(t, adminEmail, adminPass), e.login(t, readerEmail, readerPass)
	must := func(status int, method, path string, body any, c *http.Cookie, out any) string {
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
		return string(b)
	}
	add := func(name, url string) (base, token string, id int64) {
		var target monitor.Target
		must(201, "POST", "/api/monitoring/targets", map[string]any{"name": name, "kind": "agent", "config": map[string]any{"url": url}}, admin, &target)
		base = fmt.Sprintf("/api/monitoring/targets/%d", target.ID)
		var out struct{ Command string }
		must(200, "POST", base+"/agent", nil, admin, &out)
		return base, strings.Trim(out.Command[strings.LastIndex(out.Command, " ")+1:], "'"), target.ID
	}
	report := func(token, version, extra string) (cfg agentapi.Config) {
		t.Helper()
		e.sql(t, `UPDATE monitor_targets SET last_collected_at = last_collected_at - interval '1 minute'`)
		body := strings.Replace(agentReport(50, true), "===AGENT===\n1\n", "===AGENT===\n"+version+"\n", 1) + extra
		req, _ := http.NewRequest("POST", e.ts.URL+"/api/agent/report", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" || json.Unmarshal(b, &cfg) != nil {
			t.Fatalf("report: %d %s", resp.StatusCode, b)
		}
		return cfg
	}

	base, token, id := add("db-01", "https://ops.example")
	db := map[string]any{"name": "orders", "engine": "postgres", "username": "opsgate", "password": "pg-secret"}
	must(403, "POST", base+"/databases", db, reader, nil)
	must(403, "GET", base+"/databases", nil, reader, nil)
	for _, bad := range []map[string]any{{"name": "a b", "engine": "postgres", "username": "x"}, {"name": "a", "engine": "oracle", "username": "x"},
		{"name": "a", "engine": "mysql"}, {"name": "a", "engine": "mysql", "username": "x", "host": "h/../x y"}, {"name": "a", "engine": "mysql", "username": "x", "port": 70000}} {
		must(400, "POST", base+"/databases", bad, admin, nil)
	}
	var saved monitor.Database
	must(200, "POST", base+"/databases", db, admin, &saved)
	must(409, "POST", base+"/databases", db, admin, nil)
	if saved.Port != 5432 || saved.DBName != "postgres" || !saved.PasswordSet || saved.Password != "" {
		t.Fatalf("%+v", saved)
	}
	if list := must(200, "GET", base+"/databases", nil, admin, nil); strings.Contains(list, "pg-secret") || !strings.Contains(list, `"secure":true`) {
		t.Fatal(list)
	}
	one := fmt.Sprintf("%s/databases/%d", base, saved.ID)
	moved := map[string]any{"name": "orders", "engine": "postgres", "username": "opsgate", "host": "10.9.9.9"}
	must(400, "PUT", one, moved, admin, nil) // the password must not follow to another server
	must(200, "PUT", one, map[string]any{"name": "orders", "engine": "postgres", "username": "other"}, admin, nil)

	cfg := report(token, "3", "===DATABASES===\norders\tpostgres\tup\t18.1\t95\t100\t\n")
	if len(cfg.Databases) != 1 || cfg.Databases[0].Password != "pg-secret" || cfg.Databases[0].User != "other" || cfg.Update != "" {
		t.Fatalf("%+v", cfg)
	}
	report(token, "3", "===DATABASES===\norders\tpostgres\tup\t18.1\t95\t100\t\n")
	states := func() string {
		out := ""
		var list []monitor.Service
		must(200, "GET", base+"/services", nil, reader, &list)
		for _, s := range list {
			if strings.HasPrefix(s.Kind, "db") {
				out += s.Key + "=" + s.State + " "
			}
		}
		return out
	}
	if got := states(); got != "db:orders=ok dbconn:orders=crit " {
		t.Fatal(got)
	}
	for range 2 {
		report(token, "3", "===DATABASES===\norders\tpostgres\tdown\trefused\t0\t0\t\n")
	}
	if got := states(); got != "db:orders=crit dbconn:orders=crit " {
		t.Fatal(got)
	}

	report(token, "3", "===DATABASES===\norders\tpostgres\tup\t18.1\t5\t100\t7\n")
	if got := states(); got != "db:orders=ok dbconn:orders=ok dblag:orders=ok " {
		t.Fatal(got)
	}
	var list []monitor.Service
	must(200, "GET", base+"/services", nil, admin, &list)
	for _, s := range list {
		if s.Kind == "dblag" && !s.Monitored {
			t.Fatal("replication waits for a review")
		}
	}

	// Over plain http no password leaves, not even one stored earlier.
	plain, plainToken, plainID := add("db-02", "http://10.0.0.5:8080")
	must(400, "POST", plain+"/databases", db, admin, nil)
	must(200, "POST", plain+"/databases", map[string]any{"name": "local", "engine": "mysql", "username": "x"}, admin, nil)
	e.sql(t, fmt.Sprintf(`INSERT INTO monitor_databases (target_id, name, engine, host, port, username, secret, dbname, tls)
		SELECT %d, 'old', engine, host, port, username, secret, dbname, tls FROM monitor_databases WHERE name = 'orders'`, plainID))
	if cfg := report(plainToken, "3", ""); len(cfg.Databases) != 1 || cfg.Databases[0].Name != "local" {
		t.Fatalf("%+v", cfg)
	}

	// Update: offered only with signed programs, only to agents that can do it, once.
	ask := map[string]any{"target_ids": []int64{id}}
	must(400, "POST", "/api/monitoring/agent/update", ask, admin, nil)
	for _, arch := range []string{"amd64", "arm64"} {
		if err := os.WriteFile(filepath.Join(e.agents, "opsgate-agent-linux-"+arch+".sig"), []byte("sig\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if resp, _ := e.do(t, "GET", "/api/agent/binary/amd64", nil, nil); resp.Header.Get("X-OpsGate-Signature") != "sig" {
		t.Fatal("no signature with the program")
	}
	must(403, "POST", "/api/monitoring/agent/update", ask, reader, nil)
	report(token, agentapi.Version, "")
	must(400, "POST", "/api/monitoring/agent/update", ask, admin, nil) // up to date
	report(token, "2", "")
	must(400, "POST", "/api/monitoring/agent/update", ask, admin, nil) // too old
	// No version after the first updater exists yet: the request is made by hand.
	e.sql(t, `UPDATE monitor_targets SET agent_update = TRUE WHERE id = `+strconv.FormatInt(id, 10))
	if cfg := report(token, "2", ""); cfg.Update != agentapi.Version {
		t.Fatalf("%+v", cfg)
	}
	if cfg := report(token, "2\nmodules docker\nupdate-error the signature is not valid", ""); cfg.Update != "" {
		t.Fatalf("a failed update is asked again: %+v", cfg)
	}
	if got := must(200, "GET", "/api/monitoring/targets", nil, reader, nil); !strings.Contains(got, `"agent_update_error":"the signature is not valid"`) {
		t.Fatal(got)
	}
	e.sql(t, `UPDATE monitor_targets SET agent_update = TRUE WHERE id = `+strconv.FormatInt(id, 10))
	if cfg := report(token, agentapi.Version, ""); cfg.Update != "" {
		t.Fatalf("%+v", cfg)
	}

	must(204, "DELETE", one, nil, admin, nil)
	if got := states(); got != "" {
		t.Fatal(got)
	}
}
