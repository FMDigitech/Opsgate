package httpserver

import (
	"errors"
	"net/http"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/tokens"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request, _ *users.User) {
	list, err := s.Tokens.List(r.Context())
	if err != nil {
		s.Log.Error("tokens list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

// createToken restituisce il token in chiaro: è l'unica volta che si può leggere.
func (s *Server) createToken(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct{ Name, Level string }
	if !decode(w, r, &req) {
		return
	}
	plain, t, err := s.Tokens.Create(r.Context(), u.ID, req.Name, req.Level)
	switch {
	case errors.Is(err, tokens.ErrInvalid):
		writeErr(w, 400, "name (1-100 characters) and level (read, exec or privileged) are required")
	case err != nil:
		s.Log.Error("token create", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "token.create", t.Name, audit.OutcomeOK, map[string]any{"level": t.Level})
		writeJSON(w, 201, map[string]any{"token": plain, "info": t})
	}
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.Tokens.Revoke(r.Context(), id)
	switch {
	case errors.Is(err, tokens.ErrNotFound):
		writeErr(w, 404, "token not found or already revoked")
	case err != nil:
		s.Log.Error("token revoke", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "token.revoke", name, audit.OutcomeOK, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}
