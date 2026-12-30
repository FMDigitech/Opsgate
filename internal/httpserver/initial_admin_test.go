package httpserver_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// A generated first-admin password can do nothing but replace itself.
func TestGeneratedPasswordMustBeChanged(t *testing.T) {
	e := setup(t)
	if _, err := e.pool.Exec(context.Background(), `UPDATE users SET must_change_password = TRUE WHERE email = $1`, adminEmail); err != nil {
		t.Fatal(err)
	}
	admin := e.login(t, adminEmail, adminPass)

	if resp, _ := e.do(t, "GET", "/api/hosts", nil, admin); resp.StatusCode != 403 {
		t.Fatalf("hosts before change: %d", resp.StatusCode)
	}
	if _, body := e.do(t, "GET", "/api/auth/me", nil, admin); !strings.Contains(string(body), `"must_change_password":true`) {
		t.Fatalf("me: %s", body)
	}
	change := func(next string) int {
		resp, _ := e.do(t, "POST", "/api/auth/password",
			map[string]string{"current_password": adminPass, "new_password": next}, admin)
		return resp.StatusCode
	}
	if code := change(adminPass); code != 400 {
		t.Fatalf("reusing the generated password: %d", code)
	}
	if code := change("my-own-password-456"); code != 204 {
		t.Fatalf("change: %d", code)
	}
	if resp, _ := e.do(t, "POST", "/api/auth/login", map[string]string{"email": adminEmail, "password": adminPass}, nil); resp.StatusCode != 401 {
		t.Errorf("generated password still works: %d", resp.StatusCode)
	}
	own := e.login(t, adminEmail, "my-own-password-456")
	if resp, _ := e.do(t, "GET", "/api/hosts", nil, own); resp.StatusCode != 200 {
		t.Errorf("hosts after change: %d", resp.StatusCode)
	}
}

// First-visit web UI setup: when no users exist, /api/auth/setup reports needs_setup=true,
// lets the first visitor create the administrator account and signs them in, then locks itself.
func TestWebUIFirstAdminSetup(t *testing.T) {
	e := setup(t)
	// With seeded test users, setup is already done.
	if resp, body := e.do(t, "GET", "/api/auth/setup", nil, nil); resp.StatusCode != 200 || !strings.Contains(string(body), `"needs_setup":false`) {
		t.Fatalf("setup status with users: %d %s", resp.StatusCode, body)
	}
	if resp, _ := e.do(t, "POST", "/api/auth/setup", map[string]string{"email": "new@example.com", "password": "strong-password-123"}, nil); resp.StatusCode != 409 {
		t.Fatalf("setup when users exist: %d", resp.StatusCode)
	}

	// Simulate a brand-new empty database.
	if _, err := e.pool.Exec(context.Background(), `DELETE FROM users`); err != nil {
		t.Fatal(err)
	}
	if resp, body := e.do(t, "GET", "/api/auth/setup", nil, nil); resp.StatusCode != 200 || !strings.Contains(string(body), `"needs_setup":true`) {
		t.Fatalf("setup status on empty db: %d %s", resp.StatusCode, body)
	}
	// Validation errors.
	if resp, _ := e.do(t, "POST", "/api/auth/setup", map[string]string{"email": "not-an-email", "password": "strong-password-123"}, nil); resp.StatusCode != 400 {
		t.Errorf("invalid email accepted: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/auth/setup", map[string]string{"email": "boss@example.com", "password": "short"}, nil); resp.StatusCode != 400 {
		t.Errorf("short password accepted: %d", resp.StatusCode)
	}
	// Valid creation succeeds, sets session cookie, and signs in as admin.
	resp, body := e.do(t, "POST", "/api/auth/setup", map[string]string{"email": "Boss@Example.com", "password": "my-first-admin-pw"}, nil)
	if resp.StatusCode != 201 || !strings.Contains(string(body), `"email":"boss@example.com"`) || !strings.Contains(string(body), `"role":"admin"`) {
		t.Fatalf("setup create: %d %s", resp.StatusCode, body)
	}
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "opsgate_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatal("setup did not issue session cookie")
	}
	if resp, body := e.do(t, "GET", "/api/auth/me", nil, session); resp.StatusCode != 200 || !strings.Contains(string(body), `"role":"admin"`) {
		t.Fatalf("me after setup: %d %s", resp.StatusCode, body)
	}
	if resp, _ := e.do(t, "GET", "/api/hosts", nil, session); resp.StatusCode != 200 {
		t.Errorf("hosts after setup: %d", resp.StatusCode)
	}
	// Setup is now permanently closed.
	if resp, body := e.do(t, "GET", "/api/auth/setup", nil, nil); resp.StatusCode != 200 || !strings.Contains(string(body), `"needs_setup":false`) {
		t.Errorf("setup status after create: %d %s", resp.StatusCode, body)
	}
	if resp, _ := e.do(t, "POST", "/api/auth/setup", map[string]string{"email": "second@example.com", "password": "another-password-123"}, nil); resp.StatusCode != 409 {
		t.Errorf("second setup attempt: %d", resp.StatusCode)
	}
	if !hasAudit(e.auditEntries(t), "auth.setup", "ok", "boss@example.com") {
		t.Error("auth.setup not audited")
	}
}
