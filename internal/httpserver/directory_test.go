package httpserver_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/directory/ldaptest"
)

func (e *env) tryLogin(t *testing.T, email, pass string) (int, string) {
	t.Helper()
	r, b := e.do(t, "POST", "/api/auth/login", map[string]string{"email": email, "password": pass}, nil)
	return r.StatusCode, string(b)
}

// Utenti locali: ruoli, disattivazione, reset password, e cosa può fare un operator.
func TestUserManagementAndOperatorRole(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	f := newFakePVE(t)
	resp, b := e.do(t, "POST", "/api/pve/servers", map[string]any{"name": "pve1", "url": f.URL, "monitor_token": pveMonitorTok, "operations_token": pveOpsTok}, admin)
	var srv struct{ ID int64 }
	if resp.StatusCode != 201 || json.Unmarshal(b, &srv) != nil {
		t.Fatalf("add server: %d %s", resp.StatusCode, b)
	}
	pve := fmt.Sprintf("/api/pve/servers/%d", srv.ID)

	resp, b = e.do(t, "POST", "/api/users", map[string]any{"email": "ops@example.com", "password": "operator-pass-123", "role": "operator"}, admin)
	var op struct {
		ID   int64
		Role string
	}
	if resp.StatusCode != 201 || json.Unmarshal(b, &op) != nil || op.Role != "operator" {
		t.Fatalf("create operator: %d %s", resp.StatusCode, b)
	}
	operator := e.login(t, "ops@example.com", "operator-pass-123")

	// un operator chiede modifiche ma non gestisce utenti, directory, console né approvazioni
	for name, c := range map[string]struct {
		method, path string
		cookie       *http.Cookie
	}{
		"operator lists users":      {"GET", "/api/users", operator},
		"operator reads realms":     {"GET", "/api/realms", operator},
		"operator detects a realm":  {"POST", "/api/realms/detect", operator},
		"operator opens a console":  {"POST", pve + "/guests/100/console", operator},
		"operator approves":         {"POST", "/api/approvals/1/approve", operator},
		"reader edits a user":       {"PATCH", fmt.Sprintf("/api/users/%d", op.ID), reader},
		"reader requests an action": {"POST", pve + "/guests/101/start", reader},
	} {
		if r, _ := e.do(t, c.method, c.path, map[string]any{"role": "admin"}, c.cookie); r.StatusCode != 403 {
			t.Errorf("%s: %d, want 403", name, r.StatusCode)
		}
	}
	queue := func(c *http.Cookie, p string, body any) (int, toolRunResult, string) {
		resp, b := e.do(t, "POST", p, body, c)
		var r toolRunResult
		json.Unmarshal(b, &r)
		return resp.StatusCode, r, string(b)
	}
	// l'operator può chiedere start (livello exec); stop, snapshot, modifica ed eliminazione restano privilegiati
	s, r, body := queue(operator, pve+"/guests/101/start", nil)
	if s != 202 || r.Status != "pending_approval" {
		t.Fatalf("operator start: %d %s", s, body)
	}
	for _, p := range []string{"/guests/100/stop", "/guests/100/snapshot", "/guests/100/config", "/guests/101/delete"} {
		if s, _, body := queue(operator, pve+p, map[string]any{"cores": 2, "confirm": "db"}); s != 400 || !strings.Contains(body, "privileged") {
			t.Errorf("operator %s: %d %s", p, s, body)
		}
	}
	// vede solo le proprie richieste; le decide un admin, e solo se chi l'ha chiesta ha ancora il diritto
	if _, b := e.do(t, "GET", "/api/approvals", nil, operator); !strings.Contains(string(b), fmt.Sprintf(`"id":%d`, r.ApprovalID)) {
		t.Errorf("operator does not see their own request: %s", b)
	}
	if _, b := e.do(t, "GET", "/api/approvals", nil, admin); !strings.Contains(string(b), fmt.Sprintf(`"id":%d`, r.ApprovalID)) {
		t.Errorf("admin does not see the request: %s", b)
	}
	if _, b := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", r.ApprovalID), nil, admin); !strings.Contains(string(b), `"status":"ok"`) || f.postCount() != 1 {
		t.Fatalf("approve operator start: %s posts=%d", b, f.postCount())
	}
	s, r, _ = queue(operator, pve+"/guests/101/shutdown", nil) // 101 è ferma ma la richiesta vale: poi l'operator viene declassato
	if s != 202 {
		t.Fatalf("operator shutdown: %d", s)
	}
	opPath := fmt.Sprintf("/api/users/%d", op.ID)
	if r, b := e.do(t, "PATCH", opPath, map[string]any{"role": "readonly"}, admin); r.StatusCode != 200 || !strings.Contains(string(b), `"role":"readonly"`) {
		t.Fatalf("demote: %d %s", r.StatusCode, b)
	}
	posts := f.postCount()
	if _, b := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", r.ApprovalID), nil, admin); !strings.Contains(string(b), `"status":"error"`) || f.postCount() != posts {
		t.Errorf("a demoted user's request still ran: %s", b)
	}

	// gestione: ruolo non valido, modifica di sé, password, disattivazione
	if r, _ := e.do(t, "PATCH", opPath, map[string]any{"role": "root"}, admin); r.StatusCode != 400 {
		t.Errorf("invalid role: %d", r.StatusCode)
	}
	var me struct{ ID int64 }
	_, b = e.do(t, "GET", "/api/auth/me", nil, admin)
	json.Unmarshal(b, &me)
	if r, _ := e.do(t, "PATCH", fmt.Sprintf("/api/users/%d", me.ID), map[string]any{"active": false}, admin); r.StatusCode != 400 {
		t.Errorf("an admin disabled themselves: %d", r.StatusCode)
	}
	if r, _ := e.do(t, "POST", opPath+"/password", map[string]any{"password": "short"}, admin); r.StatusCode != 400 {
		t.Errorf("short password accepted: %d", r.StatusCode)
	}
	if r, _ := e.do(t, "POST", opPath+"/password", map[string]any{"password": "brand-new-password-9"}, admin); r.StatusCode != 204 {
		t.Fatalf("reset password: %d", r.StatusCode)
	}
	if s, _ := e.tryLogin(t, "ops@example.com", "operator-pass-123"); s != 401 {
		t.Errorf("old password still works: %d", s)
	}
	if s, _ := e.tryLogin(t, "ops@example.com", "brand-new-password-9"); s != 200 {
		t.Errorf("new password refused: %d", s)
	}
	if r, _ := e.do(t, "PATCH", opPath, map[string]any{"active": false}, admin); r.StatusCode != 200 {
		t.Fatalf("disable: %d", r.StatusCode)
	}
	if s, _ := e.tryLogin(t, "ops@example.com", "brand-new-password-9"); s != 401 {
		t.Errorf("a disabled user signed in: %d", s)
	}
	if r, _ := e.do(t, "GET", "/api/auth/me", nil, operator); r.StatusCode != 401 {
		t.Errorf("a disabled user's session still works: %d", r.StatusCode)
	}
}

// Accesso con la directory: certificato fissato, ruoli dai gruppi, nessuno entra senza un gruppo mappato.
func TestDirectorySignIn(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	const base = "dc=corp,dc=test"
	gAdmin, gOps, gRead := "CN=OpsGate Admins,OU=Groups,"+base, "CN=OpsGate Operators,OU=Groups,"+base, "CN=OpsGate Readers,OU=Groups,"+base
	u := func(sam string, groups ...string) ldaptest.User {
		return ldaptest.User{DN: "CN=" + sam + ",OU=People," + base, SAM: sam, UPN: sam + "@corp.test", Password: sam + "-Password-1", Groups: groups}
	}
	dir := ldaptest.New(t, base, []ldaptest.User{u("anna", gAdmin), u("bob", gOps, gRead), u("carol"), u("dave", gRead), u("erin", gAdmin)},
		map[string]string{"OpsGate Admins": gAdmin, "OpsGate Operators": gOps, "OpsGate Readers": gRead})
	realm := map[string]any{"name": "corp", "url": dir.URL, "base_dn": base, "bind_dn": dir.ServiceDN, "bind_password": dir.ServicePW}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range realm {
			m[a] = b
		}
		m[k] = v
		return m
	}

	// dal solo indirizzo si ricavano tipo, dominio, base e impronta; un server muto è un errore leggibile
	if r, b := e.do(t, "POST", "/api/realms/detect", map[string]string{"host": strings.TrimPrefix(dir.URL, "ldaps://")}, admin); r.StatusCode != 200 ||
		!strings.Contains(string(b), `"domain":"corp.test"`) || !strings.Contains(string(b), dir.Fingerprint) {
		t.Errorf("detect: %d %s", r.StatusCode, b)
	}
	if r, b := e.do(t, "POST", "/api/realms/detect", map[string]string{"host": "127.0.0.1:1"}, admin); r.StatusCode != 400 {
		t.Errorf("detect on a closed port: %d %s", r.StatusCode, b)
	}

	// aggiungere la directory: l'account di servizio deve entrare, l'impronta data deve coincidere, il segreto non torna indietro
	for name, bad := range map[string]map[string]any{
		"wrong service password": with("bind_password", "nope"),
		"wrong fingerprint":      with("fingerprint", strings.Repeat("ab", 32)),
		"plain http":             with("url", "http://127.0.0.1:1"),
		"filter without %s":      with("user_filter", "(uid=x)"),
		"name with a space":      with("name", "my corp"),
	} {
		if r, b := e.do(t, "POST", "/api/realms", bad, admin); r.StatusCode != 400 {
			t.Errorf("%s accepted: %d %s", name, r.StatusCode, b)
		}
	}
	resp, b := e.do(t, "POST", "/api/realms", realm, admin)
	var rv struct {
		ID          int64
		Fingerprint string
	}
	if resp.StatusCode != 201 || json.Unmarshal(b, &rv) != nil || rv.Fingerprint != dir.Fingerprint || strings.Contains(string(b), dir.ServicePW) {
		t.Fatalf("add realm: %d %s", resp.StatusCode, b)
	}
	if r, _ := e.do(t, "POST", "/api/realms", realm, admin); r.StatusCode != 409 {
		t.Errorf("duplicate name: %d", r.StatusCode)
	}
	rp := fmt.Sprintf("/api/realms/%d", rv.ID)

	// senza mappatura nessuno entra, nemmeno chi è nella directory
	if s, _ := e.tryLogin(t, "anna", "anna-Password-1"); s != 401 {
		t.Fatalf("signed in without a mapping: %d", s)
	}
	for name, bad := range map[string]any{"no mappings key role": map[string]any{"mappings": []map[string]any{{"group_dn": gAdmin, "role": "root"}}},
		"not a DN": map[string]any{"mappings": []map[string]any{{"group_dn": "admins", "role": "admin"}}}} {
		if r, _ := e.do(t, "PUT", rp+"/mappings", bad, admin); r.StatusCode != 400 {
			t.Errorf("%s accepted: %d", name, r.StatusCode)
		}
	}
	maps := func(m map[string]string) {
		var list []map[string]string
		for dn, role := range m {
			list = append(list, map[string]string{"group_dn": dn, "role": role})
		}
		if r, b := e.do(t, "PUT", rp+"/mappings", map[string]any{"mappings": list}, admin); r.StatusCode != 204 {
			t.Fatalf("mappings: %d %s", r.StatusCode, b)
		}
	}
	maps(map[string]string{gAdmin: "admin", strings.ToLower(gOps): "operator", gRead: "readonly"}) // le maiuscole non contano
	if _, b := e.do(t, "GET", rp+"/groups?q=Ops", nil, admin); !strings.Contains(string(b), "OpsGate Admins") {
		t.Errorf("groups: %s", b)
	}
	if _, b := e.do(t, "POST", rp+"/lookup", map[string]string{"login": "bob"}, admin); !strings.Contains(string(b), `"role":"operator"`) || !strings.Contains(string(b), `"mapped":true`) {
		t.Errorf("lookup bob: %s", b)
	}
	if _, b := e.do(t, "POST", rp+"/lookup", map[string]string{"login": "carol"}, admin); !strings.Contains(string(b), `"mapped":false`) {
		t.Errorf("lookup carol: %s", b)
	}

	// accesso: ruolo dai gruppi (il più alto), nome corto o UPN, ogni rifiuto è 401 generico
	login := func(who, pass string) (int, string) { return e.tryLogin(t, who, pass) }
	if s, b := login("anna", "anna-Password-1"); s != 200 || !strings.Contains(b, `"role":"admin"`) || !strings.Contains(b, `"email":"anna@corp.test"`) {
		t.Fatalf("anna: %d %s", s, b)
	}
	if s, b := login("bob@corp.test", "bob-Password-1"); s != 200 || !strings.Contains(b, `"role":"operator"`) {
		t.Fatalf("bob: %d %s", s, b)
	}
	for name, c := range map[string][2]string{
		"no mapped group": {"carol", "carol-Password-1"}, "wrong password": {"anna", "wrong"}, "empty password": {"anna", ""},
		"unknown": {"zed", "zed-Password-1"}, "filter injection": {"*", "x"},
	} {
		if s, b := login(c[0], c[1]); s != 401 || !strings.Contains(b, "invalid credentials") {
			t.Errorf("%s: %d %s", name, s, b)
		}
	}
	annaC := e.login(t, "anna", "anna-Password-1")
	_, b = e.do(t, "GET", "/api/users", nil, admin)
	var all []struct {
		ID      int64
		Email   string
		Role    string
		RealmID *int64 `json:"realm_id"`
	}
	json.Unmarshal(b, &all)
	byEmail := map[string]int64{}
	for _, x := range all {
		byEmail[x.Email] = x.ID
		if x.Email == "anna@corp.test" && x.RealmID == nil {
			t.Error("a directory user was created as a local account")
		}
	}
	// un utente della directory non ha password locale e il suo ruolo non si cambia a mano
	if r, _ := e.do(t, "POST", fmt.Sprintf("/api/users/%d/password", byEmail["anna@corp.test"]), map[string]any{"password": "something-long-enough"}, admin); r.StatusCode != 400 {
		t.Errorf("password set on a directory user: %d", r.StatusCode)
	}
	if r, _ := e.do(t, "PATCH", fmt.Sprintf("/api/users/%d", byEmail["bob@corp.test"]), map[string]any{"role": "admin"}, admin); r.StatusCode != 400 {
		t.Errorf("role edited by hand on a directory user: %d", r.StatusCode)
	}
	// l'ultimo admin locale non si declassa nemmeno da un admin della directory
	var local struct{ ID int64 }
	_, b = e.do(t, "GET", "/api/auth/me", nil, admin)
	json.Unmarshal(b, &local)
	for _, body := range []map[string]any{{"role": "readonly"}, {"active": false}} {
		if r, b := e.do(t, "PATCH", fmt.Sprintf("/api/users/%d", local.ID), body, annaC); r.StatusCode != 409 {
			t.Errorf("the last local admin was changed with %v: %d %s", body, r.StatusCode, b)
		}
	}

	// un account locale con lo stesso nome non viene mai preso: né con la sua password, né con quella della directory
	if r, _ := e.do(t, "POST", "/api/users", map[string]any{"email": "erin@corp.test", "password": "local-erin-password", "role": "readonly"}, admin); r.StatusCode != 201 {
		t.Fatal("create local erin")
	}
	if s, b := login("erin@corp.test", "erin-Password-1"); s != 401 {
		t.Errorf("directory password opened a local account: %d %s", s, b)
	}
	if s, b := login("erin@corp.test", "local-erin-password"); s != 200 || !strings.Contains(b, `"role":"readonly"`) {
		t.Errorf("local erin: %d %s", s, b)
	}

	// the sign-in page offers the enabled directories (only their name), and the choice is binding
	if _, b := e.do(t, "GET", "/api/auth/setup", nil, nil); !strings.Contains(string(b), fmt.Sprintf(`"directories":[{"id":%d,"name":"corp"}]`, rv.ID)) {
		t.Errorf("sign-in choices: %s", b)
	}
	for name, c := range map[string]struct {
		realm     int64
		who, pass string
		want      int
	}{
		"domain account in its domain":     {rv.ID, "anna", "anna-Password-1", 200},
		"domain account as local":          {0, "anna", "anna-Password-1", 401},
		"domain account in another domain": {rv.ID + 99, "anna", "anna-Password-1", 401},
		"local account as local":           {0, adminEmail, adminPass, 200},
		"local account in the domain":      {rv.ID, adminEmail, adminPass, 401},
		"local namesake, domain password":  {rv.ID, "erin@corp.test", "erin-Password-1", 200},
		"local namesake, local password":   {rv.ID, "erin@corp.test", "local-erin-password", 401},
	} {
		if r, b := e.do(t, "POST", "/api/auth/login", map[string]any{"email": c.who, "password": c.pass, "realm": c.realm}, nil); r.StatusCode != c.want {
			t.Errorf("%s: %d %s, want %d", name, r.StatusCode, b, c.want)
		}
	}

	// two accounts with one name stay apart: the domain one is new, the local one keeps its role and password
	_, b = e.do(t, "GET", "/api/users", nil, admin)
	if n := strings.Count(string(b), `"email":"erin@corp.test"`); n != 2 {
		t.Errorf("%d accounts named erin, want 2", n)
	}
	if s, b := login("erin@corp.test", "local-erin-password"); s != 200 || !strings.Contains(b, `"role":"readonly"`) || !strings.Contains(b, `"realm_id":null`) {
		t.Errorf("local erin after the domain one signed in: %d %s", s, b)
	}

	// limits per group: they apply at once to who is already signed in, and an admin group cannot have any
	bobC := e.login(t, "bob", "bob-Password-1")
	folder := e.id(t, `INSERT INTO host_folders (name) VALUES ('milan') RETURNING id`)
	put := func(list ...map[string]any) (int, string) {
		r, b := e.do(t, "PUT", rp+"/mappings", map[string]any{"mappings": list}, admin)
		return r.StatusCode, string(b)
	}
	for name, bad := range map[string]map[string]any{
		"limited admin": {"group_dn": gAdmin, "role": "admin", "folder_ids": []int64{folder}}, "unknown section": {"group_dn": gOps, "role": "operator", "sections": []string{"everything"}}} {
		if s, _ := put(bad); s != 400 {
			t.Errorf("%s accepted: %d", name, s)
		}
	}
	if s, b := put(map[string]any{"group_dn": gAdmin, "role": "admin"}, map[string]any{"group_dn": gOps, "role": "operator", "folder_ids": []int64{folder, 9999}}); s != 204 {
		t.Fatalf("limits: %d %s", s, b)
	}
	want := fmt.Sprintf(`"folder_ids":[%d],"sections":["hosts","monitoring","containers","backups","audit","ai","credentials"]`, folder)
	if _, b := e.do(t, "GET", "/api/auth/me", nil, bobC); !strings.Contains(string(b), want) {
		t.Errorf("limits not applied to an open session: %s", b)
	}
	if s, b := login("bob", "bob-Password-1"); s != 200 || !strings.Contains(b, want) {
		t.Errorf("limits not applied at sign-in: %d %s", s, b)
	}
	if _, b := e.do(t, "POST", rp+"/lookup", map[string]string{"login": "bob"}, admin); !strings.Contains(string(b), fmt.Sprintf(`"folder_ids":[%d]`, folder)) {
		t.Errorf("lookup does not show the limits: %s", b)
	}
	if s, _ := put(map[string]any{"group_dn": gAdmin, "role": "admin"}); s != 204 {
		t.Fatal("remove the mapping of bob")
	}
	if r, _ := e.do(t, "GET", "/api/auth/me", nil, bobC); r.StatusCode != 401 {
		t.Errorf("still signed in after the group lost its mapping: %d", r.StatusCode)
	}

	// i ruoli seguono i gruppi a ogni accesso; un utente disattivato in OpsGate resta fuori anche se la directory lo accetta
	maps(map[string]string{gAdmin: "admin", gOps: "readonly", gRead: "readonly"})
	if s, b := login("bob", "bob-Password-1"); s != 200 || !strings.Contains(b, `"role":"readonly"`) {
		t.Errorf("bob after the mapping changed: %d %s", s, b)
	}
	if s, _ := login("dave", "dave-Password-1"); s != 200 {
		t.Fatal("dave")
	}
	_, b = e.do(t, "GET", "/api/users", nil, admin)
	json.Unmarshal(b, &all)
	for _, x := range all {
		byEmail[x.Email] = x.ID
	}
	if r, _ := e.do(t, "PATCH", fmt.Sprintf("/api/users/%d", byEmail["dave@corp.test"]), map[string]any{"active": false}, admin); r.StatusCode != 200 {
		t.Fatal("disable dave")
	}
	if s, _ := login("dave", "dave-Password-1"); s != 401 {
		t.Errorf("a disabled directory user signed in: %d", s)
	}

	// spegnere o togliere la directory: finché ci sono utenti non si cancella, spenta nessuno entra e l'admin locale sì
	if r, _ := e.do(t, "DELETE", rp, nil, admin); r.StatusCode != 409 {
		t.Errorf("a directory with users was deleted: %d", r.StatusCode)
	}
	if r, _ := e.do(t, "PATCH", rp, map[string]any{"enabled": false}, admin); r.StatusCode != 204 {
		t.Fatal("disable realm")
	}
	if s, _ := login("anna", "anna-Password-1"); s != 401 {
		t.Errorf("signed in with a disabled directory: %d", s)
	}
	if s, _ := login(adminEmail, adminPass); s != 200 {
		t.Errorf("the local admin cannot sign in: %d", s)
	}
	seen := map[string]bool{}
	for _, en := range e.auditEntries(t) {
		reason, _ := en.Detail["reason"].(string)
		seen[en.Action+"/"+en.Outcome+"/"+reason] = true
	}
	for _, want := range []string{"realm.create/ok/", "realm.mappings/ok/", "auth.login/denied/invalid credentials: not in a group mapped to a role (corp)",
		"auth.login/denied/invalid credentials: wrong password for directory corp"} {
		if !seen[want] {
			t.Errorf("audit lacks %q", want)
		}
	}
}
