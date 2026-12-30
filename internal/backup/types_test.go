package backup

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateTargetAndJob(t *testing.T) {
	if _, err := ValidateTarget("local-main", TargetLocal, json.RawMessage(`{"path":"/data/bkp"}`), "", false); err != nil {
		t.Fatalf("valid local: %v", err)
	}
	if _, err := ValidateTarget("bad", TargetLocal, json.RawMessage(`{"path":"/data/../etc"}`), "", false); err == nil {
		t.Fatal("path traversal must fail")
	}
	if _, err := ValidateTarget("s3-main", TargetS3, json.RawMessage(`{"endpoint":"https://s3.example.com","bucket":"opsgate-1","access_key":"AK"}`), "", false); err == nil {
		t.Fatal("missing s3 secret must fail on create")
	}
	if _, err := ValidateTarget("s3-main", TargetS3, json.RawMessage(`{"endpoint":"https://s3.example.com","bucket":"opsgate-1","access_key":"AK"}`), "", true); err != nil {
		t.Fatalf("update without secret should succeed: %v", err)
	}

	hid := int64(2)
	in := &JobInput{
		Name:           "pg-prod",
		HostID:         1,
		TargetID:       1,
		SourceKind:     SourcePostgres,
		SourceConfig:   json.RawMessage(`{"container":"db-1","database":"opsgate","username":"opsgate"}`),
		Schedule:       "0 2 * * *",
		VerifyEnabled:  true,
		VerifyHostID:   &hid,
		VerifySchedule: "0 4 * * 0",
		VerifyConfig:   json.RawMessage(`{"image":"postgres:16-alpine","check_query":"SELECT count(*) FROM users"}`),
	}
	if _, _, enabled, encrypt, err := ValidateJob(in); err != nil || !enabled || !encrypt {
		t.Fatalf("valid job failed: err=%v enabled=%v encrypt=%v", err, enabled, encrypt)
	}

	// Verify enabled without verify_host_id must fail
	in.VerifyHostID = nil
	if _, _, _, _, err := ValidateJob(in); err == nil {
		t.Fatal("verify_enabled without verify_host_id must fail")
	}
}

func TestBuildDumpCommandDoesNotEmbedPasswordInCommand(t *testing.T) {
	cmd, stdin, gzipLoc, ext, err := BuildDumpCommand(SourcePostgres, SourceConfig{
		Container: "opsgate-db-1",
		Database:  "opsgate",
		Username:  "opsgate",
	}, "super-secret-pw")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cmd, "super-secret-pw") || strings.Contains(cmd, `PGPASSWORD="$pw"`) {
		t.Fatalf("password leaked into command string or docker exec argv: %s", cmd)
	}
	if !strings.Contains(cmd, "export PGPASSWORD; exec docker exec -e PGPASSWORD ") {
		t.Fatalf("expected env-forwarded PGPASSWORD without value in argv: %s", cmd)
	}
	if stdin != "super-secret-pw\n" || !gzipLoc || ext != ".sql.gz" {
		t.Fatalf("unexpected outputs: stdin=%q gzip=%v ext=%q", stdin, gzipLoc, ext)
	}

	// MySQL: leading hyphen DB name must be rejected, and container secret must not be in argv.
	bad := &JobInput{
		Name:         "bad-mysql",
		HostID:       1,
		TargetID:     1,
		SourceKind:   SourceMySQL,
		SourceConfig: json.RawMessage(`{"database":"--all-databases","username":"root"}`),
	}
	if _, _, _, _, err := ValidateJob(bad); err == nil {
		t.Fatal("leading-hyphen database name must be rejected")
	}
	mcmd, _, _, _, err := BuildDumpCommand(SourceMySQL, SourceConfig{
		Container: "mysql-1",
		Database:  "appdb",
		Username:  "root",
	}, "mysql-pw")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mcmd, "mysql-pw") || strings.Contains(mcmd, `MYSQL_PWD="$pw"`) || !strings.Contains(mcmd, ` -- '\''appdb'\''`) {
		t.Fatalf("unsafe mysql dump command: %s", mcmd)
	}
}
