package httpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
)

type hostView struct {
	ID      int64   `json:"id"`
	Name    string  `json:"name"`
	HostKey *string `json:"host_key"`
}

type execView struct {
	Class   string `json:"class"`
	Results []struct {
		HostName string `json:"host_name"`
		Status   string `json:"status"`
		ExitCode *int   `json:"exit_code"`
		Stdout   string `json:"stdout"`
		Error    string `json:"error"`
	} `json:"results"`
}

// addHost crea un host che punta a un server SSH di test e restituisce il suo id.
func (e *env) addHost(t *testing.T, admin *http.Cookie, name, profile string, credID int64, srv *sshxtest.Server) int64 {
	t.Helper()
	host, port, _ := net.SplitHostPort(srv.Addr)
	p, _ := strconv.Atoi(port)
	resp, body := e.do(t, "POST", "/api/hosts", map[string]any{
		"name": name, "address": host, "port": p, "username": "ops", "credential_id": credID, "profile": profile,
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("add host %s: %d %s", name, resp.StatusCode, body)
	}
	var h hostView
	json.Unmarshal(body, &h)
	return h.ID
}

func (e *env) addPasswordCredential(t *testing.T, admin *http.Cookie) int64 {
	t.Helper()
	resp, body := e.do(t, "POST", "/api/credentials", map[string]string{"name": "ssh-pw", "kind": "password", "secret": sshxtest.Password}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("add credential: %d %s", resp.StatusCode, body)
	}
	var c struct{ ID int64 }
	json.Unmarshal(body, &c)
	return c.ID
}

func (e *env) exec(t *testing.T, c *http.Cookie, hostIDs []int64, cmd string) (int, execView) {
	t.Helper()
	resp, body := e.do(t, "POST", "/api/exec", map[string]any{"host_ids": hostIDs, "command": cmd}, c)
	var v execView
	json.Unmarshal(body, &v)
	return resp.StatusCode, v
}

// "Fatto quando" di M1: aggiungi un host, esegui un comando su tre host insieme, vedi tutto nell'audit.
func TestRunCommandOnThreeHostsInParallel(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	cred := e.addPasswordCredential(t, admin)

	// gruppo e tag colorato
	if resp, _ := e.do(t, "POST", "/api/groups", map[string]string{"name": "prod"}, admin); resp.StatusCode != 201 {
		t.Fatalf("group: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/tags", map[string]string{"name": "db", "color": "red"}, admin); resp.StatusCode != 400 {
		t.Errorf("invalid tag color accepted: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/tags", map[string]string{"name": "db", "color": "#ef4444"}, admin); resp.StatusCode != 201 {
		t.Fatalf("tag: %d", resp.StatusCode)
	}

	var ids []int64
	var servers []*sshxtest.Server
	for i := 1; i <= 3; i++ {
		srv := sshxtest.Start(t)
		servers = append(servers, srv)
		ids = append(ids, e.addHost(t, admin, fmt.Sprintf("srv%d", i), "trusted", cred, srv))
	}

	// test di raggiungibilità: fissa l'impronta (TOFU)
	resp, body := e.do(t, "POST", fmt.Sprintf("/api/hosts/%d/test", ids[0]), nil, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("host test: %d %s", resp.StatusCode, body)
	}
	_, body = e.do(t, "GET", "/api/hosts", nil, admin)
	var hosts []hostView
	json.Unmarshal(body, &hosts)
	if len(hosts) != 3 || hosts[0].HostKey == nil || *hosts[0].HostKey != servers[0].Fingerprint {
		t.Fatalf("host key not pinned on first use: %s", body)
	}

	// comando "slow" (400ms per host): in parallelo ci mette ~400ms, in serie ~1200ms
	start := time.Now()
	status, v := e.exec(t, admin, ids, "slow uptime")
	elapsed := time.Since(start)
	if status != 200 || len(v.Results) != 3 {
		t.Fatalf("exec: %d %+v", status, v)
	}
	for _, r := range v.Results {
		if r.Status != "ok" || r.ExitCode == nil || *r.ExitCode != 0 || r.Stdout != "ran:slow uptime\n" {
			t.Errorf("host %s: %+v", r.HostName, r)
		}
	}
	if elapsed > 1000*time.Millisecond {
		t.Errorf("hosts were not contacted in parallel: %v", elapsed)
	}

	// tutto nell'audit e nel log per host
	entries := e.auditEntries(t)
	n := 0
	for _, a := range entries {
		if a.Action == "command.exec" && a.Outcome == "ok" && a.Actor == adminEmail {
			n++
		}
	}
	if n != 3 {
		t.Errorf("want 3 command.exec entries in audit, got %d", n)
	}
	for _, action := range []string{"host.create", "host.test", "host.hostkey_trusted", "group.create", "tag.create"} {
		if !hasAudit(entries, action, "ok", adminEmail) {
			t.Errorf("%s not audited", action)
		}
	}
	_, body = e.do(t, "GET", fmt.Sprintf("/api/hosts/%d/runs", ids[1]), nil, admin)
	if !strings.Contains(string(body), "ran:slow uptime") || !strings.Contains(string(body), adminEmail) {
		t.Errorf("run log for host: %s", body)
	}

	// un host irraggiungibile non blocca gli altri
	e.pool.Exec(context.Background(), `UPDATE hosts SET port = 1 WHERE id = $1`, ids[2])
	_, v = e.exec(t, admin, ids, "uptime")
	ok, failed := 0, 0
	for _, r := range v.Results {
		if r.Status == "ok" {
			ok++
		} else if r.Status == "error" {
			failed++
		}
	}
	if ok != 2 || failed != 1 {
		t.Errorf("want 2 ok + 1 error, got %+v", v.Results)
	}
}

func TestPolicyBlocksDangerousCommands(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	cred := e.addPasswordCredential(t, admin)
	trusted := e.addHost(t, admin, "trusted1", "trusted", cred, sshxtest.Start(t))
	restricted := e.addHost(t, admin, "restricted1", "restricted", cred, sshxtest.Start(t))

	status := func(hostID int64, cmd string) string {
		_, v := e.exec(t, admin, []int64{hostID}, cmd)
		if len(v.Results) != 1 {
			t.Fatalf("no result for %q", cmd)
		}
		return v.Results[0].Status
	}
	cases := []struct {
		host int64
		cmd  string
		want string
	}{
		{restricted, "ls -la", "ok"},
		{restricted, "touch /tmp/x", "ok"},       // admin manual UI runs immediately even on restricted hosts
		{trusted, "touch /tmp/x", "ok"},          // admin manual UI runs immediately
		{trusted, "sudo systemctl stop x", "ok"}, // admin manual UI skips approval queue
		{trusted, "rm -rf /tmp/x", "ok"},         // admin manual UI skips approval queue
		{trusted, "ls\x00rm", "denied"},          // NUL byte is always forbidden
	}
	for _, c := range cases {
		if got := status(c.host, c.cmd); got != c.want {
			t.Errorf("%q: got %s, want %s", c.cmd, got, c.want)
		}
	}
	if !hasAudit(e.auditEntries(t), "command.exec", "denied", adminEmail) {
		t.Error("denied command not audited")
	}

	// il ruolo sola lettura non esegue comandi
	if code, _ := e.exec(t, reader, []int64{trusted}, "ls"); code != 403 {
		t.Errorf("readonly exec: %d", code)
	}
	// validazione
	if resp, _ := e.do(t, "POST", "/api/exec", map[string]any{"host_ids": []int64{}, "command": "ls"}, admin); resp.StatusCode != 400 {
		t.Errorf("empty host list: %d", resp.StatusCode)
	}
	// terminale web solo su host trusted
	if resp, _ := e.do(t, "GET", fmt.Sprintf("/api/hosts/%d/terminal", restricted), nil, admin); resp.StatusCode != 403 {
		t.Errorf("terminal on restricted host: %d", resp.StatusCode)
	}
}

func TestHostKeyChangeIsRejectedUntilReset(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	cred := e.addPasswordCredential(t, admin)
	id := e.addHost(t, admin, "h", "trusted", cred, sshxtest.Start(t))
	test := func() string {
		_, body := e.do(t, "POST", fmt.Sprintf("/api/hosts/%d/test", id), nil, admin)
		return string(body)
	}
	if !strings.Contains(test(), `"ok":true`) {
		t.Fatal("first connection failed")
	}
	// l'host presenta una chiave diversa (reinstallato o MITM)
	e.pool.Exec(context.Background(), `UPDATE hosts SET host_key = 'SHA256:bogus' WHERE id = $1`, id)
	if out := test(); !strings.Contains(out, `"ok":false`) || !strings.Contains(out, "host key changed") {
		t.Fatalf("changed key accepted: %s", out)
	}
	if _, v := e.exec(t, admin, []int64{id}, "uptime"); v.Results[0].Status != "error" {
		t.Errorf("exec on changed key: %+v", v.Results[0])
	}
	// l'admin riconosce la reinstallazione e azzera l'impronta
	if resp, _ := e.do(t, "POST", fmt.Sprintf("/api/hosts/%d/reset-hostkey", id), nil, admin); resp.StatusCode != 204 {
		t.Fatalf("reset: %d", resp.StatusCode)
	}
	if !strings.Contains(test(), `"ok":true`) {
		t.Error("connection after reset failed")
	}
	if !hasAudit(e.auditEntries(t), "host.reset_hostkey", "ok", adminEmail) {
		t.Error("reset not audited")
	}
}

func TestCredentialInUseCannotBeDeleted(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	cred := e.addPasswordCredential(t, admin)
	e.addHost(t, admin, "h", "restricted", cred, sshxtest.Start(t))
	if resp, _ := e.do(t, "DELETE", fmt.Sprintf("/api/credentials/%d", cred), nil, admin); resp.StatusCode != 409 {
		t.Errorf("delete credential in use: %d", resp.StatusCode)
	}
	// validazione dell'host
	bad := map[string]any{"name": "x", "address": "bad host!", "port": 22, "username": "ops", "credential_id": cred, "profile": "trusted"}
	if resp, _ := e.do(t, "POST", "/api/hosts", bad, admin); resp.StatusCode != 400 {
		t.Errorf("bad address accepted: %d", resp.StatusCode)
	}
	bad["address"], bad["profile"] = "ok.example", "root"
	if resp, _ := e.do(t, "POST", "/api/hosts", bad, admin); resp.StatusCode != 400 {
		t.Errorf("bad profile accepted: %d", resp.StatusCode)
	}
}

// Un host si crea con utente e password digitati al momento, senza credenziale preesistente.
func TestHostWithInlinePasswordCreatesCredential(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	h := map[string]any{"name": "nas", "address": "10.0.0.5", "port": 22, "username": "ops", "password": "s3cret-pw", "profile": "restricted"}
	resp, body := e.do(t, "POST", "/api/hosts", h, admin)
	if resp.StatusCode != 201 || strings.Contains(string(body), "s3cret-pw") || strings.Contains(string(body), `"credential_id":0`) {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	_, creds := e.do(t, "GET", "/api/credentials", nil, admin)
	if !strings.Contains(string(creds), `"nas password"`) || strings.Contains(string(creds), "s3cret-pw") {
		t.Errorf("credentials: %s", creds)
	}
	// gruppo inesistente: il salvataggio dell'host fallisce e non resta nessuna credenziale in più
	h["name"], h["group_id"] = "other", 99999
	if resp, _ := e.do(t, "POST", "/api/hosts", h, admin); resp.StatusCode != 400 {
		t.Errorf("bad group: %d", resp.StatusCode)
	}
	_, after := e.do(t, "GET", "/api/credentials", nil, admin)
	if strings.Count(string(after), `"kind"`) != 1 {
		t.Errorf("orphan credential left: %s", after)
	}
}

func TestHostInheritsUsernameFromCredential(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)

	resp, body := e.do(t, "POST", "/api/credentials", map[string]string{
		"name": "prod-cred", "kind": "password", "username": "ubuntu", "secret": "s3cret-pw",
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create credential: %d %s", resp.StatusCode, body)
	}
	var cred struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	_ = json.Unmarshal(body, &cred)
	if cred.Username != "ubuntu" {
		t.Fatalf("expected username ubuntu, got %q", cred.Username)
	}

	// Host omits username -> inherited automatically from saved credential
	resp, body = e.do(t, "POST", "/api/hosts", map[string]any{
		"name": "app-01", "address": "10.0.0.20", "port": 22, "credential_id": cred.ID, "profile": "restricted",
	}, admin)
	if resp.StatusCode != 201 || !strings.Contains(string(body), `"username":"ubuntu"`) {
		t.Fatalf("create host inheriting username: %d %s", resp.StatusCode, body)
	}
}
