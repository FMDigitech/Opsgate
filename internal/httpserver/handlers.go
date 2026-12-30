package httpserver

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/auth"
	"github.com/FMDigitech/opsgate/internal/credentials"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.isHTTPS(r),
	})
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.Users.Count(r.Context())
	if err != nil {
		s.Log.Error("setup status", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	// The names are public: the sign-in page lets people choose where their account is.
	type choice struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	dirs := []choice{}
	if n > 0 && s.Realms != nil {
		list, err := s.Realms.List(r.Context())
		if err != nil {
			s.Log.Error("setup status", "error", err)
			writeErr(w, 500, "internal error")
			return
		}
		for _, d := range list {
			if d.Enabled {
				dirs = append(dirs, choice{d.ID, d.Name})
			}
		}
	}
	writeJSON(w, 200, map[string]any{"needs_setup": n == 0, "directories": dirs})
}

// setupAdmin creates the initial administrator account from the web UI when the database has no users yet,
// then signs the new administrator in immediately.
func (s *Server) setupAdmin(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.loginLimit.Allow(ip) {
		s.Log.Warn("setup rate limited", "ip", ip)
		writeErr(w, 429, "too many attempts, retry in a minute")
		return
	}
	var req struct{ Email, Password string }
	if !decode(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > 254 {
		writeErr(w, 400, "invalid email")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	u, err := s.Users.CreateInitialAdmin(r.Context(), email, hash)
	switch {
	case errors.Is(err, users.ErrAlreadySetup):
		s.record(r, nil, "auth.setup", email, audit.OutcomeDenied, map[string]any{"reason": "setup already completed"})
		writeErr(w, 409, "setup already completed")
		return
	case err != nil:
		s.Log.Error("setup admin failed", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	token, err := s.Auth.IssueToken(u.ID, u.TokenVersion)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	if err := s.record(r, u, "auth.setup", u.Email, audit.OutcomeOK, map[string]any{"role": u.Role}); err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	s.setSession(w, r, token, int(s.Auth.TTL()/time.Second))
	writeJSON(w, 201, u)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.loginLimit.Allow(ip) {
		s.Log.Warn("login rate limited", "ip", ip) // non nell'audit: un attacco lo riempirebbe
		writeErr(w, 429, "too many attempts, retry in a minute")
		return
	}
	var req struct {
		Email, Password string
		Realm           *int64 // where the account is: 0 = OpsGate, a directory's id, missing = find out
	}
	if !decode(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if len(email) > 254 {
		email = email[:254]
	}

	u, err := s.Auth.Authenticate(r.Context(), req.Realm, email, req.Password)
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrInactive):
		// "invalid credentials", "user inactive" or the directory's reason ("invalid credentials: not in a group mapped to a role")
		s.record(r, nil, "auth.login", email, audit.OutcomeDenied, map[string]any{"reason": err.Error()})
		writeErr(w, 401, "invalid credentials") // stessa risposta per ogni motivo
		return
	case err != nil:
		s.Log.Error("login failed", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	token, err := s.Auth.IssueToken(u.ID, u.TokenVersion)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	// Login senza audit = niente sessione.
	if err := s.record(r, u, "auth.login", u.Email, audit.OutcomeOK, nil); err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	s.setSession(w, r, token, int(s.Auth.TTL()/time.Second))
	writeJSON(w, 200, u)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		if u, err := s.Auth.UserFromToken(r.Context(), c.Value); err == nil {
			_ = s.Users.BumpTokenVersion(r.Context(), u.ID)
			s.record(r, u, "auth.logout", u.Email, audit.OutcomeOK, nil)
		}
	}
	s.setSession(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, _ *http.Request, u *users.User) { writeJSON(w, 200, u) }

// changeOwnPassword lets a signed-in local user update their own password after verifying the current one.
// Other open sessions are invalidated via token_version, while the current browser receives a fresh cookie.
func (s *Server) changeOwnPassword(w http.ResponseWriter, r *http.Request, u *users.User) {
	if u.RealmID != nil {
		writeErr(w, 400, users.ErrNotLocal.Error())
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decode(w, r, &req) {
		return
	}
	if _, err := s.Auth.Authenticate(r.Context(), nil, u.Email, req.CurrentPassword); err != nil {
		s.record(r, u, "auth.password_change", u.Email, audit.OutcomeDenied, map[string]any{"reason": "wrong current password"})
		writeErr(w, 401, "current password is incorrect")
		return
	}
	if req.NewPassword == req.CurrentPassword {
		writeErr(w, 400, "the new password must differ from the current one")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.Users.SetPassword(r.Context(), u.ID, hash); err != nil {
		s.Log.Error("own password change", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	if u.MustChangePassword && s.InitialAdminFile != "" {
		if err := os.Remove(s.InitialAdminFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.Log.Error("remove initial credentials file", "error", err)
		}
	}
	updated, err := s.Users.GetByID(r.Context(), u.ID)
	if err != nil {
		s.Log.Error("reload user after password change", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	token, err := s.Auth.IssueToken(updated.ID, updated.TokenVersion)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	s.record(r, updated, "auth.password_change", updated.Email, audit.OutcomeOK, nil)
	s.setSession(w, r, token, int(s.Auth.TTL()/time.Second))
	w.WriteHeader(http.StatusNoContent)
}

func csvSafe(v string) string {
	if len(v) > 0 {
		switch v[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + v
		}
	}
	return v
}

func parseAuditTime(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return &t
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return &t
	}
	return nil
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request, u *users.User) {
	q := r.URL.Query()
	limit := 200
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		limit = min(v, 1000)
	}
	offset := 0
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v > 0 {
		offset = v
	}
	f := audit.Filter{
		Limit:   limit,
		Offset:  offset,
		Query:   q.Get("q"),
		Action:  q.Get("action"),
		Outcome: q.Get("outcome"),
		From:    parseAuditTime(q.Get("from")),
		To:      parseAuditTime(q.Get("to")),
	}
	entries, err := s.auditFor(r.Context(), u, f)
	if err != nil {
		s.Log.Error("audit list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	switch q.Get("format") {
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="opsgate-audit.csv"`)
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "at", "actor", "action", "target", "ip", "outcome", "detail"})
		for _, e := range entries {
			det := ""
			if len(e.Detail) > 0 {
				if b, merr := json.Marshal(e.Detail); merr == nil {
					det = string(b)
				}
			}
			_ = cw.Write([]string{
				strconv.FormatInt(e.ID, 10),
				e.At.UTC().Format(time.RFC3339),
				csvSafe(e.Actor),
				csvSafe(e.Action),
				csvSafe(e.Target),
				csvSafe(e.IP),
				csvSafe(e.Outcome),
				csvSafe(det),
			})
		}
		cw.Flush()
		return
	case "json":
		w.Header().Set("Content-Disposition", `attachment; filename="opsgate-audit.json"`)
	}
	writeJSON(w, 200, entries)
}

func (s *Server) listCredentials(w http.ResponseWriter, r *http.Request, u *users.User) {
	list, err := s.credentialsFor(r.Context(), u)
	if err != nil {
		s.Log.Error("credentials list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createCredential(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct{ Name, Kind, Username, Secret, Passphrase string }
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Username = strings.TrimSpace(req.Username)
	c, err := s.Creds.Create(r.Context(), req.Name, req.Kind, req.Username, req.Secret, req.Passphrase, u.ID)
	switch {
	case errors.Is(err, credentials.ErrInvalid):
		writeErr(w, 400, err.Error())
	case errors.Is(err, credentials.ErrNameTaken):
		writeErr(w, 409, err.Error())
	case err != nil:
		s.Log.Error("credential create", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "credential.create", c.Name, audit.OutcomeOK, map[string]any{"kind": c.Kind, "encrypted_key": c.HasPassphrase})
		writeJSON(w, 201, c)
	}
}

func (s *Server) deleteCredential(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid id")
		return
	}
	name, err := s.Creds.Delete(r.Context(), id)
	switch {
	case errors.Is(err, credentials.ErrNotFound):
		writeErr(w, 404, "credential not found")
	case errors.Is(err, credentials.ErrInUse):
		writeErr(w, 409, err.Error())
	case err != nil:
		s.Log.Error("credential delete", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "credential.delete", name, audit.OutcomeOK, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, _ *users.User) {
	list, err := s.Users.List(r.Context())
	if err != nil {
		s.Log.Error("users list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request, actor *users.User) {
	var req struct {
		Email, Password string
		Role            users.Role
	}
	if !decode(w, r, &req) {
		return
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if addr, err := mail.ParseAddress(req.Email); err != nil || addr.Address != req.Email || len(req.Email) > 254 {
		writeErr(w, 400, "invalid email")
		return
	}
	if !req.Role.Valid() {
		writeErr(w, 400, "role must be admin, operator, or readonly")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	u, err := s.Users.Create(r.Context(), req.Email, hash, req.Role)
	switch {
	case errors.Is(err, users.ErrEmailTaken):
		writeErr(w, 409, err.Error())
	case err != nil:
		s.Log.Error("user create", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, actor, "user.create", u.Email, audit.OutcomeOK, map[string]any{"role": u.Role})
		writeJSON(w, 201, u)
	}
}
