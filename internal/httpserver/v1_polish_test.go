package httpserver_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestV1PolishFeatures(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)

	// 1. Encrypted SSH key with passphrase: rejected without passphrase, accepted with passphrase.
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encBlock, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test-encrypted-key", []byte("key-pass-123"))
	if err != nil {
		t.Fatal(err)
	}
	encPEM := string(pem.EncodeToMemory(encBlock))

	if resp, _ := e.do(t, "POST", "/api/credentials", map[string]any{
		"name": "enc-key", "kind": "ssh_key", "username": "ops", "secret": encPEM,
	}, admin); resp.StatusCode != 400 {
		t.Fatalf("encrypted key without passphrase accepted: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/credentials", map[string]any{
		"name": "enc-key", "kind": "ssh_key", "username": "ops", "secret": encPEM, "passphrase": "wrong",
	}, admin); resp.StatusCode != 400 {
		t.Fatalf("encrypted key with wrong passphrase accepted: %d", resp.StatusCode)
	}
	resp, body := e.do(t, "POST", "/api/credentials", map[string]any{
		"name": "enc-key", "kind": "ssh_key", "username": "ops", "secret": encPEM, "passphrase": "key-pass-123",
	}, admin)
	if resp.StatusCode != 201 || !strings.Contains(string(body), `"has_passphrase":true`) {
		t.Fatalf("encrypted key create failed: %d %s", resp.StatusCode, body)
	}
	var credOut struct {
		ID int64 `json:"id"`
	}
	json.Unmarshal(body, &credOut)

	// Assign to host and verify host_count == 1.
	resp, body = e.do(t, "POST", "/api/hosts", map[string]any{
		"name": "enc-host", "address": "127.0.0.1", "port": 22, "username": "ops", "profile": "restricted", "credential_id": credOut.ID,
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create host: %d %s", resp.StatusCode, body)
	}
	var hostOut struct {
		ID int64 `json:"id"`
	}
	json.Unmarshal(body, &hostOut)

	resp, body = e.do(t, "GET", "/api/credentials", nil, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"host_count":1`) {
		t.Fatalf("expected host_count=1: %d %s", resp.StatusCode, body)
	}

	// 2. Own password change: rejects wrong current password, keeps current session valid, invalidates older sessions.
	readerOther := e.login(t, readerEmail, readerPass)
	if resp, _ := e.do(t, "POST", "/api/auth/password", map[string]any{
		"current_password": "wrong-password", "new_password": "brand-new-reader-pass-123",
	}, reader); resp.StatusCode != 401 {
		t.Fatalf("wrong current password accepted: %d", resp.StatusCode)
	}
	resp, _ = e.do(t, "POST", "/api/auth/password", map[string]any{
		"current_password": readerPass, "new_password": "brand-new-reader-pass-123",
	}, reader)
	if resp.StatusCode != 204 {
		t.Fatalf("own password change failed: %d", resp.StatusCode)
	}
	var freshReader *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "opsgate_session" {
			freshReader = c
		}
	}
	if freshReader == nil {
		t.Fatal("expected refreshed session cookie after own password change")
	}
	if resp, _ := e.do(t, "GET", "/api/auth/me", nil, freshReader); resp.StatusCode != 200 {
		t.Fatalf("refreshed cookie failed: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "GET", "/api/auth/me", nil, readerOther); resp.StatusCode != 401 {
		t.Fatalf("other browser session survived password change: %d", resp.StatusCode)
	}

	// 3. Unified Slack notification triggered when a new approval is queued.
	var mu sync.Mutex
	var slackPayloads []string
	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		slackPayloads = append(slackPayloads, string(b))
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer slackSrv.Close()

	resp, body = e.do(t, "POST", "/api/monitoring/channels", map[string]any{
		"name":   "Ops Slack",
		"kind":   "slack",
		"events": []string{"alert", "approval_pending", "backup_failed"},
		"config": map[string]any{"url": slackSrv.URL},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create slack channel: %d %s", resp.StatusCode, body)
	}

	// Queue a destructive command via MCP so approval_pending notification fires.
	privTok := e.newToken(t, admin, "polish-priv", "privileged")
	v, errTxt := e.toolRun(t, privTok, itoa(hostOut.ID), "sudo rm -rf /tmp/polish-test")
	if errTxt != "" || len(v.Results) != 1 || v.Results[0].Status != "pending_approval" {
		t.Fatalf("queue destructive via MCP: err=%q %+v", errTxt, v)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(slackPayloads)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	mu.Lock()
	if len(slackPayloads) == 0 || !strings.Contains(slackPayloads[0], "Approval #") {
		mu.Unlock()
		t.Fatalf("expected approval_pending Slack notification, got %v", slackPayloads)
	}
	mu.Unlock()

	// 4. Dashboard overview respects RBAC (admin sees pending approval, readonly sees 0).
	resp, body = e.do(t, "GET", "/api/dashboard", nil, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"pending_count":1`) || !strings.Contains(string(body), `"total":1`) {
		t.Fatalf("admin dashboard: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "GET", "/api/dashboard", nil, freshReader)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"pending_count":0`) {
		t.Fatalf("reader dashboard must hide approvals: %d %s", resp.StatusCode, body)
	}

	// 5. Server-side audit filters & CSV/JSON export.
	resp, body = e.do(t, "GET", "/api/audit?action=credential.create&outcome=ok&format=csv", nil, admin)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") || !strings.Contains(string(body), "credential.create") {
		t.Fatalf("audit csv export: %d %s", resp.StatusCode, body)
	}

	// 6. AI test connection endpoint works against a mock OpenAI SSE endpoint.
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer llmSrv.Close()
	resp, body = e.do(t, "POST", "/api/ai/test", map[string]any{
		"provider": "openai", "base_url": llmSrv.URL, "model": "test-model",
	}, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("ai test failed: %d %s", resp.StatusCode, body)
	}
}
