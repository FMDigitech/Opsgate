package httpserver_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"strconv"

	"encoding/json"
	"fmt"
	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const (
	pveMonitorTok = "ro@pve!mon=11111111-aaaa-bbbb"
	pveOpsTok     = "ops@pve!act=22222222-cccc-dddd"
)

// pveOnboardedOpsTok è come quelli che crea il collegamento automatico (prefisso opsgate-ops@pve!).
const pveOnboardedOpsTok = "opsgate-ops@pve!og-1=33333333-eeee-ffff"

func isOps(tok string) bool { return tok == pveOpsTok || tok == pveOnboardedOpsTok }

// fakePVE imita le due API di Proxmox che servono: /cluster/resources (solo token di monitoraggio) e le azioni (solo token operazioni).
type fakePVE struct {
	*httptest.Server
	mu    sync.Mutex
	posts []string
	forms []url.Values // the body of each POST, same order as posts
	verbs []string     // POST, PUT or DELETE, same order as posts
	name  map[int]string
	vnc   []string // what the console websocket received
}

// serveVNC is the console websocket: it checks the ticket and echoes every frame with a prefix.
// It runs outside the lock because it stays open.
func (f *fakePVE) serveVNC(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !isOps(strings.TrimPrefix(r.Header.Get("Authorization"), "PVEAPIToken=")) || q.Get("port") != "5900" || q.Get("vncticket") != "PVEVNC:abc" ||
		r.URL.Path != "/api2/json/nodes/pve/qemu/100/vncwebsocket" {
		http.Error(w, "permission denied", 403)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	for {
		typ, b, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		f.mu.Lock()
		f.vnc = append(f.vnc, string(b))
		f.mu.Unlock()
		if ws.Write(r.Context(), typ, append([]byte("echo:"), b...)) != nil {
			return
		}
	}
}

func newFakePVE(t *testing.T) *fakePVE {
	f := &fakePVE{name: map[int]string{100: "web", 101: "db"}}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/vncwebsocket") {
			f.serveVNC(w, r)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "PVEAPIToken=")
		switch {
		case r.Method == "GET" && r.URL.Path == "/api2/json/version" && (tok == pveMonitorTok || isOps(tok)):
			fmt.Fprint(w, `{"data":{"version":"8.2"}}`)
		case r.Method == "GET" && r.URL.Path == "/api2/json/cluster/resources" && tok == pveMonitorTok:
			fmt.Fprintf(w, `{"data":[
			 {"type":"node","node":"pve","status":"online","cpu":0.1,"maxcpu":8,"mem":4,"maxmem":16,"uptime":99},
			 {"type":"qemu","node":"pve","vmid":100,"name":%q,"status":"running","cpu":0.02,"maxcpu":2,"mem":1,"maxmem":2,"disk":0,"maxdisk":8,"uptime":5},
			 {"type":"lxc","node":"pve","vmid":101,"name":%q,"status":"stopped","maxcpu":1},
			 {"type":"qemu","node":"pve","vmid":9000,"name":"tpl","status":"stopped","template":1},
			 {"type":"storage","node":"pve","storage":"local","status":"available","plugintype":"dir","content":"iso,vztmpl,backup","disk":1,"maxdisk":10},
			 {"type":"storage","node":"pve","storage":"local-lvm","status":"available","plugintype":"lvmthin","content":"images,rootdir","disk":2,"maxdisk":20}]}`, f.name[100], f.name[101])
		case r.Method == "GET" && r.URL.Path == "/api2/json/nodes/pve/network" && tok == pveMonitorTok && r.URL.Query().Get("type") == "any_bridge":
			fmt.Fprint(w, `{"data":[{"iface":"vmbr0","type":"bridge","active":1,"bridge_vlan_aware":1,"cidr":"192.168.1.2/24"},{"iface":"vmbr1","type":"bridge","active":1,"comments":"storage lan"}]}`)
		case r.Method == "GET" && r.URL.Path == "/api2/json/cluster/sdn/vnets" && tok == pveMonitorTok:
			fmt.Fprint(w, `{"data":[{"vnet":"dmz","zone":"z1","vlanaware":0}]}`)
		case r.Method == "GET" && r.URL.Path == "/api2/json/nodes/pve/qemu/100/config" && tok == pveMonitorTok:
			fmt.Fprint(w, `{"data":{"cores":2,"sockets":1,"memory":"2048","cpu":"cputype=host,flags=+aes","machine":"pc-q35-8.1","onboot":1,"agent":"enabled=1","tags":"a;b","scsi0":"local-lvm:vm-100-disk-0,size=32G","ide2":"none,media=cdrom","net0":"virtio=BC:24:11:AA:BB:CC,bridge=vmbr0,tag=10,firewall=1","net1":"e1000=BC:24:11:00:00:01,bridge=vmbr1"}}`)
		case r.Method == "GET" && r.URL.Path == "/api2/json/nodes/pve/lxc/101/config" && tok == pveMonitorTok:
			fmt.Fprint(w, `{"data":{"cores":1,"memory":"512","rootfs":"local-lvm:subvol-101-disk-0,size=8G","mp0":"local-lvm:subvol-101-disk-1,mp=/data,size=10G,backup=0","net0":"name=eth0,bridge=vmbr0,hwaddr=BC:24:11:AA:BB:DD,ip=dhcp"}}`)
		case r.Method == "GET" && r.URL.Path == "/api2/json/cluster/nextid" && isOps(tok):
			fmt.Fprint(w, `{"data":"104"}`)
		case r.Method == "GET" && r.URL.Path == "/api2/json/nodes/pve/storage/local/content" && tok == pveMonitorTok:
			if r.URL.Query().Get("content") == "iso" {
				fmt.Fprint(w, `{"data":[{"volid":"local:iso/debian-12.iso","format":"iso","size":652214272,"content":"iso"}]}`)
			} else if r.URL.Query().Get("content") == "backup" {
				fmt.Fprint(w, `{"data":[{"volid":"local:backup/vzdump-qemu-100-old.vma.zst","format":"vma.zst","size":10,"vmid":100,"ctime":1000},{"volid":"local:backup/vzdump-qemu-100-new.vma.zst","format":"vma.zst","size":20,"vmid":100,"ctime":2000}]}`)
			} else {
				fmt.Fprint(w, `{"data":[{"volid":"local:vztmpl/alpine-3.20.tar.zst","format":"tzst","size":3500000,"content":"vztmpl"}]}`)
			}
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/rrddata") && tok == pveMonitorTok:
			if r.URL.Query().Get("timeframe") != "hour" {
				http.Error(w, "bad timeframe", 400)
				return
			}
			fmt.Fprintf(w, `{"data":[{"time":1000},{"time":1060,"cpu":0.5,"mem":%d,"maxmem":2000,"memused":%d,"memtotal":9000,"netin":10,"netout":20,"diskread":1,"diskwrite":2}]}`, 1000, 8000)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/vncproxy") && isOps(tok):
			if r.URL.Path != "/api2/json/nodes/pve/qemu/100/vncproxy" || r.FormValue("websocket") != "1" {
				http.Error(w, "bad vncproxy", 400)
				return
			}
			fmt.Fprint(w, `{"data":{"port":"5900","ticket":"PVEVNC:abc"}}`)
		case (r.Method == "POST" || r.Method == "PUT" || r.Method == "DELETE") && isOps(tok):
			f.posts = append(f.posts, r.URL.Path)
			f.verbs = append(f.verbs, r.Method)
			r.ParseForm()
			form := r.PostForm
			if r.Method == "DELETE" { // Proxmox reads the parameters of a DELETE from the query string
				form = r.URL.Query()
			}
			f.forms = append(f.forms, form)
			if r.Method == "PUT" { // changing the configuration is synchronous: no task
				fmt.Fprint(w, `{"data":null}`)
			} else {
				fmt.Fprint(w, `{"data":"UPID:pve:0001:task"}`)
			}
		default:
			http.Error(w, "permission denied", 403)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakePVE) postCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.posts)
}

// "Fatto quando" di M5: vedi le VM di un nodo Proxmox e riavvii una VM solo dopo l'approvazione.
func TestProxmoxOverviewAndApprovedActions(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	f := newFakePVE(t)

	create := func(c *http.Cookie, body map[string]any) (int, string) {
		resp, b := e.do(t, "POST", "/api/pve/servers", body, c)
		return resp.StatusCode, string(b)
	}
	ok := map[string]any{"name": "pve1", "url": f.URL, "monitor_token": pveMonitorTok, "operations_token": pveOpsTok}
	if s, _ := create(reader, ok); s != 403 {
		t.Errorf("readonly created a server: %d", s)
	}
	for name, body := range map[string]map[string]any{
		"malformed token": {"name": "x", "url": f.URL, "monitor_token": "nope"},
		"wrong token":     {"name": "x", "url": f.URL, "monitor_token": "ro@pve!mon=99999999-zzzz"},
		"wrong ops token": {"name": "x", "url": f.URL, "monitor_token": pveMonitorTok, "operations_token": "ops@pve!act=99999999-zzzz"},
		"wrong fingerprint": {"name": "x", "url": f.URL, "monitor_token": pveMonitorTok,
			"fingerprint": strings.Repeat("ab", 32)},
	} {
		if s, b := create(admin, body); s != 400 {
			t.Errorf("%s accepted: %d %s", name, s, b)
		}
	}
	s, body := create(admin, ok)
	if s != 201 || strings.Contains(body, "11111111") || strings.Contains(body, "22222222") || !strings.Contains(body, `"can_operate":true`) {
		t.Fatalf("create: %d %s", s, body)
	}
	var srv struct{ ID int64 }
	json.Unmarshal([]byte(body), &srv)
	path := fmt.Sprintf("/api/pve/servers/%d", srv.ID)

	// la vista è aperta anche alla sola lettura; il template c'è ma non si può cambiare
	resp, b := e.do(t, "GET", path+"/overview", nil, reader)
	var ov struct {
		Nodes  []struct{ Name string }
		Guests []struct {
			VMID int
			Name string
			Kind string
		}
	}
	if resp.StatusCode != 200 || json.Unmarshal(b, &ov) != nil || len(ov.Nodes) != 1 || len(ov.Guests) != 3 || ov.Guests[1].Kind != "lxc" {
		t.Fatalf("overview: %d %s", resp.StatusCode, b)
	}
	act := func(c *http.Cookie, vmid int, action string) (int, toolRunResult) {
		resp, b := e.do(t, "POST", fmt.Sprintf("%s/guests/%d/%s", path, vmid, action), nil, c)
		var r toolRunResult
		json.Unmarshal(b, &r)
		return resp.StatusCode, r
	}
	if s, _ := act(reader, 100, "reboot"); s != 403 {
		t.Errorf("readonly queued an action: %d", s)
	}
	if s, _ := act(admin, 9000, "start"); s != 400 {
		t.Errorf("template accepted: %d", s)
	}
	if s, _ := act(admin, 100, "delete"); s != 400 {
		t.Errorf("unknown action accepted: %d", s)
	}

	// Admin manual UI reboot executes immediately without approval.
	s, r := act(admin, 100, "reboot")
	if s != 200 || r.Status != "ok" || f.postCount() != 1 || f.posts[0] != "/api2/json/nodes/pve/qemu/100/status/reboot" {
		t.Fatalf("admin reboot: %d %+v posts=%v", s, r, f.posts)
	}

	// MCP action still queues for approval, and re-checks the guest name on approval.
	execTok := e.newToken(t, admin, "stale-check", "exec")
	text, isErr := e.tool(t, execTok, "pve_action", map[string]any{"server": "pve1", "vmid": 101, "action": "start"})
	if isErr || !strings.Contains(text, "pending_approval") {
		t.Fatalf("mcp start: err=%v %s", isErr, text)
	}
	var mcpQueued struct {
		ApprovalID int64 `json:"approval_id"`
	}
	json.Unmarshal([]byte(text), &mcpQueued)
	f.mu.Lock()
	f.name[101] = "other"
	f.mu.Unlock()
	resp, b = e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", mcpQueued.ApprovalID), nil, admin)
	if !strings.Contains(string(b), `"status":"error"`) || f.postCount() != 1 {
		t.Errorf("stale approval ran: %d %s posts=%v", resp.StatusCode, b, f.posts)
	}

	// MCP: stesso percorso, livelli rispettati
	for _, c := range []struct {
		level, action string
		denied        bool
	}{{"read", "reboot", true}, {"exec", "reboot", false}, {"exec", "stop", true}, {"exec", "snapshot", true}, {"privileged", "snapshot", false}} {
		tok := e.newToken(t, admin, "t-"+c.level+c.action, c.level)
		text, isErr := e.tool(t, tok, "pve_action", map[string]any{"server": "pve1", "vmid": 100, "action": c.action})
		if isErr != c.denied || (!c.denied && !strings.Contains(text, "pending_approval")) {
			t.Errorf("%s %s: err=%v %s", c.level, c.action, isErr, text)
		}
	}
	text, isErr = e.tool(t, e.newToken(t, admin, "ro", "read"), "pve_overview", map[string]any{"server": "pve1"})
	if isErr || !strings.Contains(text, `"web"`) {
		t.Errorf("pve_overview: %v %s", isErr, text)
	}

	// ISO e template, storage con il tipo di contenuto, storico di una VM e di un nodo (sola lettura, aperti a tutti)
	_, b = e.do(t, "GET", path+"/media", nil, reader)
	if !strings.Contains(string(b), `"debian-12.iso"`) || !strings.Contains(string(b), `"vztmpl"`) || strings.Contains(string(b), "local-lvm") {
		t.Errorf("media: %s", b)
	}
	_, b = e.do(t, "GET", path+"/overview", nil, reader)
	if !strings.Contains(string(b), `"content":["iso","vztmpl","backup"]`) || !strings.Contains(string(b), `"type":"lvmthin"`) {
		t.Errorf("storage details: %s", b)
	}
	var pts []struct {
		T      int64
		CPU    float64
		Mem    float64
		MaxMem float64
	}
	_, b = e.do(t, "GET", path+"/stats?vmid=100&timeframe=hour", nil, reader)
	if json.Unmarshal(b, &pts) != nil || len(pts) != 1 || pts[0].CPU != 0.5 || pts[0].Mem != 1000 {
		t.Errorf("guest stats (empty slot must be skipped): %s", b)
	}
	_, b = e.do(t, "GET", path+"/stats?node=pve&timeframe=hour", nil, reader)
	if json.Unmarshal(b, &pts) != nil || len(pts) != 1 || pts[0].MaxMem != 2000 {
		t.Errorf("node stats: %s", b)
	}
	for _, q := range []string{"vmid=999&timeframe=hour", "node=nope", "vmid=100&timeframe=forever", "timeframe=hour", "vmid=abc"} {
		if resp, _ := e.do(t, "GET", path+"/stats?"+q, nil, reader); resp.StatusCode < 400 {
			t.Errorf("stats?%s accepted: %d", q, resp.StatusCode)
		}
	}
	rt := e.newToken(t, admin, "pve-read", "read")
	if text, isErr := e.tool(t, rt, "pve_media", map[string]any{"server": "pve1"}); isErr || !strings.Contains(text, "debian-12.iso") {
		t.Errorf("pve_media: %v %s", isErr, text)
	}
	if text, isErr := e.tool(t, rt, "pve_stats", map[string]any{"server": "pve1", "vmid": 100}); isErr || !strings.Contains(text, `"cpu":0.5`) {
		t.Errorf("pve_stats: %v %s", isErr, text)
	}

	// senza token delle operazioni non si accoda nulla; il token si può aggiungere dopo, indipendentemente
	s, body = create(admin, map[string]any{"name": "pve2", "url": f.URL, "monitor_token": pveMonitorTok})
	var srv2 struct{ ID int64 }
	json.Unmarshal([]byte(body), &srv2)
	resp, b = e.do(t, "POST", fmt.Sprintf("/api/pve/servers/%d/guests/100/reboot", srv2.ID), nil, admin)
	if s != 201 || resp.StatusCode != 400 || !strings.Contains(string(b), "operations token") {
		t.Errorf("no ops token: %d %d %s", s, resp.StatusCode, b)
	}
	if resp, _ := e.do(t, "PUT", fmt.Sprintf("/api/pve/servers/%d/operations-token", srv2.ID), map[string]string{"token": pveOpsTok}, admin); resp.StatusCode != 204 {
		t.Errorf("set ops token: %d", resp.StatusCode)
	}

	if es := e.auditEntries(t); !hasAudit(es, "pve.action", "ok", adminEmail) || !hasAudit(es, "approval.request", "pending", adminEmail) {
		t.Errorf("audit incomplete: %+v", es)
	}
	// i token non compaiono nell'audit
	_, raw := e.do(t, "GET", "/api/audit?limit=200", nil, admin)
	if strings.Contains(string(raw), "11111111") || strings.Contains(string(raw), "22222222") {
		t.Error("token leaked in audit")
	}
}

// Collegamento automatico: password SSH una volta, OpsGate si prende da solo i token e dimentica la password.
func TestProxmoxOnboardOverSSH(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	f := newFakePVE(t)
	_, apiPort, _ := net.SplitHostPort(f.Listener.Addr().String())
	apiP, _ := strconv.Atoi(apiPort)
	sum := sha256.Sum256(f.Certificate().Raw)
	certFP := strings.ToUpper(hex.EncodeToString(sum[:]))

	sshd := sshxtest.Start(t)
	_, sshPort, _ := net.SplitHostPort(sshd.Addr)
	sshP, _ := strconv.Atoi(sshPort)
	// il finto nodo risponde allo script con i token che il finto Proxmox accetta
	reply := func(cert string) {
		sshd.Reply("pveum user token add", fmt.Sprintf("@@@ro\n{\"full-tokenid\":\"ro@pve!mon\",\"value\":\"11111111-aaaa-bbbb\"}\n"+
			"@@@ops\n{\"full-tokenid\":\"ops@pve!act\",\"value\":\"22222222-cccc-dddd\"}\n@@@cert\n[{\"fingerprint\":%q}]\n", cert))
	}
	post := func(c *http.Cookie, name, pw string) (int, string) {
		resp, out := e.do(t, "POST", "/api/pve/servers/onboard", map[string]any{
			"name": name, "address": "127.0.0.1", "ssh_port": sshP, "api_port": apiP, "password": pw}, c)
		return resp.StatusCode, string(out)
	}

	reply(certFP)
	if s, _ := post(reader, "x", sshxtest.Password); s != 403 {
		t.Errorf("readonly onboarded: %d", s)
	}
	if s, out := post(admin, "wrong-pw", "nope"); s != 400 || !strings.Contains(out, "SSH") {
		t.Errorf("wrong ssh password: %d %s", s, out)
	}
	reply(strings.Repeat("AB", 32)) // il certificato su 8006 non è del nodo (es. reverse proxy)
	if s, out := post(admin, "wrong-cert", sshxtest.Password); s != 400 || !strings.Contains(out, "certificate") {
		t.Errorf("certificate not of the node: %d %s", s, out)
	}
	if _, list := e.do(t, "GET", "/api/pve/servers", nil, admin); strings.Contains(string(list), "wrong-") {
		t.Errorf("failed onboarding left a server: %s", list)
	}

	reply(certFP)
	s, out := post(admin, "auto", sshxtest.Password)
	if s != 201 || !strings.Contains(out, `"can_operate":true`) || strings.Contains(out, "11111111") || strings.Contains(out, sshxtest.Password) {
		t.Fatalf("onboard: %d %s", s, out)
	}
	if s, _ := post(admin, "auto", sshxtest.Password); s != 409 {
		t.Errorf("duplicate name: %d", s)
	}
	// il server funziona subito, senza che l'utente abbia visto un token
	var srv struct{ ID int64 }
	json.Unmarshal([]byte(out), &srv)
	if resp, b := e.do(t, "GET", fmt.Sprintf("/api/pve/servers/%d/overview", srv.ID), nil, admin); resp.StatusCode != 200 || !strings.Contains(string(b), `"web"`) {
		t.Errorf("overview after onboarding: %d %s", resp.StatusCode, b)
	}
	// né la password SSH né i token compaiono nell'audit; l'impronta SSH sì
	_, raw := e.do(t, "GET", "/api/audit?limit=200", nil, admin)
	if strings.Contains(string(raw), "11111111") || strings.Contains(string(raw), "22222222") || strings.Contains(string(raw), `"password":`) || !strings.Contains(string(raw), "ssh_host_key") {
		t.Errorf("audit: %s", raw)
	}
}
