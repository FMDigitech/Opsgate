package httpserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/credentials"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/users"
)

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid id")
		return 0, false
	}
	return id, true
}

// inventoryErr traduce gli errori dell'inventario in risposte HTTP.
func (s *Server) inventoryErr(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, inventory.ErrInvalid):
		writeErr(w, 400, strings.TrimPrefix(err.Error(), inventory.ErrInvalid.Error()+": "))
	case errors.Is(err, inventory.ErrNameTaken):
		writeErr(w, 409, "name already in use")
	case errors.Is(err, inventory.ErrNotFound):
		writeErr(w, 404, "not found")
	default:
		s.Log.Error(what, "error", err)
		writeErr(w, 500, "internal error")
	}
}

// ---- gruppi ----

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request, u *users.User) {
	list, err := s.groupsFor(r.Context(), u)
	if err != nil {
		s.inventoryErr(w, "groups list", err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct{ Name string }
	if !decode(w, r, &req) {
		return
	}
	g, err := s.Inventory.CreateGroup(r.Context(), strings.TrimSpace(req.Name))
	if err != nil {
		s.inventoryErr(w, "group create", err)
		return
	}
	s.record(r, u, "group.create", g.Name, audit.OutcomeOK, nil)
	writeJSON(w, 201, g)
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.Inventory.DeleteGroup(r.Context(), id)
	if err != nil {
		s.inventoryErr(w, "group delete", err)
		return
	}
	s.record(r, u, "group.delete", name, audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---- tag ----

func (s *Server) listTags(w http.ResponseWriter, r *http.Request, u *users.User) {
	list, err := s.tagsFor(r.Context(), u)
	if err != nil {
		s.inventoryErr(w, "tags list", err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createTag(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct{ Name, Color string }
	if !decode(w, r, &req) {
		return
	}
	t, err := s.Inventory.CreateTag(r.Context(), strings.TrimSpace(req.Name), req.Color)
	if err != nil {
		s.inventoryErr(w, "tag create", err)
		return
	}
	s.record(r, u, "tag.create", t.Name, audit.OutcomeOK, map[string]any{"color": t.Color})
	writeJSON(w, 201, t)
}

func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.Inventory.DeleteTag(r.Context(), id)
	if err != nil {
		s.inventoryErr(w, "tag delete", err)
		return
	}
	s.record(r, u, "tag.delete", name, audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---- host ----

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request, u *users.User) {
	list, err := s.hostsFor(r.Context(), u)
	if err != nil {
		s.inventoryErr(w, "hosts list", err)
		return
	}
	writeJSON(w, 200, list)
}

func decodeHost(w http.ResponseWriter, r *http.Request) (inventory.HostInput, bool) {
	in := inventory.HostInput{Port: 22, Profile: "restricted"}
	if !decode(w, r, &in) {
		return in, false
	}
	in.Name, in.Address, in.Username = strings.TrimSpace(in.Name), strings.TrimSpace(in.Address), strings.TrimSpace(in.Username)
	return in, true
}

// applyCredentialUsername fills an empty host username from the selected saved credential.
func (s *Server) applyCredentialUsername(r *http.Request, in *inventory.HostInput) {
	if in.CredentialID == 0 || in.Username != "" {
		return
	}
	if c, err := s.Creds.Get(r.Context(), in.CredentialID); err == nil && c.Username != "" {
		in.Username = c.Username
	}
}

// inlineCredential: se il form host porta una password e nessuna credenziale scelta, la salva come credenziale
// cifrata "<host> password" e la collega all'host. ok=false: la risposta di errore è già stata scritta.
// shortcut: non è una sola transazione; se il salvataggio dell'host fallisce, dropInlineCredential la cancella.
func (s *Server) inlineCredential(w http.ResponseWriter, r *http.Request, u *users.User, in *inventory.HostInput) (*credentials.Credential, bool) {
	if in.Password == "" || in.CredentialID != 0 {
		return nil, true
	}
	if err := in.Validate(); err != nil { // niente credenziali orfane per un host comunque rifiutato
		s.inventoryErr(w, "host create", err)
		return nil, false
	}
	c, err := s.Creds.Create(r.Context(), in.Name+" password", credentials.KindPassword, in.Username, in.Password, "", u.ID)
	switch {
	case errors.Is(err, credentials.ErrInvalid):
		writeErr(w, 400, err.Error())
	case errors.Is(err, credentials.ErrNameTaken):
		writeErr(w, 409, err.Error()+": choose it from the list")
	case err != nil:
		s.Log.Error("inline credential", "error", err)
		writeErr(w, 500, "internal error")
	default:
		in.CredentialID = c.ID
		return c, true
	}
	return nil, false
}

func (s *Server) dropInlineCredential(r *http.Request, c *credentials.Credential) {
	if c != nil {
		if _, err := s.Creds.Delete(context.WithoutCancel(r.Context()), c.ID); err != nil {
			s.Log.Error("inline credential cleanup", "error", err)
		}
	}
}

func (s *Server) recordInlineCredential(r *http.Request, u *users.User, c *credentials.Credential) {
	if c != nil {
		s.record(r, u, "credential.create", c.Name, audit.OutcomeOK, map[string]any{"kind": c.Kind, "via": "host form"})
	}
}

func (s *Server) createHost(w http.ResponseWriter, r *http.Request, u *users.User) {
	in, ok := decodeHost(w, r)
	if !ok {
		return
	}
	s.applyCredentialUsername(r, &in)
	cred, ok := s.inlineCredential(w, r, u, &in)
	if !ok {
		return
	}
	h, err := s.Inventory.CreateHost(r.Context(), in)
	if err != nil {
		s.dropInlineCredential(r, cred)
		s.inventoryErr(w, "host create", err)
		return
	}
	s.recordInlineCredential(r, u, cred)
	s.record(r, u, "host.create", h.Name, audit.OutcomeOK, map[string]any{"address": h.Address, "profile": h.Profile})
	writeJSON(w, 201, h)
}

func (s *Server) updateHost(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	in, ok := decodeHost(w, r)
	if !ok {
		return
	}
	s.applyCredentialUsername(r, &in)
	cred, ok := s.inlineCredential(w, r, u, &in)
	if !ok {
		return
	}
	h, err := s.Inventory.UpdateHost(r.Context(), id, in)
	if err != nil {
		s.dropInlineCredential(r, cred)
		s.inventoryErr(w, "host update", err)
		return
	}
	s.recordInlineCredential(r, u, cred)
	s.record(r, u, "host.update", h.Name, audit.OutcomeOK, map[string]any{"address": h.Address, "profile": h.Profile})
	writeJSON(w, 200, h)
}

func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.Inventory.DeleteHost(r.Context(), id)
	if err != nil {
		s.inventoryErr(w, "host delete", err)
		return
	}
	s.record(r, u, "host.delete", name, audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) resetHostKey(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.Inventory.ResetHostKey(r.Context(), id)
	if err != nil {
		s.inventoryErr(w, "host key reset", err)
		return
	}
	s.record(r, u, "host.reset_hostkey", name, audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) hostRuns(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	limit := 50
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = min(v, 200)
	}
	if _, err := s.hostFor(r.Context(), u, id); err != nil {
		s.inventoryErr(w, "host get", err)
		return
	}
	list, err := s.Runs.ListByHost(r.Context(), id, limit)
	if err != nil {
		s.Log.Error("runs list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) listFolders(w http.ResponseWriter, r *http.Request, u *users.User) {
	items, err := s.foldersFor(r.Context(), u)
	if err != nil {
		s.inventoryErr(w, "list folders", err)
		return
	}
	writeJSON(w, 200, items)
}

func (s *Server) createFolder(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct {
		Name     string `json:"name"`
		ParentID *int64 `json:"parent_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	f, err := s.Inventory.CreateFolder(r.Context(), req.Name, req.ParentID)
	if err != nil {
		s.inventoryErr(w, "create folder", err)
		return
	}
	s.record(r, u, "folder.create", f.Name, audit.OutcomeOK, map[string]any{"id": f.ID, "parent_id": f.ParentID})
	writeJSON(w, 201, f)
}

func (s *Server) deleteFolder(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.Inventory.DeleteFolder(r.Context(), id)
	if err != nil {
		s.inventoryErr(w, "delete folder", err)
		return
	}
	s.record(r, u, "folder.delete", name, audit.OutcomeOK, map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}
