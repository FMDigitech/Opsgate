// Package audit scrive e legge l'audit log persistente (tabella append-only su PostgreSQL).
package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Filter struct {
	Limit   int
	Offset  int
	Query   string
	Action  string
	Outcome string
	ActorID int64 // 0 = everybody
	From    *time.Time
	To      *time.Time
}

const (
	OutcomeOK     = "ok"
	OutcomeDenied = "denied"
	OutcomeError  = "error"
	// OutcomePending: richiesta di approvazione in attesa di una persona.
	OutcomePending = "pending"
)

type Entry struct {
	ID      int64          `json:"id"`
	At      time.Time      `json:"at"`
	Actor   string         `json:"actor"`
	ActorID *int64         `json:"actor_id,omitempty"`
	Action  string         `json:"action"`
	Target  string         `json:"target,omitempty"`
	IP      string         `json:"ip,omitempty"`
	Outcome string         `json:"outcome"`
	Detail  map[string]any `json:"detail,omitempty"`
}

type Log struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) *Log { return &Log{db: db} }

// Write registra una voce; ID e At sono assegnati dal database.
func (l *Log) Write(ctx context.Context, e Entry) error {
	detail, err := cleanDetail(e.Detail)
	if err != nil {
		return err
	}
	_, err = l.db.Exec(ctx,
		`INSERT INTO audit_log (actor, actor_id, action, target, ip, outcome, detail) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		noNUL(e.Actor), e.ActorID, e.Action, noNUL(e.Target), noNUL(e.IP), e.Outcome, detail)
	return err
}

// PostgreSQL stores no NUL byte: without this, a command or login name containing one would leave no audit entry.
func noNUL(s string) string { return strings.ReplaceAll(s, "\x00", "␀") }

func cleanDetail(d map[string]any) (map[string]any, error) {
	b, err := json.Marshal(d)
	if err != nil || !bytes.Contains(b, []byte(`\u0000`)) {
		return d, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	clean(out)
	return out, nil
}

func clean(v any) any {
	switch x := v.(type) {
	case string:
		return noNUL(x)
	case map[string]any:
		for k, item := range x {
			x[k] = clean(item)
		}
	case []any:
		for i, item := range x {
			x[i] = clean(item)
		}
	}
	return v
}

// List restituisce le voci più recenti per prime.
func (l *Log) List(ctx context.Context, limit int) ([]Entry, error) {
	return l.Query(ctx, Filter{Limit: limit})
}

// Query filters audit entries server-side, returning the most recent first.
func (l *Log) Query(ctx context.Context, f Filter) ([]Entry, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	where := []string{"1=1"}
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + q + "%"
		args = append(args, like)
		n := len(args)
		where = append(where, fmt.Sprintf("(actor ILIKE $%d OR target ILIKE $%d OR action ILIKE $%d OR ip ILIKE $%d)", n, n, n, n))
	}
	if a := strings.TrimSpace(f.Action); a != "" {
		add("action = $%d", a)
	}
	if o := strings.TrimSpace(f.Outcome); o != "" {
		add("outcome = $%d", o)
	}
	if f.ActorID != 0 {
		add("actor_id = $%d", f.ActorID)
	}
	if f.From != nil {
		add("at >= $%d", *f.From)
	}
	if f.To != nil {
		add("at <= $%d", *f.To)
	}
	args = append(args, f.Limit, f.Offset)
	sql := fmt.Sprintf(
		`SELECT id, at, actor, actor_id, action, target, ip, outcome, detail
		 FROM audit_log WHERE %s ORDER BY id DESC LIMIT $%d OFFSET $%d`,
		strings.Join(where, " AND "), len(args)-1, len(args),
	)
	rows, err := l.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.At, &e.Actor, &e.ActorID, &e.Action, &e.Target, &e.IP, &e.Outcome, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
