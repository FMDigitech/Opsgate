package httpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
	"github.com/FMDigitech/opsgate/internal/tokens"
)

type toolRun struct {
	Class   string `json:"class"`
	Results []struct {
		Status     string `json:"status"`
		Stdout     string `json:"stdout"`
		Error      string `json:"error"`
		ApprovalID int64  `json:"approval_id"`
	} `json:"results"`
}

func (e *env) newToken(t *testing.T, admin *http.Cookie, name, level string) string {
	t.Helper()
	resp, body := e.do(t, "POST", "/api/tokens", map[string]string{"name": name, "level": level}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create token: %d %s", resp.StatusCode, body)
	}
	var v struct{ Token string }
	json.Unmarshal(body, &v)
	if !strings.HasPrefix(v.Token, "ogt_") {
		t.Fatalf("unexpected token format: %q", v.Token)
	}
	return v.Token
}

// rpc invia una richiesta JSON-RPC al server MCP e restituisce lo status HTTP e il corpo.
func (e *env) rpc(t *testing.T, token, method string, params any) (int, map[string]any) {
	t.Helper()
	hdr := []string{}
	if token != "" {
		hdr = append(hdr, "Authorization", "Bearer "+token)
	}
	resp, body := e.do(t, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}, nil, hdr...)
	var out map[string]any
	json.Unmarshal(body, &out)
	return resp.StatusCode, out
}

// tool chiama uno strumento e restituisce il testo del risultato e il flag isError.
func (e *env) tool(t *testing.T, token, name string, args map[string]any) (string, bool) {
	t.Helper()
	status, out := e.rpc(t, token, "tools/call", map[string]any{"name": name, "arguments": args})
	if status != 200 {
		t.Fatalf("tools/call %s: HTTP %d", name, status)
	}
	res, _ := out["result"].(map[string]any)
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("tools/call %s: no content: %v", name, out)
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	isErr, _ := res["isError"].(bool)
	return text, isErr
}

func (e *env) toolRun(t *testing.T, token, host, cmd string) (toolRun, string) {
	t.Helper()
	text, isErr := e.tool(t, token, "run_command", map[string]any{"host": host, "command": cmd})
	var v toolRun
	if isErr {
		return v, text
	}
	if err := json.Unmarshal([]byte(text), &v); err != nil || len(v.Results) != 1 {
		t.Fatalf("run_command %q: %s", cmd, text)
	}
	return v, ""
}

// "Fatto quando" di M2: da Claude lanci un comando di lettura subito, e un comando con sudo
// resta in attesa finché lo approvi.
func TestMCPReadRunsNowSudoWaitsForApproval(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	cred := e.addPasswordCredential(t, admin)
	e.addHost(t, admin, "web1", "trusted", cred, sshxtest.Start(t))

	// i token li gestisce solo l'admin
	if resp, _ := e.do(t, "POST", "/api/tokens", map[string]string{"name": "x", "level": "read"}, reader); resp.StatusCode != 403 {
		t.Errorf("readonly create token: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/tokens", map[string]string{"name": "x", "level": "root"}, admin); resp.StatusCode != 400 {
		t.Errorf("bad level accepted: %d", resp.StatusCode)
	}
	token := e.newToken(t, admin, "claude", tokens.LevelPrivileged)
	_, list := e.do(t, "GET", "/api/tokens", nil, admin)
	if strings.Contains(string(list), token) || strings.Contains(string(list), "token_hash") {
		t.Errorf("token list leaks the secret: %s", list)
	}

	// senza token valido non si entra
	if status, _ := e.rpc(t, "", "tools/list", nil); status != 401 {
		t.Errorf("no token: %d", status)
	}
	if status, _ := e.rpc(t, "ogt_wrong", "tools/list", nil); status != 401 {
		t.Errorf("bad token: %d", status)
	}
	if resp, _ := e.do(t, "GET", "/mcp", nil, nil); resp.StatusCode != 405 {
		t.Errorf("GET /mcp: %d", resp.StatusCode)
	}

	// protocollo
	_, out := e.rpc(t, token, "initialize", map[string]any{"protocolVersion": "2025-03-26"})
	if res, _ := out["result"].(map[string]any); res["protocolVersion"] != "2025-03-26" {
		t.Errorf("initialize: %v", out)
	}
	_, out = e.rpc(t, token, "tools/list", nil)
	if b, _ := json.Marshal(out); !strings.Contains(string(b), `"run_command"`) || !strings.Contains(string(b), `"get_job"`) {
		t.Errorf("tools/list: %s", b)
	}
	if resp, _ := e.do(t, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, nil, "Authorization", "Bearer "+token); resp.StatusCode != 202 {
		t.Errorf("notification: %d", resp.StatusCode)
	}

	if text, _ := e.tool(t, token, "list_hosts", nil); !strings.Contains(text, `"web1"`) {
		t.Errorf("list_hosts: %s", text)
	}

	// read and routine sudo run immediately on trusted hosts
	v, _ := e.toolRun(t, token, "web1", "uptime")
	if v.Results[0].Status != "ok" || v.Results[0].Stdout != "ran:uptime\n" {
		t.Fatalf("read command: %+v", v.Results[0])
	}
	v, _ = e.toolRun(t, token, "web1", "sudo systemctl restart nginx")
	if v.Results[0].Status != "ok" || v.Results[0].Stdout != "ran:sudo systemctl restart nginx\n" {
		t.Fatalf("routine sudo on trusted host: %+v", v.Results[0])
	}

	// destructive/sensitive sudo command: waits in approval queue even on trusted hosts
	v, _ = e.toolRun(t, token, "web1", "sudo rm -rf /tmp/stale")
	pending := v.Results[0]
	if pending.Status != "pending_approval" || pending.ApprovalID == 0 || pending.Stdout != "" {
		t.Fatalf("destructive sudo command was not queued: %+v", pending)
	}
	jobArgs := map[string]any{"job_id": pending.ApprovalID}
	if text, _ := e.tool(t, token, "get_job", jobArgs); !strings.Contains(text, `"status":"pending"`) {
		t.Errorf("get_job before approval: %s", text)
	}
	if text, _ := e.tool(t, token, "list_pending_approvals", nil); !strings.Contains(text, "sudo rm -rf /tmp/stale") {
		t.Errorf("list_pending_approvals: %s", text)
	}
	if !hasAudit(e.auditEntries(t), "approval.request", "pending", adminEmail) {
		t.Error("approval request not audited")
	}

	// il token non può approvare: serve una sessione umana
	approveURL := fmt.Sprintf("/api/approvals/%d/approve", pending.ApprovalID)
	if resp, _ := e.do(t, "POST", approveURL, map[string]string{}, nil, "Authorization", "Bearer "+token); resp.StatusCode != 401 {
		t.Errorf("approve with token: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", approveURL, map[string]string{}, reader); resp.StatusCode != 403 {
		t.Errorf("approve as readonly: %d", resp.StatusCode)
	}

	// la persona approva e digita la password sudo
	resp, body := e.do(t, "POST", approveURL, map[string]string{"password": "s3cret-sudo-pw"}, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"status":"ok"`) || !strings.Contains(string(body), "sudo -k -S -p '' rm -rf /tmp/stale") {
		t.Fatalf("approve: %d %s", resp.StatusCode, body)
	}
	text, _ := e.tool(t, token, "get_job", jobArgs)
	if !strings.Contains(text, `"status":"executed"`) || !strings.Contains(text, `"stdout"`) {
		t.Errorf("get_job after approval: %s", text)
	}
	if resp, _ := e.do(t, "POST", approveURL, map[string]string{}, admin); resp.StatusCode != 409 {
		t.Errorf("second approval: %d", resp.StatusCode)
	}

	// la password non finisce da nessuna parte: né audit, né log dei comandi, né coda
	for _, q := range []string{
		`SELECT count(*) FROM audit_log WHERE detail::text LIKE '%s3cret%'`,
		`SELECT count(*) FROM command_runs WHERE command || stdout || stderr LIKE '%s3cret%'`,
		`SELECT count(*) FROM approvals WHERE command || coalesce(result::text, '') LIKE '%s3cret%'`,
	} {
		var n int
		e.pool.QueryRow(context.Background(), q).Scan(&n)
		if n != 0 {
			t.Errorf("sudo password leaked (%s)", q)
		}
	}
	entries := e.auditEntries(t)
	if !hasAudit(entries, "approval.approve", "ok", adminEmail) || !hasAudit(entries, "mcp.list_hosts", "ok", adminEmail) {
		t.Errorf("approval or MCP call not audited: %+v", entries)
	}
	for _, a := range entries {
		if a.Action == "command.exec" && a.Detail["approval_id"] != nil {
			if a.Detail["approved_by"] != adminEmail || a.Detail["via"] != "mcp:claude" {
				t.Errorf("approved exec detail: %+v", a.Detail)
			}
			return
		}
	}
	t.Error("approved command.exec not found in audit")
}

func TestMCPLevelsDenyAndExpiry(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	cred := e.addPasswordCredential(t, admin)
	e.addHost(t, admin, "trusted1", "trusted", cred, sshxtest.Start(t))
	e.addHost(t, admin, "restricted1", "restricted", cred, sshxtest.Start(t))

	readTok := e.newToken(t, admin, "reader", tokens.LevelRead)
	execTok := e.newToken(t, admin, "worker", tokens.LevelExec)
	privTok := e.newToken(t, admin, "root", tokens.LevelPrivileged)

	status := func(tok, host, cmd string) string {
		v, errText := e.toolRun(t, tok, host, cmd)
		if errText != "" {
			t.Fatalf("%s %q: %s", host, cmd, errText)
		}
		return v.Results[0].Status
	}
	cases := []struct{ tok, host, cmd, want string }{
		{readTok, "trusted1", "uptime", "ok"},
		{readTok, "trusted1", "touch /tmp/x", "denied"},                       // token level too low
		{execTok, "trusted1", "touch /tmp/x", "ok"},                           // exec on trusted: immediate
		{execTok, "restricted1", "touch /tmp/x", "pending_approval"},          // restricted host: approval
		{execTok, "trusted1", "sudo systemctl stop x", "denied"},              // root needs privileged level
		{privTok, "trusted1", "sudo systemctl stop x", "ok"},                  // routine sudo on trusted: immediate
		{privTok, "restricted1", "sudo systemctl stop x", "pending_approval"}, // restricted host: approval
		{privTok, "trusted1", "rm -rf /tmp/x", "pending_approval"},            // destructive: queued for approval
		{privTok, "trusted1", "sudo -i", "pending_approval"},                  // sensitive root shell: approval
		{privTok, "trusted1", "cat /etc/shadow", "pending_approval"},          // sensitive path: approval
		{privTok, "trusted1", "ls\x00rm", "denied"},                           // NUL byte: forbidden
	}
	for _, c := range cases {
		if got := status(c.tok, c.host, c.cmd); got != c.want {
			t.Errorf("%q on %s: got %s, want %s", c.cmd, c.host, got, c.want)
		}
	}

	// dry run
	text, _ := e.tool(t, readTok, "check_command", map[string]any{"command": "sudo reboot-now"})
	if !strings.Contains(text, `"class":"root"`) || !strings.Contains(text, `"allowed_for_this_token":false`) {
		t.Errorf("check_command: %s", text)
	}
	// host sconosciuto
	if _, errText := e.toolRun(t, readTok, "nope", "uptime"); !strings.Contains(errText, "unknown host") {
		t.Errorf("unknown host: %q", errText)
	}

	// rifiuto: la richiesta in coda si può negare e poi non più approvare
	v, _ := e.toolRun(t, execTok, "restricted1", "touch /tmp/y")
	id := v.Results[0].ApprovalID
	if resp, _ := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/deny", id), nil, admin); resp.StatusCode != 204 {
		t.Fatalf("deny: %d", resp.StatusCode)
	}
	if text, _ := e.tool(t, execTok, "get_job", map[string]any{"job_id": id}); !strings.Contains(text, `"status":"denied"`) {
		t.Errorf("get_job after deny: %s", text)
	}
	if resp, _ := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", id), map[string]string{}, admin); resp.StatusCode != 409 {
		t.Errorf("approve after deny: %d", resp.StatusCode)
	}
	if !hasAudit(e.auditEntries(t), "approval.deny", "ok", adminEmail) {
		t.Error("deny not audited")
	}

	// una password si accetta solo per comandi sudo
	v, _ = e.toolRun(t, execTok, "restricted1", "touch /tmp/z")
	id = v.Results[0].ApprovalID
	if resp, _ := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", id), map[string]string{"password": "pw"}, admin); resp.StatusCode != 400 {
		t.Errorf("password for non-sudo command: %d", resp.StatusCode)
	}

	// scadenza
	e.pool.Exec(context.Background(), `UPDATE approvals SET created_at = now() - interval '2 hours' WHERE id = $1`, id)
	if resp, _ := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", id), map[string]string{}, admin); resp.StatusCode != 409 {
		t.Errorf("approve expired: %d", resp.StatusCode)
	}
	if text, _ := e.tool(t, execTok, "get_job", map[string]any{"job_id": id}); !strings.Contains(text, `"status":"expired"`) {
		t.Errorf("get_job expired: %s", text)
	}

	// revoca: il token smette di funzionare
	_, body := e.do(t, "GET", "/api/tokens", nil, admin)
	var list []struct {
		ID   int64
		Name string
	}
	json.Unmarshal(body, &list)
	for _, tk := range list {
		if tk.Name == "worker" {
			if resp, _ := e.do(t, "DELETE", fmt.Sprintf("/api/tokens/%d", tk.ID), nil, admin); resp.StatusCode != 204 {
				t.Fatalf("revoke: %d", resp.StatusCode)
			}
		}
	}
	if status, _ := e.rpc(t, execTok, "tools/list", nil); status != 401 {
		t.Errorf("revoked token still works: %d", status)
	}
	if !hasAudit(e.auditEntries(t), "token.revoke", "ok", adminEmail) {
		t.Error("revoke not audited")
	}
}

// Un utente sola lettura non esegue nulla neanche con un token di livello alto.
func TestMCPTokenOfReadonlyUserIsCapped(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	cred := e.addPasswordCredential(t, admin)
	e.addHost(t, admin, "trusted1", "trusted", cred, sshxtest.Start(t))

	var readerID int64
	e.pool.QueryRow(context.Background(), `SELECT id FROM users WHERE email = $1`, readerEmail).Scan(&readerID)
	plain, _, err := tokens.NewStore(e.pool).Create(context.Background(), readerID, "sneaky", tokens.LevelPrivileged)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := e.toolRun(t, plain, "trusted1", "touch /tmp/x")
	if v.Results[0].Status != "denied" {
		t.Errorf("readonly user's token ran a write command: %+v", v.Results[0])
	}
}
