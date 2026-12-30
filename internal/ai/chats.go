package ai

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrSessionNotFound = errors.New("chat session not found")

type Session struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updated_at"`
}

type StoredMessage struct {
	Role  string          `json:"role"`
	Text  string          `json:"content"`
	Steps json.RawMessage `json:"steps,omitempty"`
	At    time.Time       `json:"at"`
}

type body struct {
	Text  string          `json:"text"`
	Steps json.RawMessage `json:"steps,omitempty"`
}

func (s *Store) CreateSession(ctx context.Context, userID int64, title string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `INSERT INTO chat_sessions (user_id, title) VALUES ($1, $2) RETURNING id`, userID, title).Scan(&id)
	return id, err
}

func (s *Store) ListSessions(ctx context.Context, userID int64) ([]Session, error) {
	rows, err := s.db.Query(ctx, `SELECT id, title, updated_at FROM chat_sessions WHERE user_id = $1 ORDER BY updated_at DESC LIMIT 200`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var x Session
		if err := rows.Scan(&x.ID, &x.Title, &x.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Messages restituisce gli ultimi limit messaggi (default 200) di una sessione dell'utente (ErrSessionNotFound se non è sua).
func (s *Store) Messages(ctx context.Context, userID, sessionID int64, limit int) ([]StoredMessage, error) {
	var owner int64
	if err := s.db.QueryRow(ctx, `SELECT user_id FROM chat_sessions WHERE id = $1`, sessionID).Scan(&owner); errors.Is(err, pgx.ErrNoRows) || (err == nil && owner != userID) {
		return nil, ErrSessionNotFound
	} else if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := s.db.Query(ctx, `SELECT role, body, created_at FROM chat_messages WHERE session_id = $1 ORDER BY id DESC LIMIT $2`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StoredMessage{}
	for rows.Next() {
		var m StoredMessage
		var sealed string
		if err := rows.Scan(&m.Role, &sealed, &m.At); err != nil {
			return nil, err
		}
		plain, err := s.box.Open(sealed)
		if err != nil {
			return nil, err
		}
		var b body
		if err := json.Unmarshal(plain, &b); err != nil {
			return nil, err
		}
		m.Text, m.Steps = b.Text, b.Steps
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func (s *Store) AddMessage(ctx context.Context, sessionID int64, role, text string, steps any) error {
	var rawSteps json.RawMessage
	if steps != nil {
		rawSteps, _ = json.Marshal(steps)
	}
	plain, _ := json.Marshal(body{text, rawSteps})
	sealed, err := s.box.Seal(plain)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO chat_messages (session_id, role, body) VALUES ($1, $2, $3)`, sessionID, role, sealed); err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE chat_sessions SET updated_at = now() WHERE id = $1`, sessionID)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, userID, sessionID int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM chat_sessions WHERE id = $1 AND user_id = $2`, sessionID, userID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrSessionNotFound
	}
	return err
}
