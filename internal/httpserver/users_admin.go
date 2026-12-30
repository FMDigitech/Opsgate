package httpserver

import (
	"errors"
	"net/http"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/auth"
	"github.com/FMDigitech/opsgate/internal/users"
)

// updateUser changes a role and/or switches an account on or off. Nobody edits their own account (no lockout by mistake),
// the last working local administrator is never demoted or disabled, and the role of a directory user comes from
// the directory groups, so it is not edited here.
func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, actor *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Role   *users.Role
		Active *bool
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Role == nil && req.Active == nil {
		writeErr(w, 400, "give a role and/or active")
		return
	}
	if req.Role != nil && !req.Role.Valid() {
		writeErr(w, 400, "role must be admin, operator or readonly")
		return
	}
	target, err := s.Users.GetByID(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "user not found")
		return
	}
	deny := func(code int, msg string) {
		s.record(r, actor, "user.update", target.Email, audit.OutcomeDenied, map[string]any{"reason": msg})
		writeErr(w, code, msg)
	}
	switch {
	case target.ID == actor.ID:
		deny(400, "you cannot change your own account: ask another administrator")
		return
	case req.Role != nil && target.RealmID != nil:
		deny(400, "the role of a directory user comes from the directory groups (Users > Directory)")
		return
	}
	losesAdmin := (req.Role != nil && *req.Role != users.RoleAdmin) || (req.Active != nil && !*req.Active)
	if target.Role == users.RoleAdmin && target.Active && target.RealmID == nil && losesAdmin {
		if n, err := s.Users.ActiveLocalAdmins(r.Context()); err != nil || n <= 1 {
			deny(409, "this is the last local administrator: make another local account an administrator first")
			return
		}
	}
	u, err := s.Users.Update(r.Context(), id, req.Role, req.Active)
	if err != nil {
		s.Log.Error("user update", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	s.record(r, actor, "user.update", u.Email, audit.OutcomeOK, map[string]any{"role": u.Role, "active": u.Active, "was_role": target.Role, "was_active": target.Active})
	writeJSON(w, 200, u)
}

// setUserPassword resets the password of a local account and invalidates its active sessions.
func (s *Server) setUserPassword(w http.ResponseWriter, r *http.Request, actor *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct{ Password string }
	if !decode(w, r, &req) {
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	target, err := s.Users.GetByID(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "user not found")
		return
	}
	switch err := s.Users.SetPassword(r.Context(), id, hash); {
	case errors.Is(err, users.ErrNotLocal):
		writeErr(w, 400, err.Error())
	case err != nil:
		s.Log.Error("user password", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, actor, "user.password_reset", target.Email, audit.OutcomeOK, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}
