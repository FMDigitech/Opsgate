package httpserver_test

// Test di integrazione: richiedono PostgreSQL (DATABASE_URL), altrimenti vengono saltati.
// Ogni test usa uno schema isolato, quindi si può puntare a un database qualunque.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FMDigitech/opsgate/internal/ai"
	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/auth"
	"github.com/FMDigitech/opsgate/internal/backup"
	"github.com/FMDigitech/opsgate/internal/credentials"
	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/FMDigitech/opsgate/internal/db"
	"github.com/FMDigitech/opsgate/internal/directory"
	"github.com/FMDigitech/opsgate/internal/httpserver"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/k8s"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/runs"
	"github.com/FMDigitech/opsgate/internal/tokens"
	"github.com/FMDigitech/opsgate/internal/users"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/ssh"
)

const (
	adminEmail, adminPass   = "admin@example.com", "admin-password-123"
	readerEmail, readerPass = "reader@example.com", "reader-password-123"
)

type env struct {
	ts     *httptest.Server
	pool   *pgxpool.Pool
	creds  *credentials.Store
	agents string // folder of the agent programs
}

func setup(t *testing.T) *env {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("t_%d", time.Now().UnixNano())
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	cfg, _ := pgxpool.ParseConfig(url)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	userRepo := users.NewRepository(pool)
	for _, u := range []struct {
		email, pass string
		role        users.Role
	}{{adminEmail, adminPass, users.RoleAdmin}, {readerEmail, readerPass, users.RoleReadonly}} {
		h, _ := auth.HashPassword(u.pass)
		if _, err := userRepo.Create(ctx, u.email, h, u.role); err != nil {
			t.Fatal(err)
		}
	}
	master := []byte("test-master-key-0123456789abcdef")
	box, _ := crypto.NewBox(crypto.Derive(master, "opsgate/credentials/v1"))
	creds := credentials.NewStore(pool, box)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authSvc := auth.NewService(userRepo, crypto.Derive(master, "opsgate/session/v1"), time.Hour)
	realms := directory.NewStore(pool, box)
	authSvc.SetExternal(directory.NewService(realms, userRepo, log))
	inv := inventory.NewStore(pool)
	aud := audit.New(pool)
	dialer := httpserver.NewHostDialer(inv, creds, aud)
	bkp := backup.NewRunner(
		backup.NewStore(pool, box),
		aud,
		log,
		dialer,
		crypto.Derive(master, "opsgate/backups/v1"),
		t.TempDir(),
	)
	mon := monitor.NewRunner(
		monitor.NewStore(pool, box),
		aud,
		log,
	)
	agents := t.TempDir() // one of the two programs
	if err := os.WriteFile(filepath.Join(agents, "opsgate-agent-linux-amd64"), []byte("program"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(httpserver.New(httpserver.Deps{
		AgentDir:       agents,
		Log:            log,
		Auth:           authSvc,
		Realms:         realms,
		LoginPerMinute: 1000,
		Users:          userRepo, Audit: aud, Creds: creds,
		Inventory: inv, Runs: runs.New(pool),
		Tokens: tokens.NewStore(pool), Approvals: approvals.NewStore(pool), AI: ai.NewStore(pool, box), K8s: k8s.NewStore(pool, box), PVE: pve.NewStore(pool, box), Backups: bkp, Monitor: mon, Box: box,
	}))
	t.Cleanup(ts.Close)
	return &env{ts: ts, pool: pool, creds: creds, agents: agents}
}

func (e *env) do(t *testing.T, method, path string, body any, cookie *http.Cookie, hdr ...string) (*http.Response, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func (e *env) login(t *testing.T, email, pass string) *http.Cookie {
	t.Helper()
	resp, body := e.do(t, "POST", "/api/auth/login", map[string]string{"email": email, "password": pass}, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("login %s: %d %s", email, resp.StatusCode, body)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "opsgate_session" {
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				t.Fatalf("cookie not HttpOnly/Lax: %+v", c)
			}
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func (e *env) auditEntries(t *testing.T) []audit.Entry {
	t.Helper()
	list, err := audit.New(e.pool).List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func hasAudit(es []audit.Entry, action, outcome, actor string) bool {
	for _, e := range es {
		if e.Action == action && e.Outcome == outcome && e.Actor == actor {
			return true
		}
	}
	return false
}

// "Fatto quando" di M0: login e audit log che registra il login.
func TestLoginIsAudited(t *testing.T) {
	e := setup(t)

	if resp, _ := e.do(t, "POST", "/api/auth/login", map[string]string{"email": adminEmail, "password": "wrong-password-xx"}, nil); resp.StatusCode != 401 {
		t.Fatalf("wrong password: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/auth/login", map[string]string{"email": "ghost@example.com", "password": "whatever-password"}, nil); resp.StatusCode != 401 {
		t.Fatalf("unknown user: %d", resp.StatusCode)
	}
	c := e.login(t, adminEmail, adminPass)

	entries := e.auditEntries(t)
	if !hasAudit(entries, "auth.login", "ok", adminEmail) {
		t.Errorf("successful login not in audit: %+v", entries)
	}
	if !hasAudit(entries, "auth.login", "denied", "anonymous") {
		t.Errorf("failed login not in audit: %+v", entries)
	}

	// Lo stesso audit è visibile via API.
	_, body := e.do(t, "GET", "/api/audit", nil, c)
	if !strings.Contains(string(body), `"auth.login"`) {
		t.Errorf("audit API does not list login: %s", body)
	}
	if resp, _ := e.do(t, "GET", "/api/audit", nil, nil); resp.StatusCode != 401 {
		t.Errorf("audit without session: %d", resp.StatusCode)
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	e := setup(t)
	e.login(t, adminEmail, adminPass)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE audit_log SET actor = 'x'`); err == nil {
		t.Error("UPDATE on audit_log succeeded")
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM audit_log`); err == nil {
		t.Error("DELETE on audit_log succeeded")
	}
}

func TestRolesAndCredentialsVault(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)

	// Sola lettura: può leggere, non può creare.
	newCred := map[string]string{"name": "db-root", "kind": "password", "secret": "s3cr3t-value-XYZ"}
	if resp, _ := e.do(t, "POST", "/api/credentials", newCred, reader); resp.StatusCode != 403 {
		t.Fatalf("readonly create: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "GET", "/api/credentials", nil, reader); resp.StatusCode != 200 {
		t.Fatalf("readonly list: %d", resp.StatusCode)
	}
	if !hasAudit(e.auditEntries(t), "credential.create", "denied", readerEmail) {
		t.Error("denied attempt not audited")
	}

	// Admin crea: il segreto non torna mai nelle risposte.
	resp, body := e.do(t, "POST", "/api/credentials", newCred, admin)
	if resp.StatusCode != 201 || strings.Contains(string(body), "s3cr3t") {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	var created struct{ ID int64 }
	json.Unmarshal(body, &created)
	_, list := e.do(t, "GET", "/api/credentials", nil, admin)
	if strings.Contains(string(list), "s3cr3t") || strings.Contains(string(list), "secret") {
		t.Errorf("list leaks secret: %s", list)
	}

	// A riposo è cifrato; Reveal lo restituisce.
	var raw string
	e.pool.QueryRow(context.Background(), `SELECT secret FROM credentials WHERE id = $1`, created.ID).Scan(&raw)
	if !strings.HasPrefix(raw, "v1:") || strings.Contains(raw, "s3cr3t") {
		t.Errorf("stored secret not encrypted: %q", raw)
	}
	if plain, err := e.creds.Reveal(context.Background(), created.ID); err != nil || string(plain) != "s3cr3t-value-XYZ" {
		t.Errorf("reveal: %q %v", plain, err)
	}

	// Duplicato, chiave SSH non valida, chiave valida.
	if resp, _ := e.do(t, "POST", "/api/credentials", newCred, admin); resp.StatusCode != 409 {
		t.Errorf("duplicate: %d", resp.StatusCode)
	}
	bad := map[string]string{"name": "k1", "kind": "ssh_key", "secret": "not a key"}
	if resp, _ := e.do(t, "POST", "/api/credentials", bad, admin); resp.StatusCode != 400 {
		t.Errorf("bad ssh key: %d", resp.StatusCode)
	}
	good := map[string]string{"name": "k2", "kind": "ssh_key", "secret": testSSHKey(t)}
	if resp, body := e.do(t, "POST", "/api/credentials", good, admin); resp.StatusCode != 201 {
		t.Errorf("good ssh key: %d %s", resp.StatusCode, body)
	}

	// Eliminazione + audit.
	if resp, _ := e.do(t, "DELETE", fmt.Sprintf("/api/credentials/%d", created.ID), nil, admin); resp.StatusCode != 204 {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	if !hasAudit(e.auditEntries(t), "credential.delete", "ok", adminEmail) {
		t.Error("delete not audited")
	}
}

func TestUsersAdminOnlyAndNoPasswordLeak(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)

	if resp, _ := e.do(t, "GET", "/api/users", nil, reader); resp.StatusCode != 403 {
		t.Errorf("readonly list users: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/users", map[string]string{"email": "x@example.com", "password": "short", "role": "readonly"}, admin); resp.StatusCode != 400 {
		t.Errorf("short password: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/users", map[string]string{"email": "x@example.com", "password": "long-enough-password", "role": "root"}, admin); resp.StatusCode != 400 {
		t.Errorf("bad role: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "POST", "/api/users", map[string]string{"email": "x@example.com", "password": "long-enough-password", "role": "readonly"}, admin); resp.StatusCode != 201 {
		t.Errorf("create user: %d", resp.StatusCode)
	}
	_, body := e.do(t, "GET", "/api/users", nil, admin)
	if strings.Contains(string(body), "password_hash") || strings.Contains(string(body), "$2a$") || strings.Contains(string(body), "$2b$") {
		t.Errorf("users list leaks hash: %s", body)
	}
}

func TestRejectsCrossOriginAndForgedSession(t *testing.T) {
	e := setup(t)
	if resp, _ := e.do(t, "POST", "/api/auth/login", map[string]string{"email": adminEmail, "password": adminPass}, nil, "Origin", "https://evil.example"); resp.StatusCode != 403 {
		t.Errorf("cross-origin login: %d", resp.StatusCode)
	}
	forged := &http.Cookie{Name: "opsgate_session", Value: "eyJhbGciOiJub25lIn0.eyJzdWIiOiIxIn0."}
	if resp, _ := e.do(t, "GET", "/api/auth/me", nil, forged); resp.StatusCode != 401 {
		t.Errorf("forged token: %d", resp.StatusCode)
	}
}

func testSSHKey(t *testing.T) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}
