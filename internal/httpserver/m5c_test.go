package httpserver_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
)

// "Fatto quando" di M5c parte 2: VM e LXC si creano, si duplicano e si salvano solo dopo l'approvazione,
// e tutti i cluster si vedono insieme anche se uno non risponde.
func TestProxmoxCreateCloneBackupAndAllClusters(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	f := newFakePVE(t)

	add := func(name string, f *fakePVE) int64 {
		resp, b := e.do(t, "POST", "/api/pve/servers", map[string]any{"name": name, "url": f.URL, "monitor_token": pveMonitorTok, "operations_token": pveOpsTok}, admin)
		var s struct{ ID int64 }
		if resp.StatusCode != 201 || json.Unmarshal(b, &s) != nil {
			t.Fatalf("add %s: %d %s", name, resp.StatusCode, b)
		}
		return s.ID
	}
	id := add("pve1", f)
	path := fmt.Sprintf("/api/pve/servers/%d", id)

	queue := func(c *http.Cookie, p string, body any) (int, toolRunResult, string) {
		resp, b := e.do(t, "POST", p, body, c)
		var r toolRunResult
		json.Unmarshal(b, &r)
		return resp.StatusCode, r, string(b)
	}
	// Admin manual UI actions execute immediately; run returns the Proxmox request path and form.
	run := func(p string, body any) (string, url.Values) {
		t.Helper()
		before := f.postCount()
		s, r, raw := queue(admin, p, body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if s != 200 || r.Status != "ok" || len(f.posts) != before+1 {
			t.Fatalf("admin %s: %d %s posts=%v", p, s, raw, f.posts)
		}
		return f.posts[before], f.forms[before]
	}
	vm := map[string]any{"kind": "qemu", "node": "pve", "name": "web2", "cores": 2, "memory_mb": 2048, "disk_gb": 32, "storage": "local-lvm", "image": "local:iso/debian-12.iso"}
	ct := map[string]any{"kind": "lxc", "node": "pve", "name": "ct1", "cores": 1, "memory_mb": 512, "disk_gb": 8, "storage": "local-lvm",
		"image": "local:vztmpl/alpine-3.20.tar.zst", "ssh_key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl me@laptop"}
	with := func(base map[string]any, k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range base {
			m[a] = b
		}
		m[k] = v
		return m
	}

	// Admin manual UI VM creation executes immediately; readonly is still forbidden.
	if s, _, _ := queue(reader, path+"/guests", vm); s != 403 {
		t.Errorf("readonly queued a create: %d", s)
	}
	p, form := run(path+"/guests", vm)
	if p != "/api2/json/nodes/pve/qemu" || form.Get("vmid") != "104" || form.Get("name") != "web2" || form.Get("scsi0") != "local-lvm:32" ||
		form.Get("net0") != "virtio,bridge=vmbr0" || form.Get("ide2") != "local:iso/debian-12.iso,media=cdrom" || form.Get("memory") != "2048" {
		t.Errorf("create vm sent %s %v", p, form)
	}

	// Container creation: hostname, template, rootfs, DHCP, unprivileged, SSH key (no password)
	p, form = run(path+"/guests", ct)
	if p != "/api2/json/nodes/pve/lxc" || form.Get("hostname") != "ct1" || form.Get("ostemplate") != "local:vztmpl/alpine-3.20.tar.zst" ||
		form.Get("rootfs") != "local-lvm:8" || form.Get("net0") != "name=eth0,bridge=vmbr0,ip=dhcp" || form.Get("unprivileged") != "1" ||
		!strings.HasPrefix(form.Get("ssh-public-keys"), "ssh-ed25519 ") || form.Get("password") != "" {
		t.Errorf("create lxc sent %s %v", p, form)
	}

	// Validation: invalid options and unknown references are still rejected
	for name, bad := range map[string]map[string]any{
		"bridge with option":      with(vm, "bridge", "vmbr0,firewall=0"),
		"image with option":       with(vm, "image", "local:iso/a.iso,media=disk"),
		"template for a VM":       with(vm, "image", "local:vztmpl/alpine-3.20.tar.zst"),
		"container without image": with(ct, "image", ""),
		"iso for a container":     with(ct, "image", "local:iso/debian-12.iso"),
		"two ssh keys":            with(ct, "ssh_key", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl a\nssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQC"),
		"name with a comma":       with(vm, "name", "a,b"),
		"no cores":                with(vm, "cores", 0),
		"storage without images":  with(vm, "storage", "local"),
		"unknown node":            with(vm, "node", "nope"),
		"id in use":               with(vm, "new_id", 100),
		"unknown kind":            with(vm, "kind", "docker"),
	} {
		if s, _, b := queue(admin, path+"/guests", bad); s != 400 {
			t.Errorf("%s accepted: %d %s", name, s, b)
		}
	}

	// Preview checks options without touching Proxmox, then creation applies them.
	vmOpts := with(with(with(with(with(with(vm, "nic_model", "e1000"), "vlan", 20), "firewall", true), "machine", "q35"), "bios", "ovmf"), "tags", "web, prod")
	beforePreview := f.postCount()
	if s, _, body := queue(admin, path+"/guests?preview=1", vmOpts); s != 200 || f.postCount() != beforePreview || !strings.Contains(body, "VLAN 20") || !strings.Contains(body, "machine q35") {
		t.Errorf("preview vm options: %d posts=%d %s", s, f.postCount(), body)
	}
	p, form = run(path+"/guests", vmOpts)
	if form.Get("net0") != "e1000,bridge=vmbr0,tag=20,firewall=1" || form.Get("machine") != "q35" || form.Get("bios") != "ovmf" ||
		form.Get("efidisk0") != "local-lvm:1,efitype=4m,pre-enrolled-keys=0" || form.Get("tags") != "web;prod" || form.Get("scsi0") != "local-lvm:32" {
		t.Errorf("create vm options sent %v", form)
	}
	_, form = run(path+"/guests", with(with(with(with(vm, "disk_bus", "virtio"), "discard", true), "tpm", true), "start", true))
	if form.Get("virtio0") != "local-lvm:32,discard=on" || form.Get("scsi0") != "" || form.Get("tpmstate0") != "local-lvm:1,version=v2.0" || form.Get("start") != "1" {
		t.Errorf("create vm disk sent %v", form)
	}
	_, form = run(path+"/guests", with(with(with(with(ct, "ip", "10.0.0.5/24"), "gateway", "10.0.0.1"), "nesting", true), "swap_mb", 0))
	if form.Get("net0") != "name=eth0,bridge=vmbr0,ip=10.0.0.5/24,gw=10.0.0.1" || form.Get("features") != "nesting=1" || form.Get("swap") != "0" {
		t.Errorf("create lxc static sent %v", form)
	}
	for name, bad := range map[string]map[string]any{
		"unknown nic model":    with(vm, "nic_model", "x,firewall=0"),
		"vlan out of range":    with(vm, "vlan", 5000),
		"machine for lxc":      with(ct, "machine", "q35"),
		"swap for a VM":        with(vm, "swap_mb", 100),
		"nic model for lxc":    with(ct, "nic_model", "e1000"),
		"gateway without ip":   with(ct, "gateway", "10.0.0.1"),
		"static ip not a CIDR": with(ct, "ip", "10.0.0.5"),
		"tag with an option":   with(vm, "tags", "a,b=c"),
		"unknown cpu type":     with(vm, "cpu_type", "host,flags=-aes"),
		"unknown ostype":       with(vm, "ostype", "dos"),
		"net on create":        with(vm, "net", "net1"),
	} {
		if s, _, b := queue(admin, path+"/guests", bad); s != 400 {
			t.Errorf("%s accepted: %d %s", name, s, b)
		}
	}

	// reti disponibili e configurazione attuale (sola lettura)
	_, nb := e.do(t, "GET", path+"/networks", nil, reader)
	if !strings.Contains(string(nb), `"vmbr1"`) || !strings.Contains(string(nb), `"dmz"`) || !strings.Contains(string(nb), `"vlan_aware":true`) {
		t.Errorf("networks: %s", nb)
	}
	_, nb = e.do(t, "GET", path+"/guests/100/config", nil, reader)
	if !strings.Contains(string(nb), `"cpu_type":"host"`) || !strings.Contains(string(nb), `"memory_mb":2048`) || !strings.Contains(string(nb), `"agent":true`) ||
		!strings.Contains(string(nb), `"model":"virtio"`) || !strings.Contains(string(nb), `"vlan":10`) || strings.Index(string(nb), `"net0"`) > strings.Index(string(nb), `"net1"`) {
		t.Errorf("guest config: %s", nb)
	}

	// modificare la scheda di rete: cambia solo quello che si chiede, il MAC resta
	if p, form = run(path+"/guests/100/config", map[string]any{"bridge": "vmbr1", "vlan": 0}); p != "/api2/json/nodes/pve/qemu/100/config" || form.Get("net0") != "virtio=BC:24:11:AA:BB:CC,bridge=vmbr1,firewall=1" || form.Get("cores") != "" {
		t.Errorf("config net sent %s %v", p, form)
	}
	if _, form = run(path+"/guests/100/config", map[string]any{"net": "net1", "nic_model": "virtio", "onboot": false, "tags": "x"}); form.Get("net1") != "virtio=BC:24:11:00:00:01,bridge=vmbr1" || form.Get("onboot") != "0" || form.Get("tags") != "x" {
		t.Errorf("config net1 sent %v", form)
	}
	for name, bad := range map[string]map[string]any{
		"create-only option": {"bios": "ovmf"},
		"swap on a VM":       {"swap_mb": 10},
		"bad card name":      {"net": "net0,x=1", "vlan": 5},
	} {
		if s, _, b := queue(admin, path+"/guests/100/config", bad); s != 400 {
			t.Errorf("config with %s accepted: %d %s", name, s, b)
		}
	}

	// aggiungere e togliere dischi e schede di una VM che c'è già, flag CPU, svuotare tags
	p, form = run(path+"/guests/100/config", map[string]any{
		"extra_disks": []map[string]any{{"storage": "local-lvm", "size_gb": 10, "bus": "sata"}},
		"extra_nics":  []map[string]any{{"bridge": "vmbr1", "vlan": 20}},
		"cpu_flags":   []string{"-aes", "+pcid"},
		"remove":      []string{"net1", "tags"},
	})
	if form.Get("sata0") != "local-lvm:10" || form.Get("net2") != "virtio,bridge=vmbr1,tag=20" || form.Get("cpu") != "host,flags=-aes;+pcid" ||
		form.Get("delete") != "net1,tags" || form.Get("net0") != "" {
		t.Errorf("config devices sent %s %v", p, form)
	}
	for name, bad := range map[string]map[string]any{
		"disk with an option inside": {"extra_disks": []map[string]any{{"storage": "local-lvm,x=1", "size_gb": 1}}},
		"clear and set":              {"tags": "a", "remove": []string{"tags"}},
		"unknown CPU flag":           {"cpu_flags": []string{"+evil"}},
		"remove something else":      {"remove": []string{"efidisk0"}},
		"disk added to a container":  {"extra_disks": []map[string]any{{"storage": "local-lvm", "size_gb": 1}}, "vmid_is_lxc": true},
	} {
		target := "100"
		if bad["vmid_is_lxc"] != nil {
			delete(bad, "vmid_is_lxc")
			target = "101"
		}
		if s, _, b := queue(admin, path+"/guests/"+target+"/config", bad); s != 400 {
			t.Errorf("config with %s accepted: %d %s", name, s, b)
		}
	}

	// nuova parità: machine/viommu, cpu hidden/hv-vendor-id, replace disk, LXC extra NIC + mount points, move_disk/move_volume
	_, form = run(path+"/guests/100/config", map[string]any{
		"machine":      "pc-q35-9.0",
		"viommu":       "intel",
		"cpu_hidden":   true,
		"hv_vendor_id": "proxmox",
		"extra_disks":  []map[string]any{{"slot": "scsi0", "storage": "local-lvm", "size_gb": 40, "no_backup": true}},
	})
	if form.Get("machine") != "pc-q35-9.0,viommu=intel" || form.Get("cpu") != "host,flags=+aes,hidden=1,hv-vendor-id=proxmox" || form.Get("scsi0") != "local-lvm:40,backup=0" {
		t.Errorf("config vm parity sent %v", form)
	}
	_, form = run(path+"/guests/101/config", map[string]any{
		"extra_nics":   []map[string]any{{"bridge": "vmbr1", "ip": "10.0.0.9/24"}},
		"mount_points": []map[string]any{{"storage": "local-lvm", "size_gb": 5, "path": "/logs", "no_backup": true}},
	})
	if form.Get("net1") != "name=eth1,bridge=vmbr1,ip=10.0.0.9/24" || form.Get("mp1") != "local-lvm:5,mp=/logs,backup=0" {
		t.Errorf("config lxc parity sent %v", form)
	}
	if p, form = run(path+"/guests/100/move_disk", map[string]any{"disk": "scsi0", "storage": "local-lvm", "delete_source": true}); p != "/api2/json/nodes/pve/qemu/100/move_disk" || form.Get("disk") != "scsi0" || form.Get("storage") != "local-lvm" || form.Get("delete") != "1" {
		t.Errorf("move_disk vm sent %s %v", p, form)
	}
	if p, form = run(path+"/guests/101/move_disk", map[string]any{"disk": "rootfs", "storage": "local-lvm"}); p != "/api2/json/nodes/pve/lxc/101/move_volume" || form.Get("volume") != "rootfs" || form.Get("storage") != "local-lvm" || form.Get("delete") != "0" {
		t.Errorf("move_disk lxc sent %s %v", p, form)
	}

	// duplicare: copia completa con l'id libero; un template si può duplicare; un LXC usa "hostname"
	if p, form = run(path+"/guests/100/clone", map[string]any{"new_name": "web-copy"}); p != "/api2/json/nodes/pve/qemu/100/clone" || form.Get("newid") != "104" || form.Get("name") != "web-copy" || form.Get("full") != "1" {
		t.Errorf("clone sent %s %v", p, form)
	}
	if p, form = run(path+"/guests/101/clone", map[string]any{"new_name": "db-copy", "new_id": 300}); p != "/api2/json/nodes/pve/lxc/101/clone" || form.Get("hostname") != "db-copy" || form.Get("newid") != "300" || form.Get("name") != "" {
		t.Errorf("clone lxc sent %s %v", p, form)
	}
	if s, _, b := queue(admin, path+"/guests/9000/clone", nil); s != 200 {
		t.Errorf("template not cloneable: %d %s", s, b)
	}
	for name, body := range map[string]map[string]any{"bad name": {"new_name": "x y"}, "id in use": {"new_id": 101}, "storage without images": {"storage": "local"}} {
		if s, _, b := queue(admin, path+"/guests/100/clone", body); s != 400 {
			t.Errorf("clone with %s accepted: %d %s", name, s, b)
		}
	}

	// backup: solo su uno storage che ammette i backup; modo di default snapshot
	if p, form = run(path+"/guests/100/backup", map[string]any{"storage": "local"}); p != "/api2/json/nodes/pve/vzdump" || form.Get("vmid") != "100" || form.Get("storage") != "local" || form.Get("mode") != "snapshot" || form.Get("compress") != "zstd" {
		t.Errorf("backup sent %s %v", p, form)
	}
	for name, body := range map[string]map[string]any{"no storage": nil, "storage without backups": {"storage": "local-lvm"}, "bad mode": {"storage": "local", "mode": "x"}} {
		if s, _, b := queue(admin, path+"/guests/100/backup", body); s != 400 {
			t.Errorf("backup with %s accepted: %d %s", name, s, b)
		}
	}
	_, b := e.do(t, "GET", path+"/backups", nil, reader)
	if i, j := strings.Index(string(b), "-new."), strings.Index(string(b), "-old."); i < 0 || j < 0 || i > j || strings.Contains(string(b), `"iso"`) {
		t.Errorf("backups (newest first): %s", b)
	}

	// MCP: backup è exec, clone e create sono privileged
	for i, c := range []struct {
		level, tool string
		args        map[string]any
		denied      bool
	}{
		{"read", "pve_action", map[string]any{"action": "backup", "vmid": 100, "storage": "local"}, true},
		{"exec", "pve_action", map[string]any{"action": "backup", "vmid": 100, "storage": "local"}, false},
		{"exec", "pve_action", map[string]any{"action": "clone", "vmid": 100}, true},
		{"exec", "pve_create", with(vm, "server", "pve1"), true},
		{"privileged", "pve_action", map[string]any{"action": "clone", "vmid": 100, "new_name": "c2"}, false},
		{"privileged", "pve_create", vm, false},
		{"privileged", "pve_create", with(vm, "bridge", "vmbr0,firewall=0"), true},
	} {
		c.args["server"] = "pve1"
		text, isErr := e.tool(t, e.newToken(t, admin, fmt.Sprintf("t%d-%s", i, c.level), c.level), c.tool, c.args)
		if isErr != c.denied || (!c.denied && !strings.Contains(text, "pending_approval")) {
			t.Errorf("%s %s %v: err=%v %s", c.level, c.tool, c.args, isErr, text)
		}
	}

	// tutti i cluster insieme: uno che non risponde compare con il suo errore e non rovina la vista
	add("pve2", newFakePVE(t))
	f3 := newFakePVE(t)
	add("pve3", f3)
	f3.Close()
	var all []struct {
		Name     string
		Overview *struct{ Guests []struct{ VMID int } }
		Error    string
	}
	_, b = e.do(t, "GET", "/api/pve/overview", nil, reader)
	if err := json.Unmarshal(b, &all); err != nil || len(all) != 3 {
		t.Fatalf("all clusters: %s", b)
	}
	for _, c := range all {
		if (c.Name == "pve3") != (c.Error != "" && c.Overview == nil) || (c.Name != "pve3" && (c.Overview == nil || len(c.Overview.Guests) != 3)) {
			t.Errorf("cluster %s: %+v", c.Name, c)
		}
	}
	if text, isErr := e.tool(t, e.newToken(t, admin, "all", "read"), "pve_overview", map[string]any{"server": "all"}); isErr || !strings.Contains(text, `"pve2"`) || !strings.Contains(text, `"error"`) {
		t.Errorf("pve_overview all: %v %s", isErr, text)
	}

	if es := e.auditEntries(t); !hasAudit(es, "pve.action", "ok", adminEmail) || !hasAudit(es, "pve.backups", "ok", readerEmail) {
		t.Errorf("audit incomplete: %+v", es)
	}
}

// "Aggiorna permessi": un server collegato in automatico riceve il ruolo nuovo con una password SSH digitata ora;
// uno con token fatti a mano no (i suoi diritti non sono di OpsGate).
func TestProxmoxRefreshPermissions(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	f := newFakePVE(t)
	_, apiPort, _ := net.SplitHostPort(f.Listener.Addr().String())
	apiP, _ := strconv.Atoi(apiPort)
	sum := sha256.Sum256(f.Certificate().Raw)
	sshd := sshxtest.Start(t)
	_, sshPort, _ := net.SplitHostPort(sshd.Addr)
	sshP, _ := strconv.Atoi(sshPort)
	sshd.Reply("pveum user token add", fmt.Sprintf("@@@ro\n{\"full-tokenid\":\"ro@pve!mon\",\"value\":\"11111111-aaaa-bbbb\"}\n"+
		"@@@ops\n{\"full-tokenid\":\"opsgate-ops@pve!og-1\",\"value\":\"33333333-eeee-ffff\"}\n@@@cert\n[{\"fingerprint\":%q}]\n", hex.EncodeToString(sum[:])))
	resp, b := e.do(t, "POST", "/api/pve/servers/onboard", map[string]any{"name": "auto", "address": "127.0.0.1", "ssh_port": sshP, "api_port": apiP, "password": sshxtest.Password}, admin)
	var auto struct{ ID int64 }
	if resp.StatusCode != 201 || json.Unmarshal(b, &auto) != nil {
		t.Fatalf("onboard: %d %s", resp.StatusCode, b)
	}
	resp, b = e.do(t, "POST", "/api/pve/servers", map[string]any{"name": "manual", "url": f.URL, "monitor_token": pveMonitorTok, "operations_token": pveOpsTok}, admin)
	var manual struct{ ID int64 }
	if resp.StatusCode != 201 || json.Unmarshal(b, &manual) != nil {
		t.Fatalf("manual: %d %s", resp.StatusCode, b)
	}
	refresh := func(c *http.Cookie, id int64, pw string) (int, string) {
		resp, b := e.do(t, "POST", fmt.Sprintf("/api/pve/servers/%d/permissions", id), map[string]any{"ssh_port": sshP, "password": pw}, c)
		return resp.StatusCode, string(b)
	}
	if s, _ := refresh(reader, auto.ID, sshxtest.Password); s != 403 {
		t.Errorf("readonly refreshed: %d", s)
	}
	if s, b := refresh(admin, auto.ID, "nope"); s != 400 || !strings.Contains(b, "SSH") {
		t.Errorf("wrong password: %d %s", s, b)
	}
	if s, b := refresh(admin, manual.ID, sshxtest.Password); s != 400 || !strings.Contains(b, "created by OpsGate") {
		t.Errorf("manual tokens: %d %s", s, b)
	}
	if s, b := refresh(admin, 9999, sshxtest.Password); s != 404 {
		t.Errorf("unknown server: %d %s", s, b)
	}
	if s, b := refresh(admin, auto.ID, sshxtest.Password); s != 204 {
		t.Errorf("refresh: %d %s", s, b)
	}
	_, raw := e.do(t, "GET", "/api/audit?limit=200", nil, admin)
	if !strings.Contains(string(raw), "pve.permissions") || strings.Contains(string(raw), sshxtest.Password) {
		t.Errorf("audit: %s", raw)
	}
}
