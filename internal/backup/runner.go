package backup

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/sshx"
	"golang.org/x/crypto/ssh"
)

const (
	backupTimeout    = 30 * time.Minute
	verifyTimeout    = 15 * time.Minute
	maxReportLen     = 32 << 10
	schedulerTick    = 30 * time.Second
)

// Runner executes backup jobs, retention pruning, automated restore verification,
// and the independent background scheduler for both backups and verifications.
type Runner struct {
	Store     *Store
	Audit     *audit.Log
	Log       *slog.Logger
	DialHost  DialHostFunc
	BackupKey []byte // 32-byte key derived from MasterKey ("opsgate/backups/v1")
	DataDir   string
	OnFailure func(ctx context.Context, title, message string) // optional hook (e.g. unified monitor notifications)

	mu            sync.Mutex
	runningBackup map[int64]bool
	runningVerify map[int64]bool
}

func NewRunner(store *Store, aud *audit.Log, log *slog.Logger, dial DialHostFunc, backupKey []byte, dataDir string) *Runner {
	return &Runner{
		Store:         store,
		Audit:         aud,
		Log:           log,
		DialHost:      dial,
		BackupKey:     backupKey,
		DataDir:       dataDir,
		runningBackup: map[int64]bool{},
		runningVerify: map[int64]bool{},
	}
}

func (r *Runner) tryLock(m map[int64]bool, id int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m[id] {
		return false
	}
	m[id] = true
	return true
}

func (r *Runner) unlock(m map[int64]bool, id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(m, id)
}

func (r *Runner) tempDir() (string, error) {
	dir := filepath.Join(r.DataDir, "backups", ".tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func (r *Runner) auditEvent(ctx context.Context, actor, action, target, outcome string, detail map[string]any) {
	if r.Audit == nil {
		return
	}
	if actor == "" {
		actor = "scheduler"
	}
	if err := r.Audit.Write(ctx, audit.Entry{Actor: actor, Action: action, Target: target, Outcome: outcome, Detail: detail}); err != nil && r.Log != nil {
		r.Log.Error("backup audit write failed", "action", action, "error", err)
	}
}

// TestTarget checks connectivity and write access for a storage target.
func (r *Runner) TestTarget(ctx context.Context, targetID int64) error {
	t, secret, err := r.Store.GetTarget(ctx, targetID)
	if err != nil {
		return err
	}
	st, err := OpenStorage(t, secret, r.DataDir, r.DialHost)
	if err != nil {
		return err
	}
	return st.Test(ctx)
}

// RunBackup executes a backup job immediately, uploads the (optionally encrypted) archive,
// records its SHA-256 checksum, and applies the job's retention policy.
func (r *Runner) RunBackup(ctx context.Context, jobID int64, trigger, actor string) (Run, error) {
	if !r.tryLock(r.runningBackup, jobID) {
		return Run{}, errors.New("a backup is already running for this job")
	}
	defer r.unlock(r.runningBackup, jobID)

	job, err := r.Store.GetJob(ctx, jobID)
	if err != nil {
		return Run{}, err
	}
	target, targetSecret, err := r.Store.GetTarget(ctx, job.TargetID)
	if err != nil {
		return Run{}, err
	}
	sourceSecret, err := r.Store.JobSourceSecret(ctx, job.ID)
	if err != nil {
		return Run{}, err
	}
	st, err := OpenStorage(target, targetSecret, r.DataDir, r.DialHost)
	if err != nil {
		return Run{}, err
	}
	var sc SourceConfig
	if err := json.Unmarshal(job.SourceConfig, &sc); err != nil {
		return Run{}, fmt.Errorf("invalid source config: %w", err)
	}
	cmd, stdin, gzipLoc, ext, err := BuildDumpCommand(job.SourceKind, sc, sourceSecret)
	if err != nil {
		return Run{}, err
	}

	runID, err := r.Store.CreateRun(ctx, job.ID, trigger, actor, job.Encrypt)
	if err != nil {
		return Run{}, err
	}
	start := time.Now()
	bCtx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()

	finishFail := func(cause error) (Run, error) {
		msg := clipStr(cause.Error(), 2000)
		dur := int(time.Since(start).Milliseconds())
		_ = r.Store.FinishRun(context.WithoutCancel(ctx), runID, job.ID, RunFailed, dur, "", 0, "", msg)
		r.auditEvent(context.WithoutCancel(ctx), actor, "backup.run", job.Name, audit.OutcomeError, map[string]any{"job_id": job.ID, "run_id": runID, "trigger": trigger, "error": msg})
		if r.OnFailure != nil {
			go r.OnFailure(context.Background(), fmt.Sprintf("Backup failed: %s", job.Name), fmt.Sprintf("Job %q (host %s) failed: %s", job.Name, job.HostName, msg))
		}
		run, gErr := r.Store.GetRun(context.WithoutCancel(ctx), runID)
		if gErr != nil {
			return Run{ID: runID, JobID: job.ID, Status: RunFailed, Error: msg}, cause
		}
		return run, nil
	}

	// 1. Stream backup payload from source host over SSH into a temporary file, computing SHA-256.
	tmpDir, err := r.tempDir()
	if err != nil {
		return finishFail(err)
	}
	plainFile, err := os.CreateTemp(tmpDir, "bkp-plain-*")
	if err != nil {
		return finishFail(err)
	}
	defer func() {
		_ = plainFile.Close()
		_ = os.Remove(plainFile.Name())
	}()

	sshClient, _, err := r.DialHost(bCtx, job.HostID)
	if err != nil {
		return finishFail(fmt.Errorf("connect to source host: %w", err))
	}
	defer sshClient.Close()

	hasher := sha256.New()
	plainOut := io.MultiWriter(plainFile, hasher)
	var streamDst io.Writer = plainOut
	var gz *gzip.Writer
	if gzipLoc {
		gz = gzip.NewWriter(plainOut)
		streamDst = gz
	}

	res, err := sshx.StreamOut(bCtx, sshClient, cmd, stdin, streamDst)
	if gz != nil {
		if cErr := gz.Close(); cErr != nil && err == nil {
			err = cErr
		}
	}
	if err != nil {
		return finishFail(fmt.Errorf("stream backup from host: %w", err))
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = fmt.Sprintf("exit code %d", res.ExitCode)
		}
		return finishFail(fmt.Errorf("source dump failed: %s", detail))
	}
	shaHex := hex.EncodeToString(hasher.Sum(nil))
	plainInfo, err := plainFile.Stat()
	if err != nil {
		return finishFail(err)
	}
	if plainInfo.Size() == 0 {
		return finishFail(errors.New("backup dump produced 0 bytes"))
	}

	// 2. Optionally encrypt the archive with OGBK1 streaming AES-256-GCM.
	uploadFile := plainFile
	uploadSize := plainInfo.Size()
	keySuffix := ext
	if job.Encrypt {
		if _, err := plainFile.Seek(0, io.SeekStart); err != nil {
			return finishFail(err)
		}
		encFile, err := os.CreateTemp(tmpDir, "bkp-enc-*")
		if err != nil {
			return finishFail(err)
		}
		defer func() {
			_ = encFile.Close()
			_ = os.Remove(encFile.Name())
		}()
		_, cBytes, err := EncryptStream(r.BackupKey, plainFile, encFile)
		if err != nil {
			return finishFail(fmt.Errorf("encrypt archive: %w", err))
		}
		uploadFile = encFile
		uploadSize = cBytes
		keySuffix += ".enc"
	}

	// 3. Upload artifact to destination target.
	artifactKey := fmt.Sprintf("job-%d/%s-run%d%s", job.ID, start.UTC().Format("20060102T150405Z"), runID, keySuffix)
	if err := st.Put(bCtx, artifactKey, uploadFile, uploadSize); err != nil {
		return finishFail(fmt.Errorf("upload to %s target: %w", target.Kind, err))
	}

	dur := int(time.Since(start).Milliseconds())
	if err := r.Store.FinishRun(context.WithoutCancel(ctx), runID, job.ID, RunOK, dur, artifactKey, uploadSize, shaHex, ""); err != nil {
		return Run{}, err
	}

	// 4. Apply retention policy (best effort: failures logged & audited without failing the backup).
	pruned := r.applyRetention(context.WithoutCancel(ctx), job, st, actor)

	r.auditEvent(context.WithoutCancel(ctx), actor, "backup.run", job.Name, audit.OutcomeOK, map[string]any{
		"job_id": job.ID, "run_id": runID, "trigger": trigger, "size_bytes": uploadSize,
		"encrypted": job.Encrypt, "pruned": pruned, "duration_ms": dur,
	})
	return r.Store.GetRun(context.WithoutCancel(ctx), runID)
}

func (r *Runner) applyRetention(ctx context.Context, job Job, st Storage, actor string) int {
	excess, err := r.Store.ExcessOKRuns(ctx, job.ID, job.RetentionCount)
	if err != nil || len(excess) == 0 {
		return 0
	}
	pruned := 0
	for _, old := range excess {
		if old.ArtifactKey != "" {
			if err := st.Delete(ctx, old.ArtifactKey); err != nil {
				if r.Log != nil {
					r.Log.Warn("retention delete failed", "job", job.Name, "run_id", old.ID, "error", err)
				}
				continue
			}
		}
		if err := r.Store.MarkRunPruned(ctx, old.ID); err == nil {
			pruned++
		}
	}
	if pruned > 0 {
		r.auditEvent(ctx, actor, "backup.prune", job.Name, audit.OutcomeOK, map[string]any{"job_id": job.ID, "pruned": pruned, "keep": job.RetentionCount})
	}
	return pruned
}

// VerifyRun downloads a backup artifact, decrypts & verifies its SHA-256 checksum, then restores it
// inside an isolated (--network none) ephemeral Docker container on the job's dedicated verification
// host and runs an integrity check (SQL query or archive extraction check).
func (r *Runner) VerifyRun(ctx context.Context, runID int64, trigger, actor string) (Verification, error) {
	run, err := r.Store.GetRun(ctx, runID)
	if err != nil {
		return Verification{}, err
	}
	if run.Status != RunOK {
		return Verification{}, fmt.Errorf("backup run #%d has status %q and cannot be verified", run.ID, run.Status)
	}
	job, err := r.Store.GetJob(ctx, run.JobID)
	if err != nil {
		return Verification{}, err
	}
	if job.VerifyHostID == nil || *job.VerifyHostID <= 0 {
		return Verification{}, errors.New("configure a dedicated verification Docker host on this backup job first")
	}
	if !r.tryLock(r.runningVerify, job.ID) {
		return Verification{}, errors.New("a restore verification is already running for this job")
	}
	defer r.unlock(r.runningVerify, job.ID)

	target, targetSecret, err := r.Store.GetTarget(ctx, job.TargetID)
	if err != nil {
		return Verification{}, err
	}
	st, err := OpenStorage(target, targetSecret, r.DataDir, r.DialHost)
	if err != nil {
		return Verification{}, err
	}
	var vc VerifyConfig
	if len(job.VerifyConfig) > 0 {
		_ = json.Unmarshal(job.VerifyConfig, &vc)
	}
	image := vc.Image
	if image == "" {
		image = DefaultVerifyImage(job.SourceKind)
	}

	verID, err := r.Store.CreateVerification(ctx, job.ID, run.ID, job.VerifyHostID, job.VerifyHostName, trigger, actor)
	if err != nil {
		return Verification{}, err
	}

	start := time.Now()
	vCtx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()

	var rep strings.Builder
	logStep := func(format string, args ...any) {
		fmt.Fprintf(&rep, "[%s] %s\n", time.Now().UTC().Format("15:04:05"), fmt.Sprintf(format, args...))
	}
	checksumOK, restoreOK, checkOK := false, false, false

	finish := func(status, summary string, cause error) (Verification, error) {
		errMsg := ""
		outcome := audit.OutcomeOK
		if cause != nil {
			errMsg = clipStr(cause.Error(), 2000)
			logStep("ERROR: %s", errMsg)
			outcome = audit.OutcomeError
		}
		dur := int(time.Since(start).Milliseconds())
		_ = r.Store.FinishVerification(context.WithoutCancel(ctx), verID, job.ID, run.ID, status, dur, checksumOK, restoreOK, checkOK, summary, clipStr(rep.String(), maxReportLen), errMsg)
		r.auditEvent(context.WithoutCancel(ctx), actor, "backup.verify", job.Name, outcome, map[string]any{
			"job_id": job.ID, "run_id": run.ID, "verification_id": verID, "trigger": trigger,
			"status": status, "checksum_ok": checksumOK, "restore_ok": restoreOK, "check_ok": checkOK,
			"verify_host": job.VerifyHostName, "duration_ms": dur, "error": errMsg,
		})
		if status == VerifyFailed && r.OnFailure != nil {
			detail := summary
			if errMsg != "" {
				detail += " — " + errMsg
			}
			go r.OnFailure(context.Background(), fmt.Sprintf("Restore verification failed: %s", job.Name), fmt.Sprintf("Run #%d of job %q failed restore verification: %s", run.ID, job.Name, detail))
		}
		v, gErr := r.Store.GetVerification(context.WithoutCancel(ctx), verID)
		if gErr != nil {
			return Verification{ID: verID, JobID: job.ID, RunID: run.ID, Status: status, Summary: summary, Error: errMsg}, nil
		}
		return v, nil
	}

	// 1. Download artifact from storage.
	tmpDir, err := r.tempDir()
	if err != nil {
		return finish(VerifyFailed, "Could not prepare temporary workspace", err)
	}
	rawFile, err := os.CreateTemp(tmpDir, "verify-raw-*")
	if err != nil {
		return finish(VerifyFailed, "Could not prepare temporary download file", err)
	}
	defer func() {
		_ = rawFile.Close()
		_ = os.Remove(rawFile.Name())
	}()

	logStep("Downloading %s from %s target %q", run.ArtifactKey, target.Kind, target.Name)
	if err := st.Get(vCtx, run.ArtifactKey, rawFile); err != nil {
		return finish(VerifyFailed, "Failed to download backup artifact", err)
	}
	if _, err := rawFile.Seek(0, io.SeekStart); err != nil {
		return finish(VerifyFailed, "Failed to read downloaded artifact", err)
	}

	// 2. Decrypt (if encrypted) and verify SHA-256 checksum against recorded digest.
	plainFile := rawFile
	hasher := sha256.New()
	if run.Encrypted {
		logStep("Decrypting archive (OGBK1 AES-256-GCM)")
		decFile, err := os.CreateTemp(tmpDir, "verify-dec-*")
		if err != nil {
			return finish(VerifyFailed, "Could not prepare decrypted file", err)
		}
		defer func() {
			_ = decFile.Close()
			_ = os.Remove(decFile.Name())
		}()
		n, err := DecryptStream(r.BackupKey, rawFile, io.MultiWriter(decFile, hasher))
		if err != nil {
			return finish(VerifyFailed, "Decryption failed (corrupted or wrong key)", err)
		}
		logStep("Decrypted %d bytes", n)
		plainFile = decFile
	} else {
		if _, err := io.Copy(hasher, rawFile); err != nil {
			return finish(VerifyFailed, "Failed to hash archive", err)
		}
	}
	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if run.SHA256 != "" && gotSHA != run.SHA256 {
		return finish(VerifyFailed, "SHA-256 checksum mismatch", fmt.Errorf("expected %s, got %s", run.SHA256, gotSHA))
	}
	checksumOK = true
	logStep("SHA-256 checksum verified (%s)", gotSHA[:16]+"…")

	if _, err := plainFile.Seek(0, io.SeekStart); err != nil {
		return finish(VerifyFailed, "Could not rewind archive", err)
	}

	// 3. Connect to dedicated Docker verification host via SSH.
	logStep("Connecting to verification Docker host %q", job.VerifyHostName)
	sshClient, _, err := r.DialHost(vCtx, *job.VerifyHostID)
	if err != nil {
		return finish(VerifyFailed, "Could not connect to verification host", err)
	}
	defer sshClient.Close()

	randBytes := make([]byte, 4)
	_, _ = rand.Read(randBytes)
	containerName := fmt.Sprintf("opsgate-verify-%d-%s", run.ID, hex.EncodeToString(randBytes))

	// Always clean up ephemeral container even if verification fails or times out.
	defer func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cleanCancel()
		_, _ = sshx.Run(cleanCtx, sshClient, "docker rm -f "+ShellQuote(containerName)+" >/dev/null 2>&1 || true")
	}()

	// 4. Execute isolated restore and integrity check by source kind.
	var summary string
	switch job.SourceKind {
	case SourcePostgres:
		summary, restoreOK, checkOK, err = r.verifyPostgres(vCtx, sshClient, containerName, image, plainFile, vc, logStep)
	case SourceMySQL:
		summary, restoreOK, checkOK, err = r.verifyMySQL(vCtx, sshClient, containerName, image, plainFile, vc, logStep)
	case SourceDockerVolume, SourceDirectory:
		summary, restoreOK, checkOK, err = r.verifyArchive(vCtx, sshClient, containerName, image, plainFile, vc, logStep)
	default:
		err = fmt.Errorf("unsupported source kind %q", job.SourceKind)
	}
	if err != nil {
		return finish(VerifyFailed, summary, err)
	}
	logStep("Verification succeeded: %s", summary)
	return finish(VerifyVerified, summary, nil)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (r *Runner) verifyPostgres(ctx context.Context, client *ssh.Client, cname, image string, gzFile *os.File, vc VerifyConfig, logStep func(string, ...any)) (summary string, restoreOK, checkOK bool, err error) {
	pw := randomHex(16)
	logStep("Starting isolated container %s (%s, --network none)", cname, image)
	runCmd := fmt.Sprintf("docker run -d --rm --network none --name %s -e POSTGRES_PASSWORD=%s -e POSTGRES_DB=verify_db %s",
		ShellQuote(cname), ShellQuote(pw), ShellQuote(image))
	res, err := sshx.Run(ctx, client, runCmd)
	if err != nil {
		return "Failed to start PostgreSQL verify container", false, false, err
	}
	if res.ExitCode != 0 {
		return "Failed to start PostgreSQL verify container", false, false, errors.New(firstErr(res))
	}

	// Wait until PostgreSQL accepts connections inside the container.
	ready := false
	for i := 0; i < 45; i++ {
		chk, cErr := sshx.Run(ctx, client, fmt.Sprintf("docker exec %s pg_isready -U postgres -d verify_db", ShellQuote(cname)))
		if cErr == nil && chk.ExitCode == 0 {
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			return "Timed out waiting for PostgreSQL container", false, false, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if !ready {
		return "PostgreSQL container did not become ready within 45s", false, false, errors.New("pg_isready timed out")
	}
	logStep("PostgreSQL container ready; streaming SQL restore")

	gzr, err := gzip.NewReader(gzFile)
	if err != nil {
		return "Archive is not valid gzip", false, false, err
	}
	defer gzr.Close()

	restoreCmd := fmt.Sprintf("docker exec -i %s psql -v ON_ERROR_STOP=1 -U postgres -d verify_db", ShellQuote(cname))
	res, err = sshx.StreamIn(ctx, client, restoreCmd, gzr)
	if err != nil {
		return "SQL restore failed", false, false, err
	}
	if res.ExitCode != 0 {
		return "SQL restore returned errors", false, false, errors.New(firstErr(res))
	}
	restoreOK = true
	logStep("SQL restore completed cleanly")

	query := vc.CheckQuery
	if query == "" {
		query = "SELECT count(*) FROM information_schema.tables WHERE table_schema NOT IN ('pg_catalog','information_schema')"
	}
	logStep("Running integrity check query: %s", query)
	qCmd := fmt.Sprintf("docker exec %s psql -tA -v ON_ERROR_STOP=1 -U postgres -d verify_db -c %s", ShellQuote(cname), ShellQuote(query))
	res, err = sshx.Run(ctx, client, qCmd)
	if err != nil {
		return "Integrity check query failed", true, false, err
	}
	if res.ExitCode != 0 {
		return "Integrity check query returned error", true, false, errors.New(firstErr(res))
	}
	out := strings.TrimSpace(res.Stdout)
	logStep("Check query result: %s", out)
	checkOK = true
	if vc.CheckQuery == "" {
		return fmt.Sprintf("Checksum OK, restored in %s, %s tables verified", image, out), true, true, nil
	}
	return fmt.Sprintf("Checksum OK, restored in %s, query returned: %s", image, clipStr(out, 120)), true, true, nil
}

func (r *Runner) verifyMySQL(ctx context.Context, client *ssh.Client, cname, image string, gzFile *os.File, vc VerifyConfig, logStep func(string, ...any)) (summary string, restoreOK, checkOK bool, err error) {
	pw := randomHex(16)
	logStep("Starting isolated container %s (%s, --network none)", cname, image)
	runCmd := fmt.Sprintf("docker run -d --rm --network none --name %s -e MYSQL_ROOT_PASSWORD=%s -e MYSQL_DATABASE=verify_db %s",
		ShellQuote(cname), ShellQuote(pw), ShellQuote(image))
	res, err := sshx.Run(ctx, client, runCmd)
	if err != nil {
		return "Failed to start MySQL verify container", false, false, err
	}
	if res.ExitCode != 0 {
		return "Failed to start MySQL verify container", false, false, errors.New(firstErr(res))
	}

	ready := false
	pingInner := `mysqladmin ping -u root --silent 2>/dev/null || mariadb-admin ping -u root --silent 2>/dev/null`
	for i := 0; i < 45; i++ {
		chk, cErr := sshx.Run(ctx, client, fmt.Sprintf("docker exec -e MYSQL_PWD=%s %s sh -c %s", ShellQuote(pw), ShellQuote(cname), ShellQuote(pingInner)))
		if cErr == nil && chk.ExitCode == 0 {
			ready = true
			break
		}
		select {
		case <-ctx.Done():
			return "Timed out waiting for MySQL container", false, false, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if !ready {
		return "MySQL container did not become ready within 90s", false, false, errors.New("mysql ping timed out")
	}
	logStep("MySQL container ready; streaming SQL restore")

	gzr, err := gzip.NewReader(gzFile)
	if err != nil {
		return "Archive is not valid gzip", false, false, err
	}
	defer gzr.Close()

	restoreInner := `if command -v mysql >/dev/null 2>&1; then exec mysql -u root verify_db; else exec mariadb -u root verify_db; fi`
	restoreCmd := fmt.Sprintf("docker exec -i -e MYSQL_PWD=%s %s sh -c %s", ShellQuote(pw), ShellQuote(cname), ShellQuote(restoreInner))
	res, err = sshx.StreamIn(ctx, client, restoreCmd, gzr)
	if err != nil {
		return "SQL restore failed", false, false, err
	}
	if res.ExitCode != 0 {
		return "SQL restore returned errors", false, false, errors.New(firstErr(res))
	}
	restoreOK = true
	logStep("SQL restore completed cleanly")

	query := vc.CheckQuery
	if query == "" {
		query = "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'verify_db'"
	}
	logStep("Running integrity check query: %s", query)
	qInner := fmt.Sprintf("if command -v mysql >/dev/null 2>&1; then exec mysql -N -B -u root verify_db -e %s; else exec mariadb -N -B -u root verify_db -e %s; fi", ShellQuote(query), ShellQuote(query))
	qCmd := fmt.Sprintf("docker exec -e MYSQL_PWD=%s %s sh -c %s", ShellQuote(pw), ShellQuote(cname), ShellQuote(qInner))
	res, err = sshx.Run(ctx, client, qCmd)
	if err != nil {
		return "Integrity check query failed", true, false, err
	}
	if res.ExitCode != 0 {
		return "Integrity check query returned error", true, false, errors.New(firstErr(res))
	}
	out := strings.TrimSpace(res.Stdout)
	logStep("Check query result: %s", out)
	checkOK = true
	if vc.CheckQuery == "" {
		return fmt.Sprintf("Checksum OK, restored in %s, %s tables verified", image, out), true, true, nil
	}
	return fmt.Sprintf("Checksum OK, restored in %s, query returned: %s", image, clipStr(out, 120)), true, true, nil
}

func (r *Runner) verifyArchive(ctx context.Context, client *ssh.Client, cname, image string, tarGzFile *os.File, vc VerifyConfig, logStep func(string, ...any)) (summary string, restoreOK, checkOK bool, err error) {
	logStep("Extracting archive in isolated container %s (%s, --network none)", cname, image)
	checkPathClause := ""
	if vc.CheckPath != "" {
		checkPathClause = fmt.Sprintf(" && test -e /restore/%s", ShellQuote(vc.CheckPath))
	}
	inner := fmt.Sprintf(`set -e; mkdir -p /restore && tar -xzf - -C /restore%s && count=$(find /restore -type f | wc -l | tr -d ' ') && size=$(du -sk /restore | cut -f1) && echo "FILES=$count" && echo "SIZE_KB=$size" && ls -A /restore | head -n 20`, checkPathClause)
	cmd := fmt.Sprintf("docker run -i --rm --network none --name %s %s sh -c %s", ShellQuote(cname), ShellQuote(image), ShellQuote(inner))
	res, err := sshx.StreamIn(ctx, client, cmd, tarGzFile)
	if err != nil {
		return "Archive extraction failed", false, false, err
	}
	if res.ExitCode != 0 {
		return "Archive extraction or check_path failed", false, false, errors.New(firstErr(res))
	}
	restoreOK = true

	var files int
	var sizeKB string
	for _, line := range strings.Split(res.Stdout, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "FILES="); ok {
			files, _ = strconv.Atoi(v)
		} else if v, ok := strings.CutPrefix(strings.TrimSpace(line), "SIZE_KB="); ok {
			sizeKB = v
		}
	}
	logStep("Extracted %d files (%s KiB)", files, sizeKB)
	minFiles := 1
	if vc.MinFiles != nil {
		minFiles = *vc.MinFiles
	}
	if files < minFiles {
		return fmt.Sprintf("Restored archive has %d files, expected at least %d", files, minFiles), true, false, fmt.Errorf("file count %d < min_files %d", files, minFiles)
	}
	checkOK = true
	return fmt.Sprintf("Checksum OK, extracted %d files (%s KiB) in %s", files, sizeKB, image), true, true, nil
}

// StartScheduler runs the background loop that evaluates backup schedules and independent
// restore-verification schedules every 30 seconds until ctx is canceled.
func (r *Runner) StartScheduler(ctx context.Context) {
	r.Store.FailStaleRunning(ctx)
	ticker := time.NewTicker(schedulerTick)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				r.tick(ctx, now.UTC())
			}
		}
	}()
}

func (r *Runner) tick(ctx context.Context, now time.Time) {
	jobs, err := r.Store.ListJobs(ctx)
	if err != nil {
		if r.Log != nil {
			r.Log.Error("backup scheduler list jobs", "error", err)
		}
		return
	}
	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		// 1. Backup schedule
		if j.Schedule != "" {
			if c, err := ParseCron(j.Schedule); err == nil {
				since := j.CreatedAt
				if j.LastBackupAt != nil {
					since = *j.LastBackupAt
				}
				if c.Due(since, now) {
					jobID := j.ID
					go func() {
						if _, err := r.RunBackup(ctx, jobID, "schedule", "scheduler"); err != nil && r.Log != nil {
							r.Log.Warn("scheduled backup failed", "job_id", jobID, "error", err)
						}
					}()
				}
			}
		}
		// 2. Independent restore verification schedule
		if j.VerifyEnabled && j.VerifyHostID != nil && j.VerifySchedule != "" {
			if vc, err := ParseCron(j.VerifySchedule); err == nil {
				since := j.CreatedAt
				if j.LastVerifyAt != nil {
					since = *j.LastVerifyAt
				}
				if vc.Due(since, now) {
					jobID := j.ID
					go func() {
						latest, err := r.Store.LatestOKRun(ctx, jobID)
						if err != nil {
							return // no successful backup yet to verify
						}
						if _, err := r.VerifyRun(ctx, latest.ID, "schedule", "scheduler"); err != nil && r.Log != nil {
							r.Log.Warn("scheduled verification failed", "job_id", jobID, "run_id", latest.ID, "error", err)
						}
					}()
				}
			}
		}
	}
}

// OpenDownload retrieves a completed backup archive into a temporary file (decrypting OGBK1 unless raw=true)
// and returns the open file handle, suggested filename, and a cleanup callback.
func (r *Runner) OpenDownload(ctx context.Context, runID int64, raw bool) (f *os.File, filename string, size int64, cleanup func(), err error) {
	run, err := r.Store.GetRun(ctx, runID)
	if err != nil {
		return nil, "", 0, nil, err
	}
	if run.Status != RunOK || run.ArtifactKey == "" {
		return nil, "", 0, nil, fmt.Errorf("backup run #%d has no downloadable archive (status: %s)", run.ID, run.Status)
	}
	job, err := r.Store.GetJob(ctx, run.JobID)
	if err != nil {
		return nil, "", 0, nil, err
	}
	target, secret, err := r.Store.GetTarget(ctx, job.TargetID)
	if err != nil {
		return nil, "", 0, nil, err
	}
	st, err := OpenStorage(target, secret, r.DataDir, r.DialHost)
	if err != nil {
		return nil, "", 0, nil, err
	}
	tmpDir, err := r.tempDir()
	if err != nil {
		return nil, "", 0, nil, err
	}
	rawFile, err := os.CreateTemp(tmpDir, "dl-raw-*")
	if err != nil {
		return nil, "", 0, nil, err
	}
	rmRaw := func() {
		_ = rawFile.Close()
		_ = os.Remove(rawFile.Name())
	}
	dCtx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	if err := st.Get(dCtx, run.ArtifactKey, rawFile); err != nil {
		rmRaw()
		return nil, "", 0, nil, fmt.Errorf("fetch archive from storage: %w", err)
	}
	if _, err := rawFile.Seek(0, io.SeekStart); err != nil {
		rmRaw()
		return nil, "", 0, nil, err
	}
	base := filepath.Base(run.ArtifactKey)
	if run.Encrypted && !raw {
		decFile, err := os.CreateTemp(tmpDir, "dl-dec-*")
		if err != nil {
			rmRaw()
			return nil, "", 0, nil, err
		}
		n, err := DecryptStream(r.BackupKey, rawFile, decFile)
		rmRaw()
		if err != nil {
			_ = decFile.Close()
			_ = os.Remove(decFile.Name())
			return nil, "", 0, nil, fmt.Errorf("decrypt archive: %w", err)
		}
		if _, err := decFile.Seek(0, io.SeekStart); err != nil {
			_ = decFile.Close()
			_ = os.Remove(decFile.Name())
			return nil, "", 0, nil, err
		}
		filename = strings.TrimSuffix(base, ".enc")
		return decFile, filename, n, func() {
			_ = decFile.Close()
			_ = os.Remove(decFile.Name())
		}, nil
	}
	fi, err := rawFile.Stat()
	if err != nil {
		rmRaw()
		return nil, "", 0, nil, err
	}
	return rawFile, base, fi.Size(), rmRaw, nil
}

func firstErr(res *sshx.Result) string {
	s := strings.TrimSpace(res.Stderr)
	if s == "" {
		s = strings.TrimSpace(res.Stdout)
	}
	if s == "" {
		return fmt.Sprintf("exit code %d", res.ExitCode)
	}
	return clipStr(s, 1000)
}

func clipStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "\n… (truncated)"
}
