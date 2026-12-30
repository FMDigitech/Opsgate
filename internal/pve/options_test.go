package pve

import (
	"net/url"
	"testing"
)

func TestEditNICKeepsMACAndOtherSettings(t *testing.T) {
	zero, one, on := 0, 10, true
	for _, c := range []struct {
		name string
		r    Request
		cur  string
		want string
	}{
		{"bridge only", Request{Kind: "qemu", Bridge: "vmbr1"}, "virtio=AA:BB,bridge=vmbr0,tag=10,firewall=1", "virtio=AA:BB,bridge=vmbr1,tag=10,firewall=1"},
		{"model only", Request{Kind: "qemu", NICModel: "e1000"}, "virtio=AA:BB,bridge=vmbr0,rate=5", "e1000=AA:BB,bridge=vmbr0,rate=5"},
		{"remove the tag", Request{Kind: "qemu", VLAN: &zero}, "virtio=AA:BB,bridge=vmbr0,tag=10", "virtio=AA:BB,bridge=vmbr0"},
		{"set tag and firewall", Request{Kind: "lxc", VLAN: &one, Firewall: &on}, "name=eth0,bridge=vmbr0,hwaddr=AA:BB,ip=dhcp,type=veth", "name=eth0,bridge=vmbr0,hwaddr=AA:BB,ip=dhcp,type=veth,tag=10,firewall=1"},
		{"container ignores the model", Request{Kind: "lxc", Bridge: "vmbr2"}, "name=eth0,bridge=vmbr0,ip=dhcp", "name=eth0,bridge=vmbr2,ip=dhcp"},
	} {
		if got := c.r.editNIC(c.cur); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestValidateOptions(t *testing.T) {
	five := 5000
	base := func() Request {
		return Request{Action: "create", Kind: "qemu", Name: "a", Node: "pve", Storage: "s", Cores: 1, MemoryMB: 512, DiskGB: 1}
	}
	r := base()
	if err := r.Validate(); err != nil || r.NICModel != "virtio" || r.DiskBus != "scsi" || r.Bridge != "vmbr0" {
		t.Fatalf("defaults: %v %+v", err, r)
	}
	for name, mod := range map[string]func(*Request){
		"vlan too big":       func(r *Request) { r.VLAN = &five },
		"option in a model":  func(r *Request) { r.NICModel = "virtio,firewall=0" },
		"swap on a VM":       func(r *Request) { r.SwapMB = &five },
		"tag with =":         func(r *Request) { r.Tags = "a=b" },
		"gateway without ip": func(r *Request) { r.Kind, r.Image, r.Gateway = "lxc", "s:vztmpl/a.tar.zst", "10.0.0.1" },
	} {
		r := base()
		mod(&r)
		if r.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	r = base()
	r.Tags = "web, prod"
	if err := r.Validate(); err != nil || r.Tags != "web;prod" {
		t.Errorf("tags: %v %q", err, r.Tags)
	}
	e := Request{Action: "config", BIOS: "ovmf"} // create-only option on an edit
	if e.Validate() == nil {
		t.Error("bios accepted when editing")
	}
}

func TestCreateFormHardware(t *testing.T) {
	on, ten := true, 10
	base := func() Request {
		return Request{Action: "create", Kind: "qemu", Name: "a", Node: "pve", Storage: "s", Cores: 1, MemoryMB: 512, DiskGB: 8}
	}
	r := base()
	r.IOThread, r.DiskCache, r.Image, r.MAC, r.Firewall = true, "writeback", "cdrom", "BC:24:11:00:00:01", &on
	r.ExtraDisks = []Disk{{SizeGB: 100, Bus: "sata", Storage: "t"}, {SizeGB: 5}}
	r.ExtraNICs = []NetCard{{Bridge: "vmbr1", VLAN: &ten}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	f := r.createForm(101)
	for k, want := range map[string]string{
		"scsi0": "s:8,cache=writeback,iothread=1", "sata0": "t:100", "scsi1": "s:5", "scsihw": "virtio-scsi-single",
		"net0": "virtio=BC:24:11:00:00:01,bridge=vmbr0,firewall=1", "net1": "virtio,bridge=vmbr1,tag=10", "ide2": "cdrom,media=cdrom",
	} {
		if f.Get(k) != want {
			t.Errorf("%s: got %q, want %q", k, f.Get(k), want)
		}
	}

	nn := base()
	nn.NoNet = true
	if err := nn.Validate(); err != nil || nn.createForm(0).Get("net0") != "" || nn.Bridge != "" {
		t.Errorf("no_net: %v %+v", err, nn.createForm(0))
	}

	sata := func(r *Request) {
		r.DiskBus, r.ExtraDisks = "sata", make([]Disk, 6)
		for i := range r.ExtraDisks {
			r.ExtraDisks[i].SizeGB = 1
		}
	}
	for name, mod := range map[string]func(*Request){
		"iothread without the single controller": func(r *Request) { r.IOThread, r.SCSIController = true, "lsi" },
		"iothread on sata":                       func(r *Request) { r.IOThread, r.DiskBus = true, "sata" },
		"multicast MAC":                          func(r *Request) { r.MAC = "01:24:11:00:00:01" },
		"option in a cache":                      func(r *Request) { r.DiskCache = "none,iothread=1" },
		"no_net with a bridge":                   func(r *Request) { r.NoNet, r.Bridge = true, "vmbr0" },
		"mtu on e1000":                           func(r *Request) { r.NICModel, r.MTU = "e1000", 1500 },
		"seven sata disks":                       sata,
		"nic_model on container extra card":      func(r *Request) { r.Kind, r.Image, r.ExtraNICs = "lxc", "s:vztmpl/a.tar.zst", []NetCard{{Bridge: "vmbr1", Model: "e1000"}} },
		"cdrom on a container":                   func(r *Request) { r.Kind, r.Image = "lxc", "cdrom" },
	} {
		r := base()
		mod(&r)
		if r.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}

	ov := &Overview{Nodes: []Node{{Name: "pve", Status: "online"}}, Pools: []string{"web"},
		Storage: []Storage{{Name: "s", Node: "pve", Status: "available", Type: "lvmthin", Content: []string{"images"}}}}
	r = base()
	r.Pool, r.DiskFormat = "web", "qcow2"
	if err := r.Validate(); err != nil || ov.Check(r, "pve") == nil {
		t.Errorf("qcow2 on lvmthin: %v", err)
	}
	r.DiskFormat, r.Pool = "", "db"
	if r.Validate() != nil || ov.Check(r, "pve") == nil {
		t.Error("an unknown pool was accepted")
	}
	r.Pool = "web"
	if err := ov.Check(r, "pve"); err != nil {
		t.Error(err)
	}
}

func TestFirstNet(t *testing.T) {
	for _, c := range []struct {
		cfg  map[string]any
		want string
	}{
		{map[string]any{"net0": "a", "net1": "b"}, "net0"},
		{map[string]any{"net1": "b", "net3": "c"}, "net1"}, // real guests have net1 only
		{map[string]any{}, "net0"},
	} {
		if got := firstNet(c.cfg); got != c.want {
			t.Errorf("%v: got %s, want %s", c.cfg, got, c.want)
		}
	}
}

func TestMoreOptions(t *testing.T) {
	order, tty, nine := 2, 3, 9
	yes := true
	ok := func(r Request) url.Values {
		t.Helper()
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
		return r.createForm(100)
	}
	vm := ok(Request{Action: "create", Kind: "qemu", Name: "a", Node: "pve", Storage: "s", Cores: 1, MemoryMB: 512, DiskGB: 1,
		More: More{Protection: &yes, VCPUs: 1, Hotplug: "network,disk", RNG: true, Watchdog: "i6300esb",
			CloudInit: true, CIUser: "ops", Nameserver: "1.1.1.1  8.8.8.8", Tablet: &yes}, SSHKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl x"})
	for k, want := range map[string]string{"protection": "1", "vcpus": "1", "hotplug": "network,disk", "rng0": "source=/dev/urandom",
		"watchdog": "model=i6300esb,action=reset", "ide0": "s:cloudinit", "ipconfig0": "ip=dhcp", "ciuser": "ops", "nameserver": "1.1.1.1 8.8.8.8", "tablet": "1"} {
		if vm.Get(k) != want {
			t.Errorf("vm %s = %q, want %q", k, vm.Get(k), want)
		}
	}
	ct := ok(Request{Action: "create", Kind: "lxc", Name: "a", Node: "pve", Storage: "s", Image: "local:vztmpl/a.tar.zst", Cores: 1, MemoryMB: 512, DiskGB: 1, Nesting: true,
		More: More{StartOrder: &order, StartUp: 30, Timezone: "Europe/Rome", TTY: &tty, CMode: "console", MPs: []MP{{Storage: "s", SizeGB: 2, Path: "/data", NoBackup: true}}}})
	for k, want := range map[string]string{"features": "nesting=1", "startup": "order=2,up=30", "timezone": "Europe/Rome", "tty": "3", "cmode": "console", "mp0": "s:2,mp=/data,backup=0"} {
		if ct.Get(k) != want {
			t.Errorf("ct %s = %q, want %q", k, ct.Get(k), want)
		}
	}
	base := func() Request {
		return Request{Action: "create", Kind: "qemu", Name: "a", Node: "pve", Storage: "s", Cores: 1, MemoryMB: 512, DiskGB: 1}
	}
	for name, mod := range map[string]func(*Request){
		"hotplug injection":    func(r *Request) { r.Hotplug = "network,bridge=x" },
		"startup on a VM":      func(r *Request) { r.StartOrder = &order },
		"nameserver not an IP": func(r *Request) { r.Nameserver = "1.1.1.1,foo=1" },
		"ci user with a comma": func(r *Request) { r.CloudInit, r.CIUser = true, "a,b" },
		"ciuser no cloudinit":  func(r *Request) { r.CIUser = "ops" },
		"ip on a VM":           func(r *Request) { r.IP = "10.0.0.5/24" },
		"startup up no order":  func(r *Request) { r.Kind, r.Image, r.StartUp = "lxc", "s:vztmpl/a.tar.zst", 5 },
		"timezone on a VM":     func(r *Request) { r.Timezone = "host" },
		"mount path with ..": func(r *Request) {
			r.Kind, r.Image, r.MPs = "lxc", "s:vztmpl/a.tar.zst", []MP{{Storage: "s", SizeGB: 1, Path: "/a/../b"}}
		},
		"watchdog":         func(r *Request) { r.Watchdog = "x,y=1" },
		"tty out of range": func(r *Request) { r.Kind, r.Image, r.TTY = "lxc", "s:vztmpl/a.tar.zst", &nine },
	} {
		r := base()
		mod(&r)
		if err := r.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
