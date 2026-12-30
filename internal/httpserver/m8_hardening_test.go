package httpserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/httpserver"
	"github.com/FMDigitech/opsgate/internal/tokens"
	"github.com/FMDigitech/opsgate/internal/users"
)

func TestM8HardeningControls(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)

	// 1. Health endpoint includes version, and security headers are present.
	resp, body := e.do(t, "GET", "/api/health", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), httpserver.Version) {
		t.Fatalf("health: %d %s", resp.StatusCode, body)
	}
	if resp.Header.Get("Permissions-Policy") == "" || resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers: %+v", resp.Header)
	}

	// 2. Trailing JSON garbage is rejected by decode().
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/groups", strings.NewReader(`{"name":"g1"}{"extra":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(admin)
	rTrailing, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rTrailing.Body.Close()
	if rTrailing.StatusCode != 400 {
		t.Fatalf("trailing JSON accepted: %d", rTrailing.StatusCode)
	}

	// 3. Cross-site Sec-Fetch-Site without Origin is rejected on mutating API calls.
	req, _ = http.NewRequest("POST", e.ts.URL+"/api/groups", strings.NewReader(`{"name":"csrf-test"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(admin)
	rCSRF, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rCSRF.Body.Close()
	if rCSRF.StatusCode != 403 {
		t.Fatalf("cross-site Sec-Fetch-Site accepted: %d", rCSRF.StatusCode)
	}

	// 4. Logout immediately invalidates the old session cookie server-side (token_version).
	admin2 := e.login(t, adminEmail, adminPass)
	if resp, _ := e.do(t, "POST", "/api/auth/logout", nil, admin2); resp.StatusCode != 204 {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "GET", "/api/auth/me", nil, admin2); resp.StatusCode != 401 {
		t.Fatalf("old session cookie accepted after logout: %d", resp.StatusCode)
	}
	admin = e.login(t, adminEmail, adminPass)

	// 5. Password reset immediately invalidates existing sessions of that user.
	opEmail, opPass := "op-hardening@example.com", "operator-pass-123"
	resp, body = e.do(t, "POST", "/api/users", map[string]any{"email": opEmail, "password": opPass, "role": "operator"}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create operator: %d %s", resp.StatusCode, body)
	}
	var opUser users.User
	json.Unmarshal(body, &opUser)
	opCookie := e.login(t, opEmail, opPass)
	if resp, _ := e.do(t, "POST", "/api/users/"+strconv.FormatInt(opUser.ID, 10)+"/password", map[string]any{"password": "new-operator-pass-456"}, admin); resp.StatusCode != 204 {
		t.Fatalf("reset password: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "GET", "/api/auth/me", nil, opCookie); resp.StatusCode != 401 {
		t.Fatalf("old operator session accepted after password reset: %d", resp.StatusCode)
	}
	opCookie = e.login(t, opEmail, "new-operator-pass-456")

	// 6. Webhook URL path/query & custom auth headers are redacted for non-admin users.
	resp, body = e.do(t, "POST", "/api/monitoring/channels", map[string]any{
		"name": "secret-hook",
		"kind": "webhook",
		"config": map[string]any{
			"url":     "https://hooks.example.com/services/T000/B000/SUPERSECRET",
			"headers": map[string]string{"Authorization": "Bearer secret-webhook-token"},
		},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create webhook channel: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/monitoring/channels", nil, reader)
	if resp.StatusCode != 200 {
		t.Fatalf("list channels as reader: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "SUPERSECRET") || strings.Contains(string(body), "secret-webhook-token") {
		t.Fatalf("webhook secrets leaked to readonly user: %s", body)
	}

	// 7. Compound/redirected sudo commands cannot be approved with a sudo password.
	resp, body = e.do(t, "POST", "/api/credentials", map[string]any{"name": "h-cred", "kind": "password", "secret": "pw"}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create cred: %d %s", resp.StatusCode, body)
	}
	var credOut struct {
		ID int64 `json:"id"`
	}
	json.Unmarshal(body, &credOut)
	resp, body = e.do(t, "POST", "/api/hosts", map[string]any{
		"name": "h-node", "address": "127.0.0.1", "port": 22, "username": "ops", "profile": "restricted", "credential_id": credOut.ID,
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create host: %d %s", resp.StatusCode, body)
	}
	var hostOut struct {
		ID int64 `json:"id"`
	}
	json.Unmarshal(body, &hostOut)
	hostID := hostOut.ID

	// Queue a compound sudo command as admin via MCP on a restricted host.
	adminPrivTok := e.newToken(t, admin, "hardening-priv", "privileged")
	mcpRun, errTxt := e.toolRun(t, adminPrivTok, strconv.FormatInt(hostID, 10), "sudo -n true; cat")
	if errTxt != "" || len(mcpRun.Results) != 1 || mcpRun.Results[0].Status != "pending_approval" {
		t.Fatalf("expected pending approval via MCP: err=%q %+v", errTxt, mcpRun)
	}
	compoundID := mcpRun.Results[0].ApprovalID
	var execOut struct {
		Results []struct {
			Status     string `json:"status"`
			ApprovalID int64  `json:"approval_id"`
		} `json:"results"`
	}
	if resp, _ := e.do(t, "POST", "/api/approvals/"+strconv.FormatInt(compoundID, 10)+"/approve", map[string]any{"password": "my-secret-sudo-password"}, admin); resp.StatusCode != 400 {
		t.Fatalf("compound sudo command accepted with sudo password: %d", resp.StatusCode)
	}

	// 8. MCP get_job & list_pending_approvals enforce RBAC and ownership (no cross-user IDOR).
	// Create a token for reader via DB (tokens API is admin-only; OAuth issues tokens for non-admins too).
	regResp, regBody := e.do(t, "POST", "/oauth/register", map[string]any{"client_name": "ReaderClient", "redirect_uris": []string{cbURL}}, nil)
	if regResp.StatusCode != 201 {
		t.Fatalf("register: %d %s", regResp.StatusCode, regBody)
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	json.Unmarshal(regBody, &reg)
	code, st := e.authorize(t, reader, reg.ClientID, "read", "allow")
	if st != 303 {
		t.Fatalf("reader authorize: %d", st)
	}
	st, tokOut := e.tokenReq(t, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {reg.ClientID}, "redirect_uri": {cbURL}, "code_verifier": {verifier}})
	if st != 200 {
		t.Fatalf("reader token: %d %v", st, tokOut)
	}
	readerTok := tokOut["access_token"].(string)

	// Reader must be denied list_pending_approvals and get_job.
	if _, out := e.rpc(t, readerTok, "tools/call", map[string]any{"name": "list_pending_approvals", "arguments": map[string]any{}}); !isToolError(out) {
		t.Fatalf("readonly user accessed list_pending_approvals: %s", out)
	}
	if _, out := e.rpc(t, readerTok, "tools/call", map[string]any{"name": "get_job", "arguments": map[string]any{"job_id": compoundID}}); !isToolError(out) {
		t.Fatalf("readonly user accessed admin job via get_job: %s", out)
	}

	// Operator gets a token via OAuth and queues their own write command; they must see ONLY their own job, not admin's.
	codeOp, st := e.authorize(t, opCookie, reg.ClientID, "read", "allow")
	if st != 303 {
		t.Fatalf("op authorize: %d", st)
	}
	st, tokOp := e.tokenReq(t, url.Values{"grant_type": {"authorization_code"}, "code": {codeOp}, "client_id": {reg.ClientID}, "redirect_uri": {cbURL}, "code_verifier": {verifier}})
	if st != 200 {
		t.Fatalf("op token: %d %v", st, tokOp)
	}
	opTok := tokOp["access_token"].(string)

	resp, body = e.do(t, "POST", "/api/exec", map[string]any{"host_ids": []int64{hostID}, "command": "touch /tmp/op-file"}, opCookie)
	if resp.StatusCode != 200 {
		t.Fatalf("op queue write: %d %s", resp.StatusCode, body)
	}
	json.Unmarshal(body, &execOut)
	opJobID := execOut.Results[0].ApprovalID

	if _, out := e.rpc(t, opTok, "tools/call", map[string]any{"name": "get_job", "arguments": map[string]any{"job_id": compoundID}}); !isToolError(out) {
		t.Fatalf("operator read admin's approval via get_job: %s", out)
	}
	if _, out := e.rpc(t, opTok, "tools/call", map[string]any{"name": "get_job", "arguments": map[string]any{"job_id": opJobID}}); isToolError(out) {
		t.Fatalf("operator could not read own approval via get_job: %s", out)
	}
	if _, out := e.rpc(t, opTok, "tools/call", map[string]any{"name": "list_pending_approvals", "arguments": map[string]any{}}); strings.Contains(rpcJSON(out), "sudo -n true") {
		t.Fatalf("operator saw admin's pending approval in list_pending_approvals: %v", out)
	}

	// 9. Demoting operator to readonly before approval prevents queued write command from executing.
	if resp, _ := e.do(t, "PATCH", "/api/users/"+strconv.FormatInt(opUser.ID, 10), map[string]any{"role": "readonly"}, admin); resp.StatusCode != 200 {
		t.Fatalf("demote operator: %d", resp.StatusCode)
	}
	resp, body = e.do(t, "POST", "/api/approvals/"+strconv.FormatInt(opJobID, 10)+"/approve", nil, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"status":"denied"`) {
		t.Fatalf("expected demoted requester command to be denied on approval: %d %s", resp.StatusCode, body)
	}

	// 10. Disabling an LDAP realm immediately blocks existing session, MCP access token, and OAuth refresh token.
	var realmID, extUserID int64
	if err := e.pool.QueryRow(context.Background(), `
		INSERT INTO auth_realms (name, url, fingerprint, base_dn, bind_dn, bind_secret, user_filter, enabled)
		VALUES ('corp-ad', 'ldaps://dc.example.com:636', '0000000000000000000000000000000000000000000000000000000000000000',
		        'DC=example,DC=com', 'cn=svc', 'v1:sealed', '(sAMAccountName=%s)', TRUE)
		RETURNING id`).Scan(&realmID); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, role, realm_id, external_dn)
		VALUES ('alice@corp.local', '', 'readonly', $1, 'CN=Alice,DC=example,DC=com')
		RETURNING id`, realmID).Scan(&extUserID); err != nil {
		t.Fatal(err)
	}
	tokStore := tokens.NewStore(e.pool)
	extCode, err := tokStore.NewCode(context.Background(), reg.ClientID, extUserID, "read", cbURL, challengeOf(verifier))
	if err != nil {
		t.Fatal(err)
	}
	st, extTok := e.tokenReq(t, url.Values{"grant_type": {"authorization_code"}, "code": {extCode}, "client_id": {reg.ClientID}, "redirect_uri": {cbURL}, "code_verifier": {verifier}})
	if st != 200 {
		t.Fatalf("ext user token exchange: %d %v", st, extTok)
	}
	extAccess := extTok["access_token"].(string)
	extRefresh := extTok["refresh_token"].(string)
	if status, _ := e.rpc(t, extAccess, "tools/list", nil); status != 200 {
		t.Fatalf("ext user /mcp while realm enabled: %d", status)
	}
	// Disable the realm -> existing access token AND refresh token must immediately fail.
	if resp, body := e.do(t, "PATCH", "/api/realms/"+strconv.FormatInt(realmID, 10), map[string]any{"enabled": false}, admin); resp.StatusCode != 204 {
		t.Fatalf("disable realm: %d %s", resp.StatusCode, body)
	}
	if status, _ := e.rpc(t, extAccess, "tools/list", nil); status != 401 {
		t.Fatalf("ext user /mcp accepted after realm disabled: %d", status)
	}
	if st, _ := e.tokenReq(t, url.Values{"grant_type": {"refresh_token"}, "client_id": {reg.ClientID}, "refresh_token": {extRefresh}}); st != 400 {
		t.Fatalf("ext user refresh token accepted after realm disabled: %d", st)
	}
}

func rpcJSON(out map[string]any) string {
	b, _ := json.Marshal(out)
	return string(b)
}

func isToolError(out map[string]any) bool {
	return strings.Contains(rpcJSON(out), `"isError":true`)
}
