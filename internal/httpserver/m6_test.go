package httpserver_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/FMDigitech/opsgate/internal/backup"
	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
)

func addTestHost(t *testing.T, e *env, cookie *http.Cookie, name, addr string, credID int64) int64 {
	t.Helper()
	h, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	resp, body := e.do(t, "POST", "/api/hosts", map[string]any{
		"name": name, "address": h, "port": port, "username": "ops",
		"credential_id": credID, "profile": "trusted",
	}, cookie)
	if resp.StatusCode != 201 {
		t.Fatalf("create host %s: %d %s", name, resp.StatusCode, body)
	}
	var out struct{ ID int64 }
	_ = json.Unmarshal(body, &out)
	return out.ID
}

func TestM6BackupsTargetsJobsVerifyRetentionAndMCP(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)

	// Create an operator user to test RBAC boundaries.
	resp, body := e.do(t, "POST", "/api/users", map[string]any{
		"email": "op@example.com", "password": "operator-password-123", "role": "operator",
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create operator: %d %s", resp.StatusCode, body)
	}
	operator := e.login(t, "op@example.com", "operator-password-123")

	// Create SSH credential matching sshxtest.Password.
	resp, body = e.do(t, "POST", "/api/credentials", map[string]any{
		"name": "bkp-ssh", "kind": "password", "secret": sshxtest.Password,
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create cred: %d %s", resp.StatusCode, body)
	}
	var cred struct{ ID int64 }
	_ = json.Unmarshal(body, &cred)

	const sampleSQL = "-- PostgreSQL dump\nCREATE TABLE items (id int);\nINSERT INTO items VALUES (1),(2),(3);\n"
	var mu sync.Mutex
	var sawPasswordInCmd bool
	var restoredSQL string
	var removedContainer bool

	sshSrv := sshxtest.Start(t)
	sshSrv.ExecHandler = func(cmd string, stdin io.Reader, stdout, stderr io.Writer) int {
		mu.Lock()
		if strings.Contains(cmd, "pg-secret-pw") {
			sawPasswordInCmd = true
		}
		mu.Unlock()
		switch {
		case strings.Contains(cmd, "pg_dump"):
			// Drain password from stdin
			_, _ = io.ReadAll(stdin)
			_, _ = stdout.Write([]byte(sampleSQL))
			return 0
		case strings.Contains(cmd, "docker run -d"):
			_, _ = stdout.Write([]byte("fake-container-id\n"))
			return 0
		case strings.Contains(cmd, "pg_isready"):
			return 0
		case strings.Contains(cmd, "psql -v ON_ERROR_STOP=1"):
			b, _ := io.ReadAll(stdin)
			mu.Lock()
			restoredSQL = string(b)
			mu.Unlock()
			return 0
		case strings.Contains(cmd, "psql -tA"):
			_, _ = stdout.Write([]byte("3\n"))
			return 0
		case strings.Contains(cmd, "docker rm -f"):
			mu.Lock()
			removedContainer = true
			mu.Unlock()
			return 0
		default:
			_, _ = stderr.Write([]byte("unexpected cmd: " + cmd))
			return 1
		}
	}

	hostID := addTestHost(t, e, admin, "db-and-verify", sshSrv.Addr, cred.ID)

	// Readonly and operator cannot create targets.
	for _, c := range []*http.Cookie{reader, operator} {
		resp, _ = e.do(t, "POST", "/api/backups/targets", map[string]any{
			"name": "nope", "kind": "local", "config": map[string]any{"path": "nope"},
		}, c)
		if resp.StatusCode != 403 {
			t.Fatalf("expected 403 for non-admin target create, got %d", resp.StatusCode)
		}
	}

	// 1. Local target + test.
	localDir := filepath.Join(t.TempDir(), "local-backups")
	resp, body = e.do(t, "POST", "/api/backups/targets", map[string]any{
		"name": "local-disk", "kind": "local", "config": map[string]any{"path": localDir},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create local target: %d %s", resp.StatusCode, body)
	}
	var localTarget backup.Target
	_ = json.Unmarshal(body, &localTarget)

	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/targets/%d/test", localTarget.ID), nil, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("test local target: %d %s", resp.StatusCode, body)
	}

	// 2. SFTP target (uses real sshxtest SFTP subsystem) + test.
	sftpDir := filepath.Join(t.TempDir(), "sftp-backups")
	resp, body = e.do(t, "POST", "/api/backups/targets", map[string]any{
		"name": "nas-sftp", "kind": "sftp", "config": map[string]any{"host_id": hostID, "path": sftpDir},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create sftp target: %d %s", resp.StatusCode, body)
	}
	var sftpTarget backup.Target
	_ = json.Unmarshal(body, &sftpTarget)
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/targets/%d/test", sftpTarget.ID), nil, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("test sftp target: %d %s", resp.StatusCode, body)
	}

	// 3. S3 target + test against httptest S3 mock.
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(200)
	}))
	defer s3Srv.Close()
	resp, body = e.do(t, "POST", "/api/backups/targets", map[string]any{
		"name": "minio-s3", "kind": "s3",
		"config": map[string]any{"endpoint": s3Srv.URL, "region": "us-east-1", "bucket": "opsgate-test", "access_key": "AK", "path_style": true},
		"secret": "s3-secret-key",
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create s3 target: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "s3-secret-key") {
		t.Fatal("s3 secret leaked in response")
	}
	var s3Target backup.Target
	_ = json.Unmarshal(body, &s3Target)
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/targets/%d/test", s3Target.ID), nil, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("test s3 target: %d %s", resp.StatusCode, body)
	}

	// 4. Create Postgres backup job with encryption=true, retention=1, and independent verify schedule.
	resp, body = e.do(t, "POST", "/api/backups/jobs", map[string]any{
		"name":            "prod-pg",
		"host_id":         hostID,
		"source_kind":     "postgres",
		"source_config":   map[string]any{"container": "pg-1", "database": "app", "username": "postgres"},
		"source_secret":   "pg-secret-pw",
		"target_id":       localTarget.ID,
		"schedule":        "0 2 * * *",
		"retention_count": 1,
		"encrypt":         true,
		"verify_enabled":  true,
		"verify_host_id":  hostID,
		"verify_schedule": "0 4 * * 0",
		"verify_config":   map[string]any{"image": "postgres:16-alpine", "check_query": "SELECT count(*) FROM items"},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("create job: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "pg-secret-pw") {
		t.Fatal("source secret leaked in response")
	}
	var job backup.Job
	_ = json.Unmarshal(body, &job)
	if !job.SourceSecretSet || !job.Encrypt || !job.VerifyEnabled || job.Schedule != "0 2 * * *" || job.VerifySchedule != "0 4 * * 0" {
		t.Fatalf("unexpected job state: %+v", job)
	}

	// Readonly cannot trigger backup; operator can.
	resp, _ = e.do(t, "POST", fmt.Sprintf("/api/backups/jobs/%d/run", job.ID), nil, reader)
	if resp.StatusCode != 403 {
		t.Fatalf("readonly run must be 403, got %d", resp.StatusCode)
	}

	// Run backup #1 as operator.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/jobs/%d/run", job.ID), nil, operator)
	if resp.StatusCode != 200 {
		t.Fatalf("run backup #1: %d %s", resp.StatusCode, body)
	}
	var run1 backup.Run
	_ = json.Unmarshal(body, &run1)
	if run1.Status != "ok" || !run1.Encrypted || run1.SizeBytes == 0 || run1.SHA256 == "" {
		t.Fatalf("bad run1: %+v", run1)
	}
	if sawPasswordInCmd {
		t.Fatal("database password appeared in SSH command string")
	}
	// Stored artifact must be encrypted (starts with OGBK1, not plaintext SQL).
	storedBytes, err := os.ReadFile(filepath.Join(localDir, filepath.FromSlash(run1.ArtifactKey)))
	if err != nil {
		t.Fatalf("read stored artifact: %v", err)
	}
	if !bytes.HasPrefix(storedBytes, []byte("OGBK1")) || bytes.Contains(storedBytes, []byte("CREATE TABLE")) {
		t.Fatal("stored backup artifact is not encrypted with OGBK1")
	}

	// Run backup #2: retention=1 must prune run #1 and delete its artifact!
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/jobs/%d/run", job.ID), nil, admin)
	if resp.StatusCode != 200 {
		t.Fatalf("run backup #2: %d %s", resp.StatusCode, body)
	}
	var run2 backup.Run
	_ = json.Unmarshal(body, &run2)
	if run2.Status != "ok" {
		t.Fatalf("bad run2: %+v", run2)
	}
	if _, err := os.Stat(filepath.Join(localDir, filepath.FromSlash(run1.ArtifactKey))); !os.IsNotExist(err) {
		t.Fatalf("retention failed: old artifact %s still exists", run1.ArtifactKey)
	}

	// Verify restore of run #2 as operator.
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/runs/%d/verify", run2.ID), nil, operator)
	if resp.StatusCode != 200 {
		t.Fatalf("verify run2: %d %s", resp.StatusCode, body)
	}
	var ver backup.Verification
	_ = json.Unmarshal(body, &ver)
	if ver.Status != "verified" || !ver.ChecksumOK || !ver.RestoreOK || !ver.CheckOK {
		t.Fatalf("unexpected verification result: %+v", ver)
	}
	if restoredSQL != sampleSQL {
		t.Fatalf("restored SQL mismatch: got %q", restoredSQL)
	}
	if !removedContainer {
		t.Fatal("ephemeral verify container was not cleaned up")
	}

	// 5. MCP tools: read token can list, cannot run/verify; exec token can verify!
	makeToken := func(name, level string) string {
		resp, body := e.do(t, "POST", "/api/tokens", map[string]any{"name": name, "level": level}, admin)
		if resp.StatusCode != 201 {
			t.Fatalf("token %s: %d %s", name, resp.StatusCode, body)
		}
		var out struct{ Token string }
		_ = json.Unmarshal(body, &out)
		return out.Token
	}
	readTok := makeToken("bkp-read", "read")
	execTok := makeToken("bkp-exec", "exec")

	mcpCall := func(tok, tool string, args map[string]any) (string, bool) {
		resp, body := e.do(t, "POST", "/mcp", map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args},
		}, nil, "Authorization", "Bearer "+tok)
		if resp.StatusCode != 200 {
			t.Fatalf("mcp %s: %d %s", tool, resp.StatusCode, body)
		}
		var out struct {
			Result struct {
				Content []struct{ Text string } `json:"content"`
				IsError bool                    `json:"isError"`
			} `json:"result"`
		}
		_ = json.Unmarshal(body, &out)
		text := ""
		if len(out.Result.Content) > 0 {
			text = out.Result.Content[0].Text
		}
		return text, out.Result.IsError
	}

	txt, isErr := mcpCall(readTok, "list_backup_jobs", map[string]any{})
	if isErr || !strings.Contains(txt, "prod-pg") {
		t.Fatalf("mcp list_backup_jobs: err=%v txt=%s", isErr, txt)
	}
	txt, isErr = mcpCall(readTok, "list_backups", map[string]any{"job": "prod-pg"})
	if isErr || !strings.Contains(txt, `"pruned"`) || !strings.Contains(txt, `"verified"`) {
		t.Fatalf("mcp list_backups: err=%v txt=%s", isErr, txt)
	}
	if _, isErr := mcpCall(readTok, "verify_backup", map[string]any{"job": "prod-pg"}); !isErr {
		t.Fatal("read-only MCP token must not be allowed to run verify_backup")
	}
	txt, isErr = mcpCall(execTok, "verify_backup", map[string]any{"job": "prod-pg"})
	if isErr || !strings.Contains(txt, `"status":"verified"`) {
		t.Fatalf("exec MCP verify_backup failed: err=%v txt=%s", isErr, txt)
	}
	txt, isErr = mcpCall(readTok, "get_backup_verifications", map[string]any{"job": "prod-pg"})
	if isErr || !strings.Contains(txt, "3") {
		t.Fatalf("mcp get_backup_verifications: err=%v txt=%s", isErr, txt)
	}
}

// TestM6RealDockerPostgresBackupAndVerify runs against the REAL local Docker daemon and real
// postgres:16-alpine containers (source DB + isolated --network none verification container)
// when TEST_REAL_DOCKER=1 is set.
func TestM6RealDockerPostgresBackupAndVerify(t *testing.T) {
	if os.Getenv("TEST_REAL_DOCKER") != "1" {
		t.Skip("set TEST_REAL_DOCKER=1 to run real Docker + PostgreSQL backup & restore verification")
	}
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)

	// Start a real throwaway source PostgreSQL container and seed real tables & rows.
	srcName := fmt.Sprintf("opsgate-src-pg-%d", os.Getpid())
	runDocker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %v failed: %v\n%s", args, err, out)
		}
		return string(out)
	}
	runDocker("run", "-d", "--rm", "--name", srcName,
		"-e", "POSTGRES_USER=appuser",
		"-e", "POSTGRES_PASSWORD=src-db-pass",
		"-e", "POSTGRES_DB=shop",
		"postgres:16-alpine")
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", srcName).Run() })

	// Wait for source PostgreSQL readiness.
	ready := false
	for i := 0; i < 30; i++ {
		if err := exec.Command("docker", "exec", srcName, "pg_isready", "-U", "appuser", "-d", "shop").Run(); err == nil {
			ready = true
			break
		}
		exec.Command("sleep", "1").Run()
	}
	if !ready {
		t.Fatal("source postgres container did not become ready")
	}
	runDocker("exec", srcName, "psql", "-U", "appuser", "-d", "shop", "-c",
		"CREATE TABLE orders (id serial PRIMARY KEY, sku text NOT NULL); INSERT INTO orders (sku) VALUES ('alpha'),('beta'),('gamma'),('delta');")

	// Start an in-process SSH server that executes commands via local /bin/sh against the real Docker daemon.
	sshSrv := sshxtest.Start(t)
	sshSrv.ExecHandler = func(cmd string, stdin io.Reader, stdout, stderr io.Writer) int {
		c := exec.Command("/bin/sh", "-c", cmd)
		c.Stdin = stdin
		c.Stdout = stdout
		c.Stderr = stderr
		err := c.Run()
		if err == nil {
			return 0
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		return 1
	}

	resp, body := e.do(t, "POST", "/api/credentials", map[string]any{
		"name": "real-docker-ssh", "kind": "password", "secret": sshxtest.Password,
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("cred: %d %s", resp.StatusCode, body)
	}
	var cred struct{ ID int64 }
	_ = json.Unmarshal(body, &cred)
	hostID := addTestHost(t, e, admin, "real-docker-host", sshSrv.Addr, cred.ID)

	// Target: local dir
	resp, body = e.do(t, "POST", "/api/backups/targets", map[string]any{
		"name": "real-local", "kind": "local", "config": map[string]any{"path": filepath.Join(t.TempDir(), "bkp")},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("target: %d %s", resp.StatusCode, body)
	}
	var target backup.Target
	_ = json.Unmarshal(body, &target)

	// Create Postgres job + verify with custom check query verifying exact row count = 4!
	resp, body = e.do(t, "POST", "/api/backups/jobs", map[string]any{
		"name":            "real-shop-pg",
		"host_id":         hostID,
		"source_kind":     "postgres",
		"source_config":   map[string]any{"container": srcName, "database": "shop", "username": "appuser"},
		"source_secret":   "src-db-pass",
		"target_id":       target.ID,
		"schedule":        "0 2 * * *",
		"retention_count": 3,
		"encrypt":         true,
		"verify_enabled":  true,
		"verify_host_id":  hostID,
		"verify_schedule": "0 4 * * *",
		"verify_config":   map[string]any{"image": "postgres:16-alpine", "check_query": "SELECT count(*) FROM orders"},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("job: %d %s", resp.StatusCode, body)
	}
	var job backup.Job
	_ = json.Unmarshal(body, &job)

	// 1. Run real encrypted PostgreSQL backup!
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/jobs/%d/run", job.ID), nil, admin)
	if resp.StatusCode != 200 {
		t.Fatalf("real backup run: %d %s", resp.StatusCode, body)
	}
	var run backup.Run
	_ = json.Unmarshal(body, &run)
	if run.Status != "ok" || run.SizeBytes == 0 {
		t.Fatalf("real backup failed: %+v", run)
	}

	// 2. Run REAL isolated Docker restore verification!
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/runs/%d/verify", run.ID), nil, admin)
	if resp.StatusCode != 200 {
		t.Fatalf("real verify: %d %s", resp.StatusCode, body)
	}
	var ver backup.Verification
	_ = json.Unmarshal(body, &ver)
	t.Logf("Real PostgreSQL verification summary: %s\nReport:\n%s", ver.Summary, ver.Report)
	if ver.Status != "verified" || !ver.ChecksumOK || !ver.RestoreOK || !ver.CheckOK {
		t.Fatalf("real verification failed: %+v", ver)
	}
	if !strings.Contains(ver.Summary, "4") {
		t.Fatalf("expected 4 rows verified in summary, got %q", ver.Summary)
	}

	// 3. Also test a REAL directory backup + isolated alpine:3.20 restore verification!
	sampleDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(sampleDir, "app.conf"), []byte("port=8080\n"), 0o644)
	_ = os.WriteFile(filepath.Join(sampleDir, "README.txt"), []byte("opsgate\n"), 0o644)
	resp, body = e.do(t, "POST", "/api/backups/jobs", map[string]any{
		"name":           "real-config-dir",
		"host_id":        hostID,
		"source_kind":    "directory",
		"source_config":  map[string]any{"path": sampleDir},
		"target_id":      target.ID,
		"encrypt":        true,
		"verify_enabled": true,
		"verify_host_id": hostID,
		"verify_config":  map[string]any{"image": "alpine:3.20", "check_path": "app.conf", "min_files": 2},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("dir job: %d %s", resp.StatusCode, body)
	}
	var dirJob backup.Job
	_ = json.Unmarshal(body, &dirJob)
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/jobs/%d/run", dirJob.ID), nil, admin)
	if resp.StatusCode != 200 {
		t.Fatalf("dir backup: %d %s", resp.StatusCode, body)
	}
	var dirRun backup.Run
	_ = json.Unmarshal(body, &dirRun)
	if dirRun.Status != "ok" {
		t.Fatalf("dir backup failed: %+v", dirRun)
	}
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/runs/%d/verify", dirRun.ID), nil, admin)
	if resp.StatusCode != 200 {
		t.Fatalf("dir verify: %d %s", resp.StatusCode, body)
	}
	var dirVer backup.Verification
	_ = json.Unmarshal(body, &dirVer)
	t.Logf("Real Directory verification summary: %s\nReport:\n%s", dirVer.Summary, dirVer.Report)
	if dirVer.Status != "verified" || !dirVer.ChecksumOK || !dirVer.RestoreOK || !dirVer.CheckOK {
		t.Fatalf("real dir verification failed: %+v", dirVer)
	}

	// 4. Also test a REAL Docker volume backup + isolated alpine:3.20 restore verification!
	volName := fmt.Sprintf("opsgate-test-vol-%d", os.Getpid())
	runDocker("volume", "create", volName)
	t.Cleanup(func() { _ = exec.Command("docker", "volume", "rm", "-f", volName).Run() })
	runDocker("run", "--rm", "-v", volName+":/data", "alpine:3.20", "sh", "-c", "echo 'volume-ok' > /data/state.txt")

	resp, body = e.do(t, "POST", "/api/backups/jobs", map[string]any{
		"name":           "real-docker-vol",
		"host_id":        hostID,
		"source_kind":    "docker_volume",
		"source_config":  map[string]any{"volume": volName, "helper_image": "alpine:3.20"},
		"target_id":      target.ID,
		"encrypt":        true,
		"verify_enabled": true,
		"verify_host_id": hostID,
		"verify_config":  map[string]any{"image": "alpine:3.20", "check_path": "state.txt", "min_files": 1},
	}, admin)
	if resp.StatusCode != 201 {
		t.Fatalf("vol job: %d %s", resp.StatusCode, body)
	}
	var volJob backup.Job
	_ = json.Unmarshal(body, &volJob)
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/jobs/%d/run", volJob.ID), nil, admin)
	if resp.StatusCode != 200 {
		t.Fatalf("vol backup: %d %s", resp.StatusCode, body)
	}
	var volRun backup.Run
	_ = json.Unmarshal(body, &volRun)
	if volRun.Status != "ok" {
		t.Fatalf("vol backup failed: %+v", volRun)
	}
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/backups/runs/%d/verify", volRun.ID), nil, admin)
	if resp.StatusCode != 200 {
		t.Fatalf("vol verify: %d %s", resp.StatusCode, body)
	}
	var volVer backup.Verification
	_ = json.Unmarshal(body, &volVer)
	t.Logf("Real Volume verification summary: %s\nReport:\n%s", volVer.Summary, volVer.Report)
	if volVer.Status != "verified" || !volVer.ChecksumOK || !volVer.RestoreOK || !volVer.CheckOK {
		t.Fatalf("real vol verification failed: %+v", volVer)
	}
}
