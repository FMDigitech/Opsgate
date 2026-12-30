// Package runs conserva il log dei comandi eseguiti su ogni host (comando, esito, output troncato).
package runs

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	StatusOK     = "ok"     // exit code 0
	StatusFailed = "failed" // exit code diverso da 0
	StatusDenied = "denied" // bloccato dalla policy
	StatusError  = "error"  // connessione, autenticazione o timeout
)

type Run struct {
	ID         int64     `json:"id"`
	BatchID    string    `json:"batch_id"`
	HostID     int64     `json:"host_id"`
	UserID     *int64    `json:"user_id,omitempty"`
	UserEmail  string    `json:"user_email,omitempty"`
	Command    string    `json:"command"`
	Status     string    `json:"status"`
	ExitCode   *int      `json:"exit_code"`
	Stdout     string    `json:"stdout"`
	Stderr     string    `json:"stderr"`
	Truncated  bool      `json:"truncated"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	DurationMS int       `json:"duration_ms"`
}

type Log struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) *Log { return &Log{db: db} }

func (l *Log) Add(ctx context.Context, r Run) error {
	_, err := l.db.Exec(ctx,
		`INSERT INTO command_runs (batch_id, host_id, user_id, command, status, exit_code, stdout, stderr, truncated, error, started_at, duration_ms)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		r.BatchID, r.HostID, r.UserID, r.Command, r.Status, r.ExitCode, r.Stdout, r.Stderr, r.Truncated, r.Error, r.StartedAt, r.DurationMS)
	return err
}

// ListByHost restituisce gli ultimi comandi di un host, i più recenti per primi.
func (l *Log) ListByHost(ctx context.Context, hostID int64, limit int) ([]Run, error) {
	rows, err := l.db.Query(ctx,
		`SELECT r.id, r.batch_id, r.host_id, r.user_id, COALESCE(u.email, ''), r.command, r.status, r.exit_code,
		        r.stdout, r.stderr, r.truncated, r.error, r.started_at, r.duration_ms
		 FROM command_runs r LEFT JOIN users u ON u.id = r.user_id
		 WHERE r.host_id = $1 ORDER BY r.id DESC LIMIT $2`, hostID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.BatchID, &r.HostID, &r.UserID, &r.UserEmail, &r.Command, &r.Status, &r.ExitCode,
			&r.Stdout, &r.Stderr, &r.Truncated, &r.Error, &r.StartedAt, &r.DurationMS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListRecentFailures returns the most recent non-ok command runs across all hosts.
func (l *Log) ListRecentFailures(ctx context.Context, limit int) ([]Run, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := l.db.Query(ctx,
		`SELECT r.id, r.batch_id, r.host_id, r.user_id, COALESCE(u.email, ''), r.command, r.status, r.exit_code,
		        r.stdout, r.stderr, r.truncated, r.error, r.started_at, r.duration_ms
		 FROM command_runs r LEFT JOIN users u ON u.id = r.user_id
		 WHERE r.status <> 'ok' ORDER BY r.id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.BatchID, &r.HostID, &r.UserID, &r.UserEmail, &r.Command, &r.Status, &r.ExitCode,
			&r.Stdout, &r.Stderr, &r.Truncated, &r.Error, &r.StartedAt, &r.DurationMS); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
