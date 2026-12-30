package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/backup"
	"github.com/FMDigitech/opsgate/internal/credentials"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/sshx"
	"github.com/FMDigitech/opsgate/internal/users"
	"golang.org/x/crypto/ssh"
)

// NewHostDialer builds a backup.DialHostFunc backed by OpsGate's inventory, encrypted credentials
// and TOFU host-key pinning (usable from both HTTP handlers and the background scheduler).
func NewHostDialer(inv *inventory.Store, creds *credentials.Store, aud *audit.Log) backup.DialHostFunc {
	return func(ctx context.Context, hostID int64) (*ssh.Client, string, error) {
		h, err := inv.GetHost(ctx, hostID)
		if err != nil {
			return nil, "", fmt.Errorf("host %d not found", hostID)
		}
		if h.CredentialID == 0 {
			return nil, "", fmt.Errorf("host %q has no SSH credential assigned", h.Name)
		}
		kind, secret, passphrase, credName, err := creds.Material(ctx, h.CredentialID)
		if err != nil {
			return nil, "", err
		}
		t := sshx.Target{
			Addr:       net.JoinHostPort(h.Address, strconv.Itoa(h.Port)),
			User:       h.Username,
			Kind:       kind,
			Secret:     secret,
			Passphrase: passphrase,
		}
		if h.HostKey != nil {
			t.KnownKey = *h.HostKey
		}
		t.Trust = func(fp string) error {
			pinned, err := inv.TrustHostKey(ctx, h.ID, fp)
			if err != nil {
				return err
			}
			if pinned {
				if aud != nil {
					_ = aud.Write(ctx, audit.Entry{Actor: "backup", Action: "host.hostkey_trusted", Target: h.Name, Outcome: audit.OutcomeOK, Detail: map[string]any{"fingerprint": fp}})
				}
				return nil
			}
			cur, err := inv.GetHost(ctx, h.ID)
			if err != nil {
				return err
			}
			if cur.HostKey == nil || *cur.HostKey != fp {
				return sshx.ErrHostKeyChanged
			}
			return nil
		}
		c, err := sshx.Dial(ctx, t)
		return c, credName, err
	}
}

func (s *Server) requireBackups(w http.ResponseWriter) bool {
	if s.Backups == nil {
		writeErr(w, 503, "backups service not configured")
		return false
	}
	return true
}

// --- Targets ---

type targetReq struct {
	Name        string          `json:"name"`
	Kind        string          `json:"kind"`
	Config      json.RawMessage `json:"config"`
	Secret      string          `json:"secret"`
	ClearSecret bool            `json:"clear_secret"`
}

func (s *Server) listBackupTargets(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	list, err := s.backupTargets(r.Context(), u)
	if err != nil {
		s.Log.Error("list backup targets", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createBackupTarget(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	var req targetReq
	if !decode(w, r, &req) {
		return
	}
	cfg, err := backup.ValidateTarget(req.Name, req.Kind, req.Config, req.Secret, false)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	t, err := s.Backups.Store.CreateTarget(r.Context(), req.Name, req.Kind, cfg, req.Secret, u.ID)
	if err != nil {
		writeBackupErr(w, s, err)
		return
	}
	s.record(r, u, "backup.target_create", t.Name, audit.OutcomeOK, map[string]any{"target_id": t.ID, "kind": t.Kind})
	writeJSON(w, 201, t)
}

func (s *Server) updateBackupTarget(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req targetReq
	if !decode(w, r, &req) {
		return
	}
	cfg, err := backup.ValidateTarget(req.Name, req.Kind, req.Config, req.Secret, true)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	t, err := s.Backups.Store.UpdateTarget(r.Context(), id, req.Name, req.Kind, cfg, req.Secret, req.ClearSecret)
	if err != nil {
		writeBackupErr(w, s, err)
		return
	}
	s.record(r, u, "backup.target_update", t.Name, audit.OutcomeOK, map[string]any{"target_id": t.ID, "kind": t.Kind})
	writeJSON(w, 200, t)
}

func (s *Server) deleteBackupTarget(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Backups.Store.DeleteTarget(r.Context(), id); err != nil {
		writeBackupErr(w, s, err)
		return
	}
	s.record(r, u, "backup.target_delete", strconv.FormatInt(id, 10), audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testBackupTarget(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.Backups.TestTarget(ctx, id); err != nil {
		s.record(r, u, "backup.target_test", strconv.FormatInt(id, 10), audit.OutcomeError, map[string]any{"error": err.Error()})
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.record(r, u, "backup.target_test", strconv.FormatInt(id, 10), audit.OutcomeOK, nil)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- Jobs ---

func (s *Server) listBackupJobs(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	list, err := s.backupJobs(r.Context(), u)
	if err != nil {
		s.Log.Error("list backup jobs", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createBackupJob(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	var req backup.JobInput
	if !decode(w, r, &req) {
		return
	}
	srcJSON, verifyJSON, enabled, encrypt, err := backup.ValidateJob(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	j, err := s.Backups.Store.CreateJob(r.Context(), req, srcJSON, verifyJSON, enabled, encrypt, u.ID)
	if err != nil {
		writeBackupErr(w, s, err)
		return
	}
	s.record(r, u, "backup.job_create", j.Name, audit.OutcomeOK, map[string]any{"job_id": j.ID, "source_kind": j.SourceKind, "target": j.TargetName})
	writeJSON(w, 201, j)
}

func (s *Server) updateBackupJob(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req backup.JobInput
	if !decode(w, r, &req) {
		return
	}
	srcJSON, verifyJSON, enabled, encrypt, err := backup.ValidateJob(&req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	j, err := s.Backups.Store.UpdateJob(r.Context(), id, req, srcJSON, verifyJSON, enabled, encrypt)
	if err != nil {
		writeBackupErr(w, s, err)
		return
	}
	s.record(r, u, "backup.job_update", j.Name, audit.OutcomeOK, map[string]any{"job_id": j.ID, "source_kind": j.SourceKind})
	writeJSON(w, 200, j)
}

func (s *Server) deleteBackupJob(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.Backups.Store.DeleteJob(r.Context(), id); err != nil {
		writeBackupErr(w, s, err)
		return
	}
	s.record(r, u, "backup.job_delete", strconv.FormatInt(id, 10), audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runBackupJob(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.canUseJob(r.Context(), u, id); err != nil {
		writeBackupErr(w, s, err)
		return
	}
	extendWriteDeadline(w, 30*time.Minute)
	run, err := s.Backups.RunBackup(context.WithoutCancel(r.Context()), id, "manual", u.Email)
	if err != nil {
		writeBackupErr(w, s, err)
		return
	}
	writeJSON(w, 200, run)
}

func (s *Server) verifyBackupJob(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.canUseJob(r.Context(), u, id); err != nil {
		writeBackupErr(w, s, err)
		return
	}
	latest, err := s.Backups.Store.LatestOKRun(r.Context(), id)
	if err != nil {
		if errors.Is(err, backup.ErrNotFound) {
			writeErr(w, 404, "no successful backup run found for this job yet")
			return
		}
		writeBackupErr(w, s, err)
		return
	}
	extendWriteDeadline(w, 15*time.Minute)
	v, err := s.Backups.VerifyRun(context.WithoutCancel(r.Context()), latest.ID, "manual", u.Email)
	if err != nil {
		writeBackupErr(w, s, err)
		return
	}
	writeJSON(w, 200, v)
}

// --- Runs & Verifications ---

func (s *Server) listBackupRuns(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	jobID, _ := strconv.ParseInt(r.URL.Query().Get("job_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.backupRuns(r.Context(), u, jobID, limit)
	if err != nil {
		s.Log.Error("list backup runs", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) verifyBackupRun(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.canUseBackupRun(r.Context(), u, id); err != nil {
		writeBackupErr(w, s, err)
		return
	}
	extendWriteDeadline(w, 15*time.Minute)
	v, err := s.Backups.VerifyRun(context.WithoutCancel(r.Context()), id, "manual", u.Email)
	if err != nil {
		writeBackupErr(w, s, err)
		return
	}
	writeJSON(w, 200, v)
}

func (s *Server) downloadBackupRun(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	raw := r.URL.Query().Get("raw") == "1"
	extendWriteDeadline(w, 30*time.Minute)
	f, filename, size, cleanup, err := s.Backups.OpenDownload(r.Context(), id, raw)
	if err != nil {
		writeBackupErr(w, s, err)
		return
	}
	defer cleanup()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	n, cerr := io.Copy(w, f)
	outcome := audit.OutcomeOK
	detail := map[string]any{"run_id": id, "filename": filename, "bytes": n, "raw": raw}
	if cerr != nil {
		outcome, detail["error"] = audit.OutcomeError, cerr.Error()
	}
	s.record(r, u, "backup.download", filename, outcome, detail)
}

func (s *Server) listBackupVerifications(w http.ResponseWriter, r *http.Request, u *users.User) {
	if !s.requireBackups(w) {
		return
	}
	jobID, _ := strconv.ParseInt(r.URL.Query().Get("job_id"), 10, 64)
	runID, _ := strconv.ParseInt(r.URL.Query().Get("run_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.backupVerifications(r.Context(), u, jobID, runID, limit)
	if err != nil {
		s.Log.Error("list backup verifications", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func writeBackupErr(w http.ResponseWriter, s *Server, err error) {
	switch {
	case errors.Is(err, backup.ErrNotFound):
		writeErr(w, 404, "not found")
	case errors.Is(err, backup.ErrDuplicate):
		writeErr(w, 409, "a backup resource with this name already exists")
	case errors.Is(err, backup.ErrInUse):
		writeErr(w, 409, "target is in use by one or more backup jobs")
	default:
		msg := err.Error()
		if strings.Contains(msg, "already running") || strings.Contains(msg, "configure a dedicated") || strings.Contains(msg, "cannot be verified") {
			writeErr(w, 409, msg)
			return
		}
		s.Log.Error("backup handler", "error", err)
		writeErr(w, 500, "internal error")
	}
}

// --- MCP helpers ---

func (s *Server) resolveBackupJob(ctx context.Context, u *users.User, ref string) (backup.Job, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return backup.Job{}, errors.New("job name or id is required")
	}
	var j backup.Job
	var err error
	if id, perr := strconv.ParseInt(ref, 10, 64); perr == nil && id > 0 {
		j, err = s.Backups.Store.GetJob(ctx, id)
	} else {
		j, err = s.Backups.Store.GetJobByName(ctx, ref)
	}
	if err != nil {
		return backup.Job{}, err
	}
	return j, s.canUseJob(ctx, u, j.ID)
}

func (s *Server) mcpBackupTool(w http.ResponseWriter, r *http.Request, c mcpCaller, name string, jobRef string, runID int64, limit int) (any, error) {
	if s.Backups == nil {
		return nil, errors.New("backups service not configured")
	}
	ctx := r.Context()
	switch name {
	case "list_backup_jobs":
		return s.backupJobs(ctx, c.user)

	case "list_backups":
		var jobID int64
		if strings.TrimSpace(jobRef) != "" {
			j, err := s.resolveBackupJob(ctx, c.user, jobRef)
			if err != nil {
				return nil, fmt.Errorf("unknown backup job %q", jobRef)
			}
			jobID = j.ID
		}
		return s.backupRuns(ctx, c.user, jobID, limit)

	case "get_backup_verifications":
		var jobID int64
		if strings.TrimSpace(jobRef) != "" {
			j, err := s.resolveBackupJob(ctx, c.user, jobRef)
			if err != nil {
				return nil, fmt.Errorf("unknown backup job %q", jobRef)
			}
			jobID = j.ID
		}
		return s.backupVerifications(ctx, c.user, jobID, runID, limit)

	case "run_backup":
		if c.maxClass < policy.Write {
			return nil, errors.New("this token has read-only level; exec level is required to run a backup")
		}
		j, err := s.resolveBackupJob(ctx, c.user, jobRef)
		if err != nil {
			return nil, fmt.Errorf("unknown backup job %q", jobRef)
		}
		extendWriteDeadline(w, 30*time.Minute)
		return s.Backups.RunBackup(context.WithoutCancel(ctx), j.ID, c.via(), c.user.Email)

	case "verify_backup":
		if c.maxClass < policy.Write {
			return nil, errors.New("this token has read-only level; exec level is required to run a restore verification")
		}
		targetRunID := runID
		if targetRunID <= 0 {
			j, err := s.resolveBackupJob(ctx, c.user, jobRef)
			if err != nil {
				return nil, fmt.Errorf("specify run_id or a valid backup job name (%v)", err)
			}
			latest, err := s.Backups.Store.LatestOKRun(ctx, j.ID)
			if err != nil {
				return nil, fmt.Errorf("no successful backup run found for job %q", j.Name)
			}
			targetRunID = latest.ID
		} else if err := s.canUseBackupRun(ctx, c.user, targetRunID); err != nil {
			return nil, fmt.Errorf("unknown backup run %d", targetRunID)
		}
		extendWriteDeadline(w, 15*time.Minute)
		return s.Backups.VerifyRun(context.WithoutCancel(ctx), targetRunID, c.via(), c.user.Email)
	}
	return nil, fmt.Errorf("unknown backup tool %q", name)
}
