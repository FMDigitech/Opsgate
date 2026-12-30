package httpserver_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
	"github.com/FMDigitech/opsgate/internal/tokens"
)

func (e *env) raw(t *testing.T, method, path string, body []byte, cookie *http.Cookie) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+path, bytes.NewReader(body))
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func fileURL(host int64, op, p string) string {
	return "/api/hosts/" + itoa(host) + "/files" + op + "?path=" + url.QueryEscape(p)
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// "Fatto quando" di M3 (file): sfogli un host, scarichi e carichi un file, ogni operazione è nell'audit;
// l'eliminazione resta in attesa finché la approvi.
func TestFileManager(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	cred := e.addPasswordCredential(t, admin)
	trusted := e.addHost(t, admin, "web1", "trusted", cred, sshxtest.Start(t))
	restricted := e.addHost(t, admin, "db1", "restricted", cred, sshxtest.Start(t))
	dir := t.TempDir()
	file := filepath.Join(dir, "hello.txt")

	// upload: file nuovo sì, sovrascrittura no
	if status, body := e.raw(t, "PUT", fileURL(trusted, "/upload", file), []byte("ciao\n"), admin); status != 201 {
		t.Fatalf("upload: %d %s", status, body)
	}
	if status, _ := e.raw(t, "PUT", fileURL(trusted, "/upload", file), []byte("altro"), admin); status != 409 {
		t.Errorf("overwrite must be refused, got %d", status)
	}
	if b, _ := os.ReadFile(file); string(b) != "ciao\n" {
		t.Errorf("file content: %q", b)
	}

	// elenco, anteprima, download (anche per l'utente sola lettura)
	for _, c := range []*http.Cookie{admin, reader} {
		status, body := e.raw(t, "GET", fileURL(trusted, "", dir), nil, c)
		if status != 200 || !strings.Contains(string(body), `"hello.txt"`) {
			t.Errorf("list: %d %s", status, body)
		}
		if status, body := e.raw(t, "GET", fileURL(trusted, "/content", file), nil, c); status != 200 || !strings.Contains(string(body), "ciao") {
			t.Errorf("preview: %d %s", status, body)
		}
		if status, body := e.raw(t, "GET", fileURL(trusted, "/download", file), nil, c); status != 200 || string(body) != "ciao\n" {
			t.Errorf("download: %d %q", status, body)
		}
	}

	// il sola lettura non modifica nulla
	if status, _ := e.raw(t, "PUT", fileURL(trusted, "/upload", filepath.Join(dir, "x")), []byte("x"), reader); status != 403 {
		t.Errorf("readonly upload: %d", status)
	}
	// percorsi non validi
	for _, p := range []string{"relative/path", "", "/a\x00b"} {
		if status, _ := e.raw(t, "GET", fileURL(trusted, "", p), nil, admin); status != 400 {
			t.Errorf("path %q accepted: %d", p, status)
		}
	}
	if status, _ := e.raw(t, "GET", fileURL(trusted, "/content", filepath.Join(dir, "nope")), nil, admin); status != 404 {
		t.Errorf("missing file: %d", status)
	}

	// mkdir e rename su host trusted: subito
	sub, moved := filepath.Join(dir, "sub"), filepath.Join(dir, "moved.txt")
	if resp, body := e.do(t, "POST", "/api/hosts/"+itoa(trusted)+"/files/mkdir", map[string]string{"path": sub}, admin); resp.StatusCode != 200 || !exists(sub) {
		t.Fatalf("mkdir: %d %s", resp.StatusCode, body)
	}
	if resp, body := e.do(t, "POST", "/api/hosts/"+itoa(trusted)+"/files/rename", map[string]string{"path": file, "to": moved}, admin); resp.StatusCode != 200 || !exists(moved) || exists(file) {
		t.Fatalf("rename: %d %s", resp.StatusCode, body)
	}

	// admin manual UI delete and restricted host mkdir run immediately without approval
	if resp, body := e.do(t, "POST", "/api/hosts/"+itoa(trusted)+"/files/delete", map[string]string{"path": moved}, admin); resp.StatusCode != 200 || exists(moved) {
		t.Fatalf("admin manual delete: %d %s", resp.StatusCode, body)
	}
	if resp, body := e.do(t, "POST", "/api/hosts/"+itoa(restricted)+"/files/mkdir", map[string]string{"path": filepath.Join(dir, "r")}, admin); resp.StatusCode != 200 || !exists(filepath.Join(dir, "r")) {
		t.Errorf("admin manual restricted mkdir: %d %s", resp.StatusCode, body)
	}

	// audit: ogni operazione c'è
	seen := map[string]bool{}
	for _, a := range e.auditEntries(t) {
		seen[a.Action] = true
	}
	for _, want := range []string{"file.write", "file.list", "file.read", "file.download", "file.mkdir", "file.rename", "file.delete"} {
		if !seen[want] {
			t.Errorf("audit is missing %s", want)
		}
	}
}

// Gli strumenti MCP rispettano il livello del token: exec scrive, solo privileged può chiedere di eliminare (e resta in coda).
func TestFileMCPTools(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	cred := e.addPasswordCredential(t, admin)
	e.addHost(t, admin, "web1", "trusted", cred, sshxtest.Start(t))
	dir := t.TempDir()
	file := filepath.Join(dir, "note.txt")
	read := e.newToken(t, admin, "r", tokens.LevelRead)
	exec := e.newToken(t, admin, "x", tokens.LevelExec)
	priv := e.newToken(t, admin, "p", tokens.LevelPrivileged)

	if text, isErr := e.tool(t, read, "write_file", map[string]any{"host": "web1", "path": file, "content": "hi"}); !isErr || exists(file) {
		t.Errorf("read token wrote a file: %s", text)
	}
	if text, isErr := e.tool(t, exec, "write_file", map[string]any{"host": "web1", "path": file, "content": "hi"}); isErr || !exists(file) {
		t.Fatalf("exec token write_file: %s", text)
	}
	if text, isErr := e.tool(t, read, "read_file", map[string]any{"host": "web1", "path": file}); isErr || !strings.Contains(text, "hi") {
		t.Errorf("read_file: %s", text)
	}
	if text, isErr := e.tool(t, read, "list_dir", map[string]any{"host": "web1", "path": dir}); isErr || !strings.Contains(text, "note.txt") {
		t.Errorf("list_dir: %s", text)
	}
	if _, isErr := e.tool(t, exec, "delete_path", map[string]any{"host": "web1", "path": file}); !isErr || !exists(file) {
		t.Errorf("exec token must not be able to ask for a delete")
	}
	text, isErr := e.tool(t, priv, "delete_path", map[string]any{"host": "web1", "path": file})
	if isErr || !strings.Contains(text, "pending_approval") || !exists(file) {
		t.Errorf("privileged delete must wait for approval: %s", text)
	}
}

// Staged writes on restricted hosts (via MCP), atomic overwrite (immediate for admin UI & privileged
// MCP on trusted hosts; queued on restricted hosts), and recursive deletion (immediate for admin UI,
// queued for MCP). Staged payloads are encrypted in DB and cleared upon decision.
func TestFileApprovedWrites(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	cred := e.addPasswordCredential(t, admin)
	trusted := e.addHost(t, admin, "web1", "trusted", cred, sshxtest.Start(t))
	e.addHost(t, admin, "db1", "restricted", cred, sshxtest.Start(t))
	execTok := e.newToken(t, admin, "x", tokens.LevelExec)
	privTok := e.newToken(t, admin, "p", tokens.LevelPrivileged)
	dir := t.TempDir()
	approve := func(id int64) (int, string) {
		resp, body := e.do(t, "POST", "/api/approvals/"+itoa(id)+"/approve", nil, admin)
		return resp.StatusCode, string(body)
	}
	mcpPendingID := func(text string, isErr bool) int64 {
		t.Helper()
		var p struct {
			Status     string
			ApprovalID int64 `json:"approval_id"`
		}
		json.Unmarshal([]byte(text), &p)
		if isErr || p.Status != "pending_approval" || p.ApprovalID == 0 {
			t.Fatalf("expected MCP pending approval, got err=%v %s", isErr, text)
		}
		return p.ApprovalID
	}
	payloadGone := func(id int64) bool {
		var gone bool
		e.pool.QueryRow(t.Context(), `SELECT payload IS NULL FROM approvals WHERE id = $1`, id).Scan(&gone)
		return gone
	}

	// MCP write on restricted host: queued, encrypted in DB, then executed on approval
	f := filepath.Join(dir, "r.txt")
	text, isErr := e.tool(t, execTok, "write_file", map[string]any{"host": "db1", "path": f, "content": "secret-content"})
	id := mcpPendingID(text, isErr)
	if exists(f) {
		t.Fatal("restricted MCP write ran before approval")
	}
	var staged string
	e.pool.QueryRow(t.Context(), `SELECT payload FROM approvals WHERE id = $1`, id).Scan(&staged)
	if staged == "" || strings.Contains(staged, "secret-content") {
		t.Errorf("staged file is not encrypted: %q", staged)
	}
	if code, out := approve(id); code != 200 || !strings.Contains(out, `"status":"ok"`) {
		t.Fatalf("approve upload: %d %s", code, out)
	}
	if b, _ := os.ReadFile(f); string(b) != "secret-content" || !payloadGone(id) {
		t.Errorf("approved upload: content %q, payload cleared %v", b, payloadGone(id))
	}

	// Admin manual UI overwrite: immediate, atomic, preserves file mode
	g := filepath.Join(dir, "g.txt")
	os.WriteFile(g, []byte("old"), 0o640)
	if status, body := e.raw(t, "PUT", fileURL(trusted, "/upload", g)+"&overwrite=1", []byte("new"), admin); status != 201 {
		t.Fatalf("admin overwrite: %d %s", status, body)
	}
	fi, _ := os.Stat(g)
	if b, _ := os.ReadFile(g); string(b) != "new" || fi.Mode().Perm() != 0o640 {
		t.Errorf("overwrite: content %q mode %v", b, fi.Mode())
	}
	entries, _ := os.ReadDir(dir)
	for _, en := range entries {
		if strings.Contains(en.Name(), ".opsgate-") {
			t.Errorf("temporary file left behind: %s", en.Name())
		}
	}

	// Denied MCP overwrite on restricted host leaves the file intact and clears the staged payload
	text, isErr = e.tool(t, privTok, "write_file", map[string]any{"host": "db1", "path": g, "content": "evil", "overwrite": true})
	id = mcpPendingID(text, isErr)
	if resp, _ := e.do(t, "POST", "/api/approvals/"+itoa(id)+"/deny", nil, admin); resp.StatusCode != 204 {
		t.Fatalf("deny: %d", resp.StatusCode)
	}
	if b, _ := os.ReadFile(g); string(b) != "new" || !payloadGone(id) {
		t.Errorf("denied overwrite: content %q, payload cleared %v", b, payloadGone(id))
	}

	// MCP recursive delete on trusted host: always queued; non-recursive on non-empty dir fails on approve
	tree := filepath.Join(dir, "tree")
	os.MkdirAll(filepath.Join(tree, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(tree, "a", "b", "f.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(tree, "top.txt"), []byte("x"), 0o644)
	del := func(recursive bool) int64 {
		txt, errFlag := e.tool(t, privTok, "delete_path", map[string]any{"host": "web1", "path": tree, "recursive": recursive})
		return mcpPendingID(txt, errFlag)
	}
	if code, out := approve(del(false)); code != 200 || !strings.Contains(out, `"status":"error"`) || !exists(tree) {
		t.Errorf("non-recursive delete of a full folder: %d %s", code, out)
	}
	if code, out := approve(del(true)); code != 200 || !strings.Contains(out, `"status":"ok"`) || exists(tree) {
		t.Errorf("recursive delete: %d %s", code, out)
	}

	// MCP overwrite: denied for exec token, immediate for privileged token on trusted host
	args := map[string]any{"host": "web1", "path": g, "content": "mcp", "overwrite": true}
	if _, isErr := e.tool(t, execTok, "write_file", args); !isErr {
		t.Error("exec token must not be able to overwrite")
	}
	if text, isErr := e.tool(t, privTok, "write_file", args); isErr || !strings.Contains(text, `"status":"ok"`) {
		t.Errorf("privileged overwrite on trusted must run immediately: %s", text)
	}
	if b, _ := os.ReadFile(g); string(b) != "mcp" {
		t.Errorf("MCP overwrite content: %q", b)
	}
	os.MkdirAll(filepath.Join(dir, "t2", "x"), 0o755)
	if text, isErr := e.tool(t, privTok, "delete_path", map[string]any{"host": "web1", "path": filepath.Join(dir, "t2"), "recursive": true}); isErr || !strings.Contains(text, "pending_approval") || !exists(filepath.Join(dir, "t2")) {
		t.Errorf("recursive delete via MCP: %s", text)
	}
	// Sensitive file read via MCP requires approval even on trusted hosts
	if text, isErr := e.tool(t, privTok, "read_file", map[string]any{"host": "web1", "path": "/etc/shadow"}); isErr || !strings.Contains(text, "pending_approval") {
		t.Errorf("sensitive read via MCP must wait for approval: err=%v %s", isErr, text)
	}
}
