package backup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("already exists")
	ErrInUse     = errors.New("in use by backup jobs")
)

type Store struct {
	db  *pgxpool.Pool
	box *crypto.Box
}

func NewStore(db *pgxpool.Pool, box *crypto.Box) *Store {
	return &Store{db: db, box: box}
}

func mapPGError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrDuplicate
		case "23503", "23001":
			return ErrInUse
		}
	}
	return err
}

// --- Targets ---

func (s *Store) ListTargets(ctx context.Context) ([]Target, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, kind, config, secret <> '', created_at FROM backup_targets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Target{}
	for rows.Next() {
		var t Target
		if err := rows.Scan(&t.ID, &t.Name, &t.Kind, &t.Config, &t.SecretSet, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetTarget(ctx context.Context, id int64) (Target, string, error) {
	var t Target
	var sealed string
	err := s.db.QueryRow(ctx, `SELECT id, name, kind, config, secret, created_at FROM backup_targets WHERE id = $1`, id).
		Scan(&t.ID, &t.Name, &t.Kind, &t.Config, &sealed, &t.CreatedAt)
	if err != nil {
		return t, "", mapPGError(err)
	}
	t.SecretSet = sealed != ""
	if sealed == "" {
		return t, "", nil
	}
	plain, err := s.box.Open(sealed)
	if err != nil {
		return t, "", err
	}
	return t, string(plain), nil
}

func (s *Store) CreateTarget(ctx context.Context, name, kind string, cfg json.RawMessage, secret string, userID int64) (Target, error) {
	var sealed string
	if secret != "" {
		var err error
		sealed, err = s.box.Seal([]byte(secret))
		if err != nil {
			return Target{}, err
		}
	}
	var t Target
	err := s.db.QueryRow(ctx,
		`INSERT INTO backup_targets (name, kind, config, secret, created_by)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id, name, kind, config, secret <> '', created_at`,
		strings.TrimSpace(name), kind, cfg, sealed, userID,
	).Scan(&t.ID, &t.Name, &t.Kind, &t.Config, &t.SecretSet, &t.CreatedAt)
	return t, mapPGError(err)
}

func (s *Store) UpdateTarget(ctx context.Context, id int64, name, kind string, cfg json.RawMessage, secret string, clearSecret bool) (Target, error) {
	var t Target
	var err error
	if secret != "" {
		sealed, sErr := s.box.Seal([]byte(secret))
		if sErr != nil {
			return Target{}, sErr
		}
		err = s.db.QueryRow(ctx,
			`UPDATE backup_targets SET name = $2, kind = $3, config = $4, secret = $5
			 WHERE id = $1
			 RETURNING id, name, kind, config, secret <> '', created_at`,
			id, strings.TrimSpace(name), kind, cfg, sealed,
		).Scan(&t.ID, &t.Name, &t.Kind, &t.Config, &t.SecretSet, &t.CreatedAt)
	} else if clearSecret {
		err = s.db.QueryRow(ctx,
			`UPDATE backup_targets SET name = $2, kind = $3, config = $4, secret = ''
			 WHERE id = $1
			 RETURNING id, name, kind, config, secret <> '', created_at`,
			id, strings.TrimSpace(name), kind, cfg,
		).Scan(&t.ID, &t.Name, &t.Kind, &t.Config, &t.SecretSet, &t.CreatedAt)
	} else {
		err = s.db.QueryRow(ctx,
			`UPDATE backup_targets SET name = $2, kind = $3, config = $4
			 WHERE id = $1
			 RETURNING id, name, kind, config, secret <> '', created_at`,
			id, strings.TrimSpace(name), kind, cfg,
		).Scan(&t.ID, &t.Name, &t.Kind, &t.Config, &t.SecretSet, &t.CreatedAt)
	}
	return t, mapPGError(err)
}

func (s *Store) DeleteTarget(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM backup_targets WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Jobs ---

const jobSelect = `SELECT j.id, j.name, j.enabled, j.host_id, h.name, j.source_kind, j.source_config, j.source_secret <> '',
	j.target_id, t.name, t.kind, j.schedule, j.retention_count, j.encrypt,
	j.verify_enabled, j.verify_host_id, COALESCE(vh.name, ''), j.verify_schedule, j.verify_config,
	j.last_backup_at, j.last_backup_status, j.last_verify_at, j.last_verify_status, j.created_at
	FROM backup_jobs j
	JOIN hosts h ON h.id = j.host_id
	JOIN backup_targets t ON t.id = j.target_id
	LEFT JOIN hosts vh ON vh.id = j.verify_host_id`

func scanJob(row pgx.Row) (Job, error) {
	var j Job
	err := row.Scan(
		&j.ID, &j.Name, &j.Enabled, &j.HostID, &j.HostName, &j.SourceKind, &j.SourceConfig, &j.SourceSecretSet,
		&j.TargetID, &j.TargetName, &j.TargetKind, &j.Schedule, &j.RetentionCount, &j.Encrypt,
		&j.VerifyEnabled, &j.VerifyHostID, &j.VerifyHostName, &j.VerifySchedule, &j.VerifyConfig,
		&j.LastBackupAt, &j.LastBackupStatus, &j.LastVerifyAt, &j.LastVerifyStatus, &j.CreatedAt,
	)
	return j, mapPGError(err)
}

func (s *Store) ListJobs(ctx context.Context) ([]Job, error) {
	rows, err := s.db.Query(ctx, jobSelect+` ORDER BY j.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) GetJob(ctx context.Context, id int64) (Job, error) {
	return scanJob(s.db.QueryRow(ctx, jobSelect+` WHERE j.id = $1`, id))
}

func (s *Store) GetJobByName(ctx context.Context, name string) (Job, error) {
	return scanJob(s.db.QueryRow(ctx, jobSelect+` WHERE lower(j.name) = lower($1)`, strings.TrimSpace(name)))
}

func (s *Store) JobSourceSecret(ctx context.Context, id int64) (string, error) {
	var sealed string
	err := s.db.QueryRow(ctx, `SELECT source_secret FROM backup_jobs WHERE id = $1`, id).Scan(&sealed)
	if err != nil {
		return "", mapPGError(err)
	}
	if sealed == "" {
		return "", nil
	}
	plain, err := s.box.Open(sealed)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *Store) CreateJob(ctx context.Context, in JobInput, srcJSON, verifyJSON json.RawMessage, enabled, encrypt bool, userID int64) (Job, error) {
	var sealed string
	if in.SourceSecret != "" {
		var err error
		sealed, err = s.box.Seal([]byte(in.SourceSecret))
		if err != nil {
			return Job{}, err
		}
	}
	var id int64
	err := s.db.QueryRow(ctx,
		`INSERT INTO backup_jobs (
			name, enabled, host_id, source_kind, source_config, source_secret,
			target_id, schedule, retention_count, encrypt,
			verify_enabled, verify_host_id, verify_schedule, verify_config, created_by
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING id`,
		in.Name, enabled, in.HostID, in.SourceKind, srcJSON, sealed,
		in.TargetID, in.Schedule, in.RetentionCount, encrypt,
		in.VerifyEnabled, in.VerifyHostID, in.VerifySchedule, verifyJSON, userID,
	).Scan(&id)
	if err != nil {
		return Job{}, mapPGError(err)
	}
	return s.GetJob(ctx, id)
}

func (s *Store) UpdateJob(ctx context.Context, id int64, in JobInput, srcJSON, verifyJSON json.RawMessage, enabled, encrypt bool) (Job, error) {
	var tag pgconn.CommandTag
	var err error
	if in.SourceSecret != "" {
		sealed, sErr := s.box.Seal([]byte(in.SourceSecret))
		if sErr != nil {
			return Job{}, sErr
		}
		tag, err = s.db.Exec(ctx,
			`UPDATE backup_jobs SET
				name=$2, enabled=$3, host_id=$4, source_kind=$5, source_config=$6, source_secret=$7,
				target_id=$8, schedule=$9, retention_count=$10, encrypt=$11,
				verify_enabled=$12, verify_host_id=$13, verify_schedule=$14, verify_config=$15
			 WHERE id=$1`,
			id, in.Name, enabled, in.HostID, in.SourceKind, srcJSON, sealed,
			in.TargetID, in.Schedule, in.RetentionCount, encrypt,
			in.VerifyEnabled, in.VerifyHostID, in.VerifySchedule, verifyJSON,
		)
	} else if in.ClearSecret {
		tag, err = s.db.Exec(ctx,
			`UPDATE backup_jobs SET
				name=$2, enabled=$3, host_id=$4, source_kind=$5, source_config=$6, source_secret='',
				target_id=$7, schedule=$8, retention_count=$9, encrypt=$10,
				verify_enabled=$11, verify_host_id=$12, verify_schedule=$13, verify_config=$14
			 WHERE id=$1`,
			id, in.Name, enabled, in.HostID, in.SourceKind, srcJSON,
			in.TargetID, in.Schedule, in.RetentionCount, encrypt,
			in.VerifyEnabled, in.VerifyHostID, in.VerifySchedule, verifyJSON,
		)
	} else {
		tag, err = s.db.Exec(ctx,
			`UPDATE backup_jobs SET
				name=$2, enabled=$3, host_id=$4, source_kind=$5, source_config=$6,
				target_id=$7, schedule=$8, retention_count=$9, encrypt=$10,
				verify_enabled=$11, verify_host_id=$12, verify_schedule=$13, verify_config=$14
			 WHERE id=$1`,
			id, in.Name, enabled, in.HostID, in.SourceKind, srcJSON,
			in.TargetID, in.Schedule, in.RetentionCount, encrypt,
			in.VerifyEnabled, in.VerifyHostID, in.VerifySchedule, verifyJSON,
		)
	}
	if err != nil {
		return Job{}, mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return Job{}, ErrNotFound
	}
	return s.GetJob(ctx, id)
}

func (s *Store) DeleteJob(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM backup_jobs WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Runs ---

const runSelect = `SELECT r.id, r.job_id, j.name, j.source_kind, t.name, r.trigger, r.triggered_by,
	r.status, r.started_at, r.finished_at, r.duration_ms, r.artifact_key, r.size_bytes,
	r.sha256, r.encrypted, r.error, r.last_verify_status, r.last_verified_at
	FROM backup_runs r
	JOIN backup_jobs j ON j.id = r.job_id
	JOIN backup_targets t ON t.id = j.target_id`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(
		&r.ID, &r.JobID, &r.JobName, &r.SourceKind, &r.TargetName, &r.Trigger, &r.TriggeredBy,
		&r.Status, &r.StartedAt, &r.FinishedAt, &r.DurationMS, &r.ArtifactKey, &r.SizeBytes,
		&r.SHA256, &r.Encrypted, &r.Error, &r.LastVerifyStatus, &r.LastVerifiedAt,
	)
	return r, mapPGError(err)
}

func (s *Store) CreateRun(ctx context.Context, jobID int64, trigger, triggeredBy string, encrypted bool) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx,
		`INSERT INTO backup_runs (job_id, trigger, triggered_by, status, encrypted)
		 VALUES ($1, $2, $3, 'running', $4) RETURNING id`,
		jobID, trigger, triggeredBy, encrypted,
	).Scan(&id)
	return id, err
}

func (s *Store) FinishRun(ctx context.Context, id, jobID int64, status string, durationMS int, key string, sizeBytes int64, shaHex, errMsg string) error {
	now := time.Now().UTC()
	if _, err := s.db.Exec(ctx,
		`UPDATE backup_runs
		 SET status=$2, finished_at=$3, duration_ms=$4, artifact_key=$5, size_bytes=$6, sha256=$7, error=$8
		 WHERE id=$1`,
		id, status, now, durationMS, key, sizeBytes, shaHex, errMsg,
	); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `UPDATE backup_jobs SET last_backup_at=$2, last_backup_status=$3 WHERE id=$1`, jobID, now, status)
	return err
}

func (s *Store) GetRun(ctx context.Context, id int64) (Run, error) {
	return scanRun(s.db.QueryRow(ctx, runSelect+` WHERE r.id = $1`, id))
}

func (s *Store) LatestOKRun(ctx context.Context, jobID int64) (Run, error) {
	return scanRun(s.db.QueryRow(ctx, runSelect+` WHERE r.job_id = $1 AND r.status = 'ok' ORDER BY r.id DESC LIMIT 1`, jobID))
}

func (s *Store) ListRuns(ctx context.Context, jobID int64, limit int) ([]Run, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows pgx.Rows
	var err error
	if jobID > 0 {
		rows, err = s.db.Query(ctx, runSelect+` WHERE r.job_id = $1 ORDER BY r.id DESC LIMIT $2`, jobID, limit)
	} else {
		rows, err = s.db.Query(ctx, runSelect+` ORDER BY r.id DESC LIMIT $1`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ExcessOKRuns returns successful runs for jobID beyond keepCount (oldest first) for retention pruning.
func (s *Store) ExcessOKRuns(ctx context.Context, jobID int64, keepCount int) ([]Run, error) {
	rows, err := s.db.Query(ctx,
		runSelect+` WHERE r.job_id = $1 AND r.status = 'ok' ORDER BY r.id DESC OFFSET $2`,
		jobID, keepCount,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) MarkRunPruned(ctx context.Context, id int64) error {
	_, err := s.db.Exec(ctx, `UPDATE backup_runs SET status = 'pruned' WHERE id = $1`, id)
	return err
}

// --- Verifications ---

const verifySelect = `SELECT v.id, v.job_id, j.name, v.run_id, v.verify_host_id, v.verify_host_name,
	v.trigger, v.triggered_by, v.status, v.started_at, v.finished_at, v.duration_ms,
	v.checksum_ok, v.restore_ok, v.check_ok, v.summary, v.report, v.error
	FROM backup_verifications v
	JOIN backup_jobs j ON j.id = v.job_id`

func scanVerification(row pgx.Row) (Verification, error) {
	var v Verification
	err := row.Scan(
		&v.ID, &v.JobID, &v.JobName, &v.RunID, &v.VerifyHostID, &v.VerifyHostName,
		&v.Trigger, &v.TriggeredBy, &v.Status, &v.StartedAt, &v.FinishedAt, &v.DurationMS,
		&v.ChecksumOK, &v.RestoreOK, &v.CheckOK, &v.Summary, &v.Report, &v.Error,
	)
	return v, mapPGError(err)
}

func (s *Store) CreateVerification(ctx context.Context, jobID, runID int64, verifyHostID *int64, verifyHostName, trigger, triggeredBy string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx,
		`INSERT INTO backup_verifications (job_id, run_id, verify_host_id, verify_host_name, trigger, triggered_by, status)
		 VALUES ($1, $2, $3, $4, $5, $6, 'running') RETURNING id`,
		jobID, runID, verifyHostID, verifyHostName, trigger, triggeredBy,
	).Scan(&id)
	if err != nil {
		return 0, err
	}
	_, _ = s.db.Exec(ctx, `UPDATE backup_runs SET last_verify_status = 'running' WHERE id = $1`, runID)
	return id, nil
}

func (s *Store) FinishVerification(ctx context.Context, id, jobID, runID int64, status string, durationMS int, checksumOK, restoreOK, checkOK bool, summary, report, errMsg string) error {
	now := time.Now().UTC()
	if _, err := s.db.Exec(ctx,
		`UPDATE backup_verifications
		 SET status=$2, finished_at=$3, duration_ms=$4, checksum_ok=$5, restore_ok=$6, check_ok=$7, summary=$8, report=$9, error=$10
		 WHERE id=$1`,
		id, status, now, durationMS, checksumOK, restoreOK, checkOK, summary, report, errMsg,
	); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE backup_runs SET last_verify_status=$2, last_verified_at=$3 WHERE id=$1`, runID, status, now); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `UPDATE backup_jobs SET last_verify_at=$2, last_verify_status=$3 WHERE id=$1`, jobID, now, status)
	return err
}

func (s *Store) GetVerification(ctx context.Context, id int64) (Verification, error) {
	return scanVerification(s.db.QueryRow(ctx, verifySelect+` WHERE v.id = $1`, id))
}

func (s *Store) ListVerifications(ctx context.Context, jobID, runID int64, limit int) ([]Verification, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows pgx.Rows
	var err error
	switch {
	case runID > 0:
		rows, err = s.db.Query(ctx, verifySelect+` WHERE v.run_id = $1 ORDER BY v.id DESC LIMIT $2`, runID, limit)
	case jobID > 0:
		rows, err = s.db.Query(ctx, verifySelect+` WHERE v.job_id = $1 ORDER BY v.id DESC LIMIT $2`, jobID, limit)
	default:
		rows, err = s.db.Query(ctx, verifySelect+` ORDER BY v.id DESC LIMIT $1`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Verification{}
	for rows.Next() {
		v, err := scanVerification(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// FailStaleRunning marks any runs or verifications left in 'running' state after a process restart as failed.
func (s *Store) FailStaleRunning(ctx context.Context) {
	_, _ = s.db.Exec(ctx, `UPDATE backup_runs SET status='failed', finished_at=now(), error='interrupted by server restart' WHERE status='running'`)
	_, _ = s.db.Exec(ctx, `UPDATE backup_verifications SET status='failed', finished_at=now(), error='interrupted by server restart' WHERE status='running'`)
}
