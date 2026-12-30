package httpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// M5c, parte 2b: modificare una VM/container, eliminarla (solo ferma, con il nome digitato) e aprire la console.
func TestProxmoxEditDeleteAndConsole(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	f := newFakePVE(t)
	resp, b := e.do(t, "POST", "/api/pve/servers", map[string]any{"name": "pve1", "url": f.URL, "monitor_token": pveMonitorTok, "operations_token": pveOpsTok}, admin)
	var srv struct{ ID int64 }
	if resp.StatusCode != 201 || json.Unmarshal(b, &srv) != nil {
		t.Fatalf("add server: %d %s", resp.StatusCode, b)
	}
	path := fmt.Sprintf("/api/pve/servers/%d", srv.ID)

	queue := func(c *http.Cookie, p string, body any) (int, toolRunResult, string) {
		resp, b := e.do(t, "POST", p, body, c)
		var r toolRunResult
		json.Unmarshal(b, &r)
		return resp.StatusCode, r, string(b)
	}
	approve := func(r toolRunResult) string {
		_, b := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", r.ApprovalID), nil, admin)
		return string(b)
	}
	last := func() (verb, p string, form url.Values) {
		f.mu.Lock()
		defer f.mu.Unlock()
		i := len(f.posts) - 1
		return f.verbs[i], f.posts[i], f.forms[i]
	}

	// Admin manual UI config changes execute immediately without approval.
	if s, _, _ := queue(reader, path+"/guests/100/config", map[string]any{"cores": 4}); s != 403 {
		t.Errorf("readonly queued a change: %d", s)
	}
	for name, bad := range map[string]map[string]any{
		"nothing to change": {},
		"too many cores":    {"cores": 999},
		"tiny memory":       {"memory_mb": 8},
		"name with comma":   {"new_name": "a,b"},
	} {
		if s, _, body := queue(admin, path+"/guests/100/config", bad); s != 400 {
			t.Errorf("%s accepted: %d %s", name, s, body)
		}
	}
	s, r, body := queue(admin, path+"/guests/100/config", map[string]any{"cores": 4, "memory_mb": 4096, "new_name": "web-new"})
	if s != 200 || r.Status != "ok" || !strings.Contains(body, "Applied by Proxmox") || f.postCount() != 1 {
		t.Fatalf("config: %d %s posts=%d", s, body, f.postCount())
	}
	if v, p, form := last(); v != "PUT" || p != "/api2/json/nodes/pve/qemu/100/config" || form.Get("cores") != "4" || form.Get("memory") != "4096" || form.Get("name") != "web-new" {
		t.Errorf("config sent %s %s %v", v, p, form)
	}
	s, r, body = queue(admin, path+"/guests/101/config", map[string]any{"new_name": "db2"}) // container uses hostname
	if s != 200 || r.Status != "ok" {
		t.Fatalf("config lxc: %d %s", s, body)
	}
	if v, p, form := last(); v != "PUT" || p != "/api2/json/nodes/pve/lxc/101/config" || form.Get("hostname") != "db2" || form.Get("cores") != "" {
		t.Errorf("config lxc sent %s %s %v", v, p, form)
	}

	// delete: requires exact guest name, templates cannot be touched, running guest is never deleted
	posts := f.postCount()
	for name, bad := range map[string]struct {
		vmid int
		body map[string]any
	}{
		"no confirmation":    {101, map[string]any{}},
		"wrong confirmation": {101, map[string]any{"confirm": "nope"}},
		"template":           {9000, map[string]any{"confirm": "tpl"}},
	} {
		if s, _, body := queue(admin, fmt.Sprintf("%s/guests/%d/delete", path, bad.vmid), bad.body); s != 400 {
			t.Errorf("%s accepted: %d %s", name, s, body)
		}
	}
	if s, _, _ := queue(reader, path+"/guests/101/delete", map[string]any{"confirm": "db"}); s != 403 {
		t.Errorf("readonly queued a delete: %d", s)
	}
	// Running guest cannot be deleted even by admin manual UI.
	s, _, body = queue(admin, path+"/guests/100/delete", map[string]any{"confirm": "web"})
	if s != 400 || !strings.Contains(body, "stop it first") || f.postCount() != posts {
		t.Errorf("a running guest was deleted: %d %s", s, body)
	}
	// Stopped guest deletes immediately for admin manual UI.
	s, r, body = queue(admin, path+"/guests/101/delete", map[string]any{"confirm": "db"})
	if s != 200 || r.Status != "ok" || f.postCount() != posts+1 {
		t.Fatalf("delete: %d %s", s, body)
	}
	if v, p, form := last(); v != "DELETE" || p != "/api2/json/nodes/pve/lxc/101" || form.Get("purge") != "1" || form.Get("destroy-unreferenced-disks") != "1" {
		t.Errorf("delete sent %s %s %v", v, p, form)
	}
	// Keep approve helper unused check clean by testing MCP delete approval path too.
	privTok := e.newToken(t, admin, "pve-del", "privileged")
	if text, isErr := e.tool(t, privTok, "pve_action", map[string]any{"server": "pve1", "vmid": 100, "action": "delete", "confirm": "web"}); isErr || !strings.Contains(text, "pending_approval") {
		t.Errorf("mcp delete running must queue: err=%v %s", isErr, text)
	} else {
		var mr toolRunResult
		json.Unmarshal([]byte(text), &mr)
		if out := approve(mr); !strings.Contains(out, `"status":"error"`) || !strings.Contains(out, "stop it first") {
			t.Errorf("mcp approved running delete must fail: %s", out)
		}
	}

	// console: solo admin, solo una VM accesa; l'id vale una volta sola e passa dal ponte fino a Proxmox
	if s, _, _ := queue(reader, path+"/guests/100/console", nil); s != 403 {
		t.Errorf("readonly opened a console: %d", s)
	}
	if s, _, body := queue(admin, path+"/guests/101/console", nil); s != 400 || !strings.Contains(body, "running") {
		t.Errorf("console on a stopped guest: %d %s", s, body)
	}
	resp, b = e.do(t, "POST", path+"/guests/100/console", nil, admin)
	var cons struct{ Session, Password string }
	if resp.StatusCode != 200 || json.Unmarshal(b, &cons) != nil || cons.Session == "" || cons.Password != "PVEVNC:abc" {
		t.Fatalf("console: %d %s", resp.StatusCode, b)
	}
	if r, _ := e.do(t, "GET", "/api/pve/console/"+cons.Session, nil, reader); r.StatusCode != 403 {
		t.Errorf("readonly attached to a console: %d", r.StatusCode)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, e.ts.URL+"/api/pve/console/"+cons.Session, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {admin.String()}}, Subprotocols: []string{"binary"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageBinary, []byte("RFB 003.008\n")); err != nil {
		t.Fatal(err)
	}
	if typ, got, err := ws.Read(ctx); err != nil || typ != websocket.MessageBinary || string(got) != "echo:RFB 003.008\n" {
		t.Fatalf("console echo %q %v", got, err)
	}
	ws.CloseNow()
	if r, _ := e.do(t, "GET", "/api/pve/console/"+cons.Session, nil, admin); r.StatusCode != 404 {
		t.Errorf("a console id worked twice: %d", r.StatusCode)
	}
	seen := map[string]bool{}
	for _, en := range e.auditEntries(t) {
		seen[en.Action+"/"+en.Outcome] = true
	}
	for _, want := range []string{"pve.console.request/ok", "pve.console.open/ok"} {
		if !seen[want] {
			t.Errorf("audit lacks %s: %v", want, seen)
		}
	}
}
