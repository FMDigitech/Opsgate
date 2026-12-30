// Package approvals è la coda di approvazione: un comando che la policy non lascia partire aspetta
// la decisione di una persona. Una richiesta scade dopo TTL.
package approvals

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	StatusPending  = "pending"
	StatusDenied   = "denied"
	StatusExecuted = "executed"
	StatusExpired  = "expired" // derivato: pending oltre il TTL
	StatusRunning  = "running" // derivato: approvata ma senza ancora un risultato
)

// TTL: oltre questo tempo una richiesta non può più essere approvata.
const TTL = time.Hour

var ErrNotFound = errors.New("approval not found")

type Approval struct {
	ClusterID      int64           `json:"cluster_id,omitempty"`
	PVEID          int64           `json:"pve_id,omitempty"`
	ID             int64           `json:"id"`
	CreatedAt      time.Time       `json:"created_at"`
	UserID         int64           `json:"user_id"`
	UserEmail      string          `json:"user_email"`
	Via            string          `json:"via"`
	HostID         int64           `json:"host_id"`
	HostName       string          `json:"host_name"`
	Command        string          `json:"command"`
	Class          string          `json:"class"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	Status         string          `json:"status"`
	DecidedBy      *string         `json:"decided_by"`
	DecidedAt      *time.Time      `json:"decided_at"`
	Result         json.RawMessage `json:"result,omitempty"`
	Op             json.RawMessage `json:"op,omitempty"` // modifica di file in attesa (command ne è la descrizione)
}

type Store struct{ db *pgxpool.Pool }

func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

// status è calcolato in lettura: nessun job di pulizia, le richieste scadute restano visibili come "expired".
const selectCols = `a.id, a.created_at, a.user_id, u.email, a.via, COALESCE(a.host_id,0), COALESCE(a.cluster_id,0), COALESCE(a.pve_id,0), COALESCE(h.name,k.name,p.name), a.command, a.class, a.timeout_seconds,
	CASE WHEN a.status = 'pending' AND a.created_at < now() - make_interval(secs => $1) THEN 'expired' ELSE a.status END,
	d.email, a.decided_at, a.result, a.op`
const from = ` FROM approvals a JOIN users u ON u.id = a.user_id LEFT JOIN hosts h ON h.id = a.host_id LEFT JOIN k8s_clusters k ON k.id=a.cluster_id LEFT JOIN pve_servers p ON p.id=a.pve_id LEFT JOIN users d ON d.id = a.decided_by`

func scan(row pgx.Row) (*Approval, error) {
	var a Approval
	err := row.Scan(&a.ID, &a.CreatedAt, &a.UserID, &a.UserEmail, &a.Via, &a.HostID, &a.ClusterID, &a.PVEID, &a.HostName, &a.Command, &a.Class,
		&a.TimeoutSeconds, &a.Status, &a.DecidedBy, &a.DecidedAt, &a.Result, &a.Op)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if a.Status == StatusExecuted && a.Result == nil {
		a.Status = StatusRunning // approvata, il comando sta ancora girando
	}
	return &a, err
}

func (s *Store) Create(ctx context.Context, userID int64, via string, hostID int64, command, class string, timeoutSeconds int) (int64, error) {
	return s.CreateOp(ctx, userID, via, hostID, command, class, timeoutSeconds, nil, "")
}

// CreateOp accoda una modifica di file: op è l'operazione da eseguire, command la sua descrizione per chi approva,
// payload il contenuto (già cifrato) di un file da scrivere, vuoto se non serve.
func (s *Store) CreateOp(ctx context.Context, userID int64, via string, hostID int64, command, class string, timeoutSeconds int, op json.RawMessage, payload string) (int64, error) {
	// Pulizia pigra: il contenuto di richieste scadute non deve restare nel database.
	s.db.Exec(ctx, `UPDATE approvals SET payload = NULL WHERE payload IS NOT NULL AND created_at < now() - make_interval(secs => $1)`, TTL.Seconds())
	var id int64
	err := s.db.QueryRow(ctx,
		`INSERT INTO approvals (user_id, via, host_id, command, class, timeout_seconds, op, payload) VALUES ($1,$2,$3,$4,$5,$6,$7, NULLIF($8,'')) RETURNING id`,
		userID, via, hostID, command, class, timeoutSeconds, op, payload).Scan(&id)
	return id, err
}

// Payload restituisce il contenuto cifrato in attesa (vuoto se non c'è). Va letto prima di Decide, che lo azzera.
func (s *Store) Payload(ctx context.Context, id int64) (string, error) {
	var p *string
	err := s.db.QueryRow(ctx, `SELECT payload FROM approvals WHERE id = $1`, id).Scan(&p)
	if p == nil {
		return "", err
	}
	return *p, err
}

func (s *Store) Get(ctx context.Context, id int64) (*Approval, error) {
	return scan(s.db.QueryRow(ctx, `SELECT `+selectCols+from+` WHERE a.id = $2`, TTL.Seconds(), id))
}

// List restituisce le richieste più recenti per prime.
func (s *Store) List(ctx context.Context, limit int) ([]Approval, error) {
	rows, err := s.db.Query(ctx, `SELECT `+selectCols+from+` ORDER BY a.id DESC LIMIT $2`, TTL.Seconds(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Approval{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// Decide chiude una richiesta ancora valida. Restituisce false se è già stata decisa o è scaduta:
// l'UPDATE condizionato impedisce che due persone la approvino (ed eseguano) insieme.
func (s *Store) Decide(ctx context.Context, id, deciderID int64, approve bool) (bool, error) {
	status := StatusDenied
	if approve {
		status = StatusExecuted // il risultato arriva subito dopo con SetResult
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE approvals SET status = $2, decided_by = $3, decided_at = now(), payload = NULL
		 WHERE id = $1 AND status = 'pending' AND created_at >= now() - make_interval(secs => $4)`,
		id, status, deciderID, TTL.Seconds())
	return tag.RowsAffected() == 1, err
}

func (s *Store) SetResult(ctx context.Context, id int64, result any) error {
	b, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE approvals SET result = $2 WHERE id = $1`, id, json.RawMessage(b))
	return err
}

func (s *Store) CreateRestart(ctx context.Context, userID, clusterID int64, description string, op json.RawMessage) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `INSERT INTO approvals (user_id,via,cluster_id,command,class,timeout_seconds,op)
 VALUES ($1,'ui',$2,$3,'root',45,$4) RETURNING id`, userID, clusterID, description, op).Scan(&id)
	return id, err
}

// CreatePVE queues a Proxmox guest action: op is the pve.Request, command its description for the approver.
func (s *Store) CreatePVE(ctx context.Context, userID int64, via string, pveID int64, description, class string, op json.RawMessage) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `INSERT INTO approvals (user_id,via,pve_id,command,class,timeout_seconds,op)
 VALUES ($1,$2,$3,$4,$5,45,$6) RETURNING id`, userID, via, pveID, description, class, op).Scan(&id)
	return id, err
}
