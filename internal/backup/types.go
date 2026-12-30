package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/docker"
)

const (
	TargetLocal = "local"
	TargetSFTP  = "sftp"
	TargetS3    = "s3"

	SourcePostgres     = "postgres"
	SourceMySQL        = "mysql"
	SourceDockerVolume = "docker_volume"
	SourceDirectory    = "directory"

	RunRunning = "running"
	RunOK      = "ok"
	RunFailed  = "failed"
	RunPruned  = "pruned"

	VerifyRunning  = "running"
	VerifyVerified = "verified"
	VerifyFailed   = "failed"
)

type Target struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Config    json.RawMessage `json:"config"`
	SecretSet bool            `json:"secret_set"`
	CreatedAt time.Time       `json:"created_at"`
}

type LocalTargetConfig struct {
	Path string `json:"path"`
}

type SFTPTargetConfig struct {
	HostID int64  `json:"host_id"`
	Path   string `json:"path"`
}

type S3TargetConfig struct {
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	Prefix      string `json:"prefix,omitempty"`
	AccessKey   string `json:"access_key"`
	PathStyle   bool   `json:"path_style"`
	InsecureTLS bool   `json:"insecure_tls,omitempty"`
}

type SourceConfig struct {
	// Postgres / MySQL
	Container string `json:"container,omitempty"`
	Database  string `json:"database,omitempty"`
	Username  string `json:"username,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`

	// Docker volume
	Volume      string `json:"volume,omitempty"`
	HelperImage string `json:"helper_image,omitempty"`

	// Directory
	Path string `json:"path,omitempty"`
}

type VerifyConfig struct {
	Image      string `json:"image,omitempty"`
	CheckQuery string `json:"check_query,omitempty"`
	MinFiles   *int   `json:"min_files,omitempty"`
	CheckPath  string `json:"check_path,omitempty"`
}

type Job struct {
	ID               int64           `json:"id"`
	Name             string          `json:"name"`
	Enabled          bool            `json:"enabled"`
	HostID           int64           `json:"host_id"`
	HostName         string          `json:"host_name"`
	SourceKind       string          `json:"source_kind"`
	SourceConfig     json.RawMessage `json:"source_config"`
	SourceSecretSet  bool            `json:"source_secret_set"`
	TargetID         int64           `json:"target_id"`
	TargetName       string          `json:"target_name"`
	TargetKind       string          `json:"target_kind"`
	Schedule         string          `json:"schedule"`
	RetentionCount   int             `json:"retention_count"`
	Encrypt          bool            `json:"encrypt"`
	VerifyEnabled    bool            `json:"verify_enabled"`
	VerifyHostID     *int64          `json:"verify_host_id"`
	VerifyHostName   string          `json:"verify_host_name,omitempty"`
	VerifySchedule   string          `json:"verify_schedule"`
	VerifyConfig     json.RawMessage `json:"verify_config"`
	LastBackupAt     *time.Time      `json:"last_backup_at"`
	LastBackupStatus string          `json:"last_backup_status"`
	LastVerifyAt     *time.Time      `json:"last_verify_at"`
	LastVerifyStatus string          `json:"last_verify_status"`
	CreatedAt        time.Time       `json:"created_at"`
}

type Run struct {
	ID               int64      `json:"id"`
	JobID            int64      `json:"job_id"`
	JobName          string     `json:"job_name"`
	SourceKind       string     `json:"source_kind"`
	TargetName       string     `json:"target_name"`
	Trigger          string     `json:"trigger"`
	TriggeredBy      string     `json:"triggered_by"`
	Status           string     `json:"status"`
	StartedAt        time.Time  `json:"started_at"`
	FinishedAt       *time.Time `json:"finished_at"`
	DurationMS       int        `json:"duration_ms"`
	ArtifactKey      string     `json:"artifact_key"`
	SizeBytes        int64      `json:"size_bytes"`
	SHA256           string     `json:"sha256"`
	Encrypted        bool       `json:"encrypted"`
	Error            string     `json:"error,omitempty"`
	LastVerifyStatus string     `json:"last_verify_status"`
	LastVerifiedAt   *time.Time `json:"last_verified_at"`
}

type Verification struct {
	ID             int64      `json:"id"`
	JobID          int64      `json:"job_id"`
	JobName        string     `json:"job_name"`
	RunID          int64      `json:"run_id"`
	VerifyHostID   *int64     `json:"verify_host_id"`
	VerifyHostName string     `json:"verify_host_name"`
	Trigger        string     `json:"trigger"`
	TriggeredBy    string     `json:"triggered_by"`
	Status         string     `json:"status"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	DurationMS     int        `json:"duration_ms"`
	ChecksumOK     bool       `json:"checksum_ok"`
	RestoreOK      bool       `json:"restore_ok"`
	CheckOK        bool       `json:"check_ok"`
	Summary        string     `json:"summary"`
	Report         string     `json:"report"`
	Error          string     `json:"error,omitempty"`
}

var (
	identRe  = regexp.MustCompile(`^[a-zA-Z0-9_.][a-zA-Z0-9_.-]{0,63}$`)
	hostRe   = regexp.MustCompile(`^[a-zA-Z0-9.:][a-zA-Z0-9._:-]{0,127}$`)
	imageRe  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/:@-]{0,200}$`)
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

func ValidateTarget(name, kind string, rawCfg json.RawMessage, secret string, isUpdate bool) (json.RawMessage, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return nil, errors.New("name must be 1-100 characters")
	}
	switch kind {
	case TargetLocal:
		var c LocalTargetConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, errors.New("invalid local target config")
		}
		c.Path = strings.TrimSpace(c.Path)
		if c.Path == "" || len(c.Path) > 512 || strings.ContainsRune(c.Path, 0) {
			return nil, errors.New("local path is required")
		}
		if strings.Contains(c.Path, "..") {
			return nil, errors.New("local path must not contain ..")
		}
		c.Path = path.Clean(c.Path)
		b, _ := json.Marshal(c)
		return b, nil

	case TargetSFTP:
		var c SFTPTargetConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, errors.New("invalid sftp target config")
		}
		if c.HostID <= 0 {
			return nil, errors.New("sftp target requires host_id")
		}
		c.Path = strings.TrimSpace(c.Path)
		if !strings.HasPrefix(c.Path, "/") || len(c.Path) > 512 || strings.ContainsRune(c.Path, 0) || strings.Contains(c.Path, "..") {
			return nil, errors.New("sftp path must be an absolute path without ..")
		}
		c.Path = path.Clean(c.Path)
		b, _ := json.Marshal(c)
		return b, nil

	case TargetS3:
		var c S3TargetConfig
		if err := json.Unmarshal(rawCfg, &c); err != nil {
			return nil, errors.New("invalid s3 target config")
		}
		c.Endpoint = strings.TrimSpace(c.Endpoint)
		u, err := url.Parse(c.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, errors.New("s3 endpoint must be a valid http(s) URL")
		}
		c.Bucket = strings.TrimSpace(c.Bucket)
		if !bucketRe.MatchString(c.Bucket) {
			return nil, errors.New("invalid s3 bucket name")
		}
		c.Region = strings.TrimSpace(c.Region)
		if c.Region == "" {
			c.Region = "us-east-1"
		}
		if !regionRe.MatchString(c.Region) {
			return nil, errors.New("invalid s3 region")
		}
		c.Prefix = strings.Trim(strings.TrimSpace(c.Prefix), "/")
		if strings.Contains(c.Prefix, "..") || strings.ContainsRune(c.Prefix, 0) {
			return nil, errors.New("invalid s3 prefix")
		}
		c.AccessKey = strings.TrimSpace(c.AccessKey)
		if c.AccessKey == "" {
			return nil, errors.New("s3 access_key is required")
		}
		if !isUpdate && secret == "" {
			return nil, errors.New("s3 secret_key is required")
		}
		b, _ := json.Marshal(c)
		return b, nil

	default:
		return nil, errors.New("kind must be local, sftp or s3")
	}
}

type JobInput struct {
	Name           string          `json:"name"`
	Enabled        *bool           `json:"enabled"`
	HostID         int64           `json:"host_id"`
	SourceKind     string          `json:"source_kind"`
	SourceConfig   json.RawMessage `json:"source_config"`
	SourceSecret   string          `json:"source_secret"`
	ClearSecret    bool            `json:"clear_secret"`
	TargetID       int64           `json:"target_id"`
	Schedule       string          `json:"schedule"`
	RetentionCount int             `json:"retention_count"`
	Encrypt        *bool           `json:"encrypt"`
	VerifyEnabled  bool            `json:"verify_enabled"`
	VerifyHostID   *int64          `json:"verify_host_id"`
	VerifySchedule string          `json:"verify_schedule"`
	VerifyConfig   json.RawMessage `json:"verify_config"`
}

func ValidateJob(in *JobInput) (srcJSON, verifyJSON json.RawMessage, enabled, encrypt bool, err error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return nil, nil, false, false, errors.New("name must be 1-100 characters")
	}
	if in.HostID <= 0 {
		return nil, nil, false, false, errors.New("host_id is required")
	}
	if in.TargetID <= 0 {
		return nil, nil, false, false, errors.New("target_id is required")
	}
	enabled = true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	encrypt = true
	if in.Encrypt != nil {
		encrypt = *in.Encrypt
	}
	if in.RetentionCount == 0 {
		in.RetentionCount = 7
	}
	if in.RetentionCount < 1 || in.RetentionCount > 365 {
		return nil, nil, false, false, errors.New("retention_count must be between 1 and 365")
	}
	in.Schedule = strings.TrimSpace(in.Schedule)
	if in.Schedule != "" {
		if _, err := ParseCron(in.Schedule); err != nil {
			return nil, nil, false, false, fmt.Errorf("schedule: %w", err)
		}
	}
	in.VerifySchedule = strings.TrimSpace(in.VerifySchedule)
	if in.VerifySchedule != "" {
		if _, err := ParseCron(in.VerifySchedule); err != nil {
			return nil, nil, false, false, fmt.Errorf("verify_schedule: %w", err)
		}
	}

	var sc SourceConfig
	if len(in.SourceConfig) > 0 {
		if err := json.Unmarshal(in.SourceConfig, &sc); err != nil {
			return nil, nil, false, false, errors.New("invalid source_config")
		}
	}
	switch in.SourceKind {
	case SourcePostgres:
		if sc.Username == "" {
			sc.Username = "postgres"
		}
		if !identRe.MatchString(sc.Database) {
			return nil, nil, false, false, errors.New("postgres database name is required (letters, digits, _, ., -)")
		}
		if !identRe.MatchString(sc.Username) {
			return nil, nil, false, false, errors.New("invalid postgres username")
		}
		if sc.Container != "" && !docker.ValidName(sc.Container) {
			return nil, nil, false, false, errors.New("invalid container name")
		}
		if sc.Host != "" && !hostRe.MatchString(sc.Host) {
			return nil, nil, false, false, errors.New("invalid database host")
		}
		if sc.Port < 0 || sc.Port > 65535 {
			return nil, nil, false, false, errors.New("invalid database port")
		}
	case SourceMySQL:
		if sc.Username == "" {
			sc.Username = "root"
		}
		if !identRe.MatchString(sc.Database) {
			return nil, nil, false, false, errors.New("mysql database name is required (letters, digits, _, ., -)")
		}
		if !identRe.MatchString(sc.Username) {
			return nil, nil, false, false, errors.New("invalid mysql username")
		}
		if sc.Container != "" && !docker.ValidName(sc.Container) {
			return nil, nil, false, false, errors.New("invalid container name")
		}
		if sc.Host != "" && !hostRe.MatchString(sc.Host) {
			return nil, nil, false, false, errors.New("invalid database host")
		}
		if sc.Port < 0 || sc.Port > 65535 {
			return nil, nil, false, false, errors.New("invalid database port")
		}
	case SourceDockerVolume:
		if !docker.ValidName(sc.Volume) {
			return nil, nil, false, false, errors.New("valid docker volume name is required")
		}
		if sc.HelperImage == "" {
			sc.HelperImage = "alpine:3.20"
		}
		if !imageRe.MatchString(sc.HelperImage) {
			return nil, nil, false, false, errors.New("invalid helper_image")
		}
	case SourceDirectory:
		sc.Path = strings.TrimSpace(sc.Path)
		if !strings.HasPrefix(sc.Path, "/") || len(sc.Path) > 1024 || strings.ContainsRune(sc.Path, 0) || strings.Contains(sc.Path, "\n") || strings.Contains(sc.Path, "..") {
			return nil, nil, false, false, errors.New("directory path must be an absolute path without ..")
		}
		sc.Path = path.Clean(sc.Path)
	default:
		return nil, nil, false, false, errors.New("source_kind must be postgres, mysql, docker_volume or directory")
	}

	var vc VerifyConfig
	if len(in.VerifyConfig) > 0 {
		if err := json.Unmarshal(in.VerifyConfig, &vc); err != nil {
			return nil, nil, false, false, errors.New("invalid verify_config")
		}
	}
	vc.Image = strings.TrimSpace(vc.Image)
	if vc.Image != "" && !imageRe.MatchString(vc.Image) {
		return nil, nil, false, false, errors.New("invalid verify image")
	}
	vc.CheckQuery = strings.TrimSpace(vc.CheckQuery)
	if len(vc.CheckQuery) > 1000 || strings.ContainsRune(vc.CheckQuery, 0) {
		return nil, nil, false, false, errors.New("check_query must be at most 1000 characters")
	}
	if vc.MinFiles != nil && *vc.MinFiles < 0 {
		return nil, nil, false, false, errors.New("min_files must be >= 0")
	}
	vc.CheckPath = strings.TrimSpace(vc.CheckPath)
	if vc.CheckPath != "" {
		if strings.HasPrefix(vc.CheckPath, "/") || strings.Contains(vc.CheckPath, "..") || strings.ContainsRune(vc.CheckPath, 0) || strings.Contains(vc.CheckPath, "\n") {
			return nil, nil, false, false, errors.New("check_path must be a relative path without ..")
		}
		vc.CheckPath = path.Clean(vc.CheckPath)
	}
	if in.VerifyEnabled && (in.VerifyHostID == nil || *in.VerifyHostID <= 0) {
		return nil, nil, false, false, errors.New("verify_host_id is required when restore verification is enabled")
	}

	srcJSON, _ = json.Marshal(sc)
	verifyJSON, _ = json.Marshal(vc)
	return srcJSON, verifyJSON, enabled, encrypt, nil
}

// DefaultVerifyImage returns the default Docker image used to test-restore a given source kind.
func DefaultVerifyImage(kind string) string {
	switch kind {
	case SourcePostgres:
		return "postgres:18-alpine"
	case SourceMySQL:
		return "mariadb:11"
	default:
		return "alpine:3.20"
	}
}

// ShellQuote wraps s in POSIX single quotes, escaping embedded single quotes safely.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// BuildDumpCommand constructs the SSH command and optional stdin (password on line 1, never in argv)
// to stream a backup of the given source. Returns (command, stdin, needsGzipOnServer, fileExtension, error).
func BuildDumpCommand(kind string, sc SourceConfig, secret string) (cmd, stdin string, gzipLocally bool, ext string, err error) {
	switch kind {
	case SourcePostgres:
		args := []string{"pg_dump", "--no-owner", "--no-acl", "-U", ShellQuote(sc.Username), "-d", ShellQuote(sc.Database)}
		if sc.Host != "" {
			args = append(args, "-h", ShellQuote(sc.Host))
		}
		if sc.Port > 0 {
			args = append(args, "-p", fmt.Sprintf("%d", sc.Port))
		}
		pgCmd := strings.Join(args, " ")
		if sc.Container != "" {
			if secret != "" {
				return fmt.Sprintf("IFS= read -r PGPASSWORD; export PGPASSWORD; exec docker exec -e PGPASSWORD %s %s", ShellQuote(sc.Container), pgCmd), secret + "\n", true, ".sql.gz", nil
			}
			return fmt.Sprintf("docker exec %s %s", ShellQuote(sc.Container), pgCmd), "", true, ".sql.gz", nil
		}
		if secret != "" {
			return fmt.Sprintf("IFS= read -r PGPASSWORD; export PGPASSWORD; exec %s", pgCmd), secret + "\n", true, ".sql.gz", nil
		}
		return pgCmd, "", true, ".sql.gz", nil

	case SourceMySQL:
		args := []string{"--single-transaction", "--routines", "--triggers", "-u", ShellQuote(sc.Username)}
		if sc.Host != "" {
			args = append(args, "-h", ShellQuote(sc.Host))
		}
		if sc.Port > 0 {
			args = append(args, "-P", fmt.Sprintf("%d", sc.Port))
		}
		args = append(args, "--", ShellQuote(sc.Database))
		dumpArgs := strings.Join(args, " ")
		// Support both mysqldump and mariadb-dump transparently.
		runner := fmt.Sprintf("if command -v mysqldump >/dev/null 2>&1; then exec mysqldump %s; else exec mariadb-dump %s; fi", dumpArgs, dumpArgs)
		if sc.Container != "" {
			if secret != "" {
				return fmt.Sprintf("IFS= read -r MYSQL_PWD; export MYSQL_PWD; exec docker exec -e MYSQL_PWD %s sh -c %s", ShellQuote(sc.Container), ShellQuote(runner)), secret + "\n", true, ".sql.gz", nil
			}
			return fmt.Sprintf("docker exec %s sh -c %s", ShellQuote(sc.Container), ShellQuote(runner)), "", true, ".sql.gz", nil
		}
		if secret != "" {
			return fmt.Sprintf("IFS= read -r MYSQL_PWD; export MYSQL_PWD; %s", runner), secret + "\n", true, ".sql.gz", nil
		}
		return runner, "", true, ".sql.gz", nil

	case SourceDockerVolume:
		img := sc.HelperImage
		if img == "" {
			img = "alpine:3.20"
		}
		return fmt.Sprintf("docker run --rm --network none -v %s:/src:ro %s tar -czf - -C /src .", ShellQuote(sc.Volume), ShellQuote(img)), "", false, ".tar.gz", nil

	case SourceDirectory:
		return fmt.Sprintf("tar -czf - -C %s .", ShellQuote(sc.Path)), "", false, ".tar.gz", nil

	default:
		return "", "", false, "", fmt.Errorf("unsupported source kind %q", kind)
	}
}
