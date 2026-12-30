package httpserver

// Accesso con la directory aziendale (Active Directory / LDAP): configurazione dei "realm" e mappatura gruppi -> ruoli.
// La password dell'account di servizio sta cifrata nel DB e non torna mai al browser; il certificato del server è
// fissato per impronta SHA-256 (come per Proxmox). Niente viene scritto nella directory.

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/directory"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) listRealms(w http.ResponseWriter, r *http.Request, _ *users.User) {
	list, err := s.Realms.List(r.Context())
	if err != nil {
		s.Log.Error("realms list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

// detectRealm fills in the directory settings from a server or domain name; nothing is saved and no password is involved.
func (s *Server) detectRealm(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct{ Host string }
	if !decode(w, r, &req) {
		return
	}
	d, err := directory.Detect(req.Host)
	if err != nil {
		s.record(r, u, "realm.detect", req.Host, audit.OutcomeError, map[string]any{"error": errText(err)})
		writeErr(w, 400, errText(err))
		return
	}
	s.record(r, u, "realm.detect", req.Host, audit.OutcomeOK, map[string]any{"url": d.URL, "domain": d.Domain})
	writeJSON(w, 200, d)
}

func (s *Server) createRealm(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct {
		Name         string `json:"name"`
		URL          string `json:"url"`
		Fingerprint  string `json:"fingerprint"`
		Kind         string `json:"kind"` // ad (default) or ldap: picks the default user filter
		BaseDN       string `json:"base_dn"`
		BindDN       string `json:"bind_dn"`
		BindPassword string `json:"bind_password"`
		UserFilter   string `json:"user_filter"`
		Nested       bool   `json:"nested"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	fail := func(msg string) {
		s.record(r, u, "realm.create", req.Name, audit.OutcomeError, map[string]any{"error": msg})
		writeErr(w, 400, msg)
	}
	realm := directory.Realm{Name: req.Name, BaseDN: strings.TrimSpace(req.BaseDN), BindDN: strings.TrimSpace(req.BindDN),
		BindSecret: req.BindPassword, UserFilter: strings.TrimSpace(req.UserFilter), Nested: req.Nested}
	var err error
	if realm.URL, err = directory.NormalizeURL(req.URL); err != nil {
		fail(err.Error())
		return
	}
	switch {
	case len(realm.Name) < 1 || len(realm.Name) > 60 || strings.ContainsAny(realm.Name, "@ \t"):
		fail("name must be 1-60 characters, without spaces or @ (it becomes the suffix of accounts that have no email)")
		return
	case realm.BaseDN == "" || realm.BindDN == "" || realm.BindSecret == "" || len(realm.BaseDN) > 500 || len(realm.BindDN) > 500:
		fail("base DN, service account DN and its password are required")
		return
	}
	if req.Kind != "ldap" {
		realm.BindDN = directory.QualifyLogin(realm.BindDN, realm.BaseDN)
	}
	if realm.UserFilter == "" {
		realm.UserFilter = map[string]string{"ldap": directory.FilterLDAP}[req.Kind]
		if realm.UserFilter == "" {
			realm.UserFilter = directory.FilterAD
		}
	} else if !strings.Contains(realm.UserFilter, "%s") || !strings.HasPrefix(realm.UserFilter, "(") {
		fail("the user filter must be an LDAP filter in parentheses that contains %s")
		return
	}
	seen := "" // con Kerberos non c'è certificato: il server si dimostra con il ticket
	if !directory.IsKerberos(realm.URL) {
		if seen, err = directory.Probe(realm.URL); err != nil {
			fail("cannot reach the directory: " + errText(err))
			return
		}
	}
	// con un'impronta data a mano il collegamento è verificato; senza, si fissa quella vista ora
	realm.Fingerprint = seen
	if strings.TrimSpace(req.Fingerprint) != "" {
		want, err := pve.NormalizeFingerprint(req.Fingerprint)
		if err != nil {
			fail("fingerprint must be a SHA-256 value")
			return
		}
		if want != seen {
			fail("the certificate fingerprint does not match the one you entered")
			return
		}
	}
	if err := realm.Check(); err != nil {
		fail(errText(err))
		return
	}
	v, err := s.Realms.Create(r.Context(), realm, u.ID)
	switch {
	case errors.Is(err, directory.ErrNameTaken):
		writeErr(w, 409, err.Error())
	case err != nil:
		s.Log.Error("realm create", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "realm.create", v.Name, audit.OutcomeOK, map[string]any{"url": v.URL, "fingerprint": v.Fingerprint, "fingerprint_confirmed": req.Fingerprint != ""})
		writeJSON(w, 201, v)
	}
}

func (s *Server) realmErr(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, directory.ErrNotFound):
		writeErr(w, 404, err.Error())
	case errors.Is(err, directory.ErrInUse):
		writeErr(w, 409, err.Error())
	default:
		s.Log.Error(what, "error", err)
		writeErr(w, 500, "internal error")
	}
}

// putRealmMappings replaces the list that gives directory groups a role. Whoever is in none of them cannot sign in.
func (s *Server) putRealmMappings(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct{ Mappings []directory.Mapping }
	if !decode(w, r, &req) {
		return
	}
	if len(req.Mappings) > 200 {
		writeErr(w, 400, "too many mappings (200 at most)")
		return
	}
	limited := 0
	for i := range req.Mappings {
		m := &req.Mappings[i]
		m.GroupDN = strings.TrimSpace(m.GroupDN)
		if m.GroupDN == "" || len(m.GroupDN) > 500 || !strings.Contains(m.GroupDN, "=") || !m.Role.Valid() {
			writeErr(w, 400, "each mapping needs a group DN and a role (admin, operator or readonly)")
			return
		}
		if m.Role == users.RoleAdmin && (m.FolderIDs != nil || m.Sections != nil) {
			writeErr(w, 400, "administrators have no limits: use the operator or read-only role to limit a group")
			return
		}
		for _, sec := range m.Sections {
			if !slices.Contains(users.Sections, sec) {
				writeErr(w, 400, "unknown section "+clip(sec, 50))
				return
			}
		}
		if m.FolderIDs != nil || m.Sections != nil {
			limited++
		}
	}
	v, err := s.Realms.View(r.Context(), id)
	if err == nil {
		err = s.Realms.SetMappings(r.Context(), id, req.Mappings)
	}
	if err != nil {
		s.realmErr(w, "realm mappings", err)
		return
	}
	s.record(r, u, "realm.mappings", v.Name, audit.OutcomeOK, map[string]any{"count": len(req.Mappings), "limited": limited})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) patchRealm(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct{ Enabled *bool }
	if !decode(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		writeErr(w, 400, "give enabled")
		return
	}
	name, err := s.Realms.SetEnabled(r.Context(), id, *req.Enabled)
	if err != nil {
		s.realmErr(w, "realm enable", err)
		return
	}
	s.record(r, u, "realm.update", name, audit.OutcomeOK, map[string]any{"enabled": *req.Enabled})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteRealm(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.Realms.Delete(r.Context(), id)
	if err != nil {
		s.realmErr(w, "realm delete", err)
		return
	}
	s.record(r, u, "realm.delete", name, audit.OutcomeOK, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) realmGroups(w http.ResponseWriter, r *http.Request, _ *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	realm, err := s.Realms.Realm(r.Context(), id)
	if err != nil {
		s.realmErr(w, "realm get", err)
		return
	}
	groups, err := realm.Groups(r.URL.Query().Get("q"))
	if err != nil {
		writeErr(w, 502, errText(err))
		return
	}
	writeJSON(w, 200, groups)
}

// realmLookup shows, without a password, which groups a person is in and which role that gives them: a way to test a mapping.
func (s *Server) realmLookup(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct{ Login string }
	if !decode(w, r, &req) {
		return
	}
	realm, err := s.Realms.Realm(r.Context(), id)
	if err != nil {
		s.realmErr(w, "realm get", err)
		return
	}
	v, err := s.Realms.View(r.Context(), id)
	if err != nil {
		s.realmErr(w, "realm view", err)
		return
	}
	ident, err := realm.Lookup(strings.TrimSpace(req.Login))
	if errors.Is(err, directory.ErrUserNotFound) {
		writeErr(w, 404, "no such user, or more than one match")
		return
	} else if err != nil {
		writeErr(w, 502, errText(err))
		return
	}
	role, access, mapped := directory.ResolveRole(ident.Groups, v.Mappings)
	s.record(r, u, "realm.lookup", v.Name+"/"+ident.Login, audit.OutcomeOK, map[string]any{"role": role})
	writeJSON(w, 200, map[string]any{"dn": ident.DN, "login": ident.Login, "groups": ident.Groups, "role": role, "mapped": mapped, "folder_ids": access.FolderIDs, "sections": access.Sections})
}
