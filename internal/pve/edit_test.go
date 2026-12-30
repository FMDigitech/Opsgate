package pve

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestCPUValue(t *testing.T) {
	for _, c := range []struct {
		name string
		r    Request
		cur  string
		want string
	}{
		{"new VM, type only", Request{CPUType: "host"}, "", "host"},
		{"new VM, flags", Request{CPUType: "host", More: More{CPUFlags: []string{"+aes", "-pcid"}}}, "", "host,flags=+aes;-pcid"},
		{"edit: type keeps flags and the rest", Request{CPUType: "kvm64"}, "host,flags=+aes,hidden=1", "kvm64,flags=+aes,hidden=1"},
		{"edit: flags keep the type", Request{More: More{CPUFlags: []string{"-md-clear"}}}, "cputype=host,flags=+aes", "host,flags=-md-clear"},
		{"edit: drop the flags", Request{More: More{Remove: []string{"cpu_flags"}}}, "host,flags=+aes,hidden=1", "host,hidden=1"},
		{"nothing asked", Request{}, "host", ""},
	} {
		if got := c.r.cpuValue(c.cur); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestEditFormDevices(t *testing.T) {
	cur := map[string]any{
		"scsi0": "local-lvm:vm-100-disk-0,size=32G", "ide2": "none,media=cdrom", "net1": "virtio=AA:BB,bridge=vmbr0",
		"startup": "order=3,up=30", "cpu": "host",
	}
	order := 5
	r := Request{Action: "config", Kind: "qemu",
		ExtraDisks: []Disk{{Storage: "s", SizeGB: 10, Bus: "sata"}, {Storage: "s", SizeGB: 4, Bus: "ide"}, {Storage: "s", SizeGB: 8, Bus: "scsi"}},
		ExtraNICs:  []NetCard{{Bridge: "vmbr2", Model: "virtio"}},
		More:       More{StartOrder: &order, CPUFlags: []string{"+aes"}, Remove: []string{"net1", "tags"}},
	}
	f, err := r.editForm("qemu", cur)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"sata0": "s:10", "ide0": "s:4", "scsi1": "s:8", // ide2 is the CD drive, scsi0 is the system disk
		"net0": "virtio,bridge=vmbr2", "startup": "order=5,up=30", "cpu": "host,flags=+aes", "delete": "net1,tags",
	} {
		if f.Get(k) != want {
			t.Errorf("%s: got %q, want %q", k, f.Get(k), want)
		}
	}
	if f.Has("net1") {
		t.Error("net1 is removed but also written")
	}
	for name, mod := range map[string]func(*Request){
		"remove a card that is not there": func(r *Request) { r.Remove = []string{"net5"} },
		"change and remove a card":        func(r *Request) { r.Net, r.Bridge, r.Remove = "net1", "vmbr3", []string{"net1"} },
	} {
		bad := Request{Action: "config"}
		mod(&bad)
		if _, err := bad.editForm("qemu", cur); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	full := map[string]any{}
	for i := 0; i < busLimit["sata"]; i++ {
		full["sata"+strconv.Itoa(i)] = "s:1"
	}
	if _, err := (&Request{Action: "config", ExtraDisks: []Disk{{Storage: "s", SizeGB: 1, Bus: "sata"}}}).editForm("qemu", full); err == nil {
		t.Error("a seventh sata disk accepted")
	}
}

func TestValidateEditAndHardware(t *testing.T) {
	one := 1
	base := Request{Action: "create", Kind: "qemu", Name: "a", Node: "n", Storage: "s", Cores: 1, MemoryMB: 512, DiskGB: 1}
	withMore := func(m More) Request { r := base; r.More = m; return r }
	for name, r := range map[string]Request{
		"remove junk":              {Action: "config", More: More{Remove: []string{"efidisk0"}}},
		"set and clear tags":       {Action: "config", Tags: "a", More: More{Remove: []string{"tags"}}},
		"set and clear startup":    {Action: "config", More: More{StartOrder: &one, Remove: []string{"startup"}}},
		"unknown flag":             {Action: "config", More: More{CPUFlags: []string{"+evil,flags=1"}}},
		"flag twice":               {Action: "config", More: More{CPUFlags: []string{"+aes", "-aes"}}},
		"flag without sign":        {Action: "config", More: More{CPUFlags: []string{"aes"}}},
		"new disk without size":    {Action: "config", ExtraDisks: []Disk{{Storage: "s"}}},
		"new disk, bad storage":    {Action: "config", ExtraDisks: []Disk{{Storage: "s,x=1", SizeGB: 1}}},
		"new card without bridge":  {Action: "config", ExtraNICs: []NetCard{{}}},
		"efi storage without ovmf": withMore(More{EFIStorage: "t"}),
		"watchdog action alone":    withMore(More{WDAction: "poweroff"}),
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	ok := Request{Action: "config", ExtraDisks: []Disk{{Storage: "s", SizeGB: 1}}, ExtraNICs: []NetCard{{Bridge: "vmbr1"}}, More: More{Remove: []string{"scsi1", "cpu_flags"}}}
	if err := ok.Validate(); err != nil || ok.ExtraDisks[0].Bus != "scsi" || ok.ExtraNICs[0].qemu() != "virtio,bridge=vmbr1" {
		t.Errorf("edit with devices: %v %+v", err, ok)
	}
	if err := (&Request{Action: "config", Kind: "lxc", ExtraDisks: []Disk{{Storage: "s", SizeGB: 1}}}).checkOptions("lxc"); err == nil {
		t.Error("a disk added to a container")
	}
}

// ide2 holds the install media and ide0 the cloud-init drive: ide disks go around them, and fewer fit.
func TestIDEDisksAvoidReservedSlots(t *testing.T) {
	r := Request{Action: "create", Kind: "qemu", Name: "a", Node: "n", Storage: "s", Cores: 1, MemoryMB: 512, DiskGB: 2, DiskBus: "ide",
		Image: "local:iso/a.iso", ExtraDisks: []Disk{{SizeGB: 3}, {SizeGB: 4, Bus: "scsi"}}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	f := r.createForm(100)
	for k, want := range map[string]string{"ide0": "s:2", "ide1": "s:3", "scsi0": "s:4", "ide2": "local:iso/a.iso,media=cdrom"} {
		if f.Get(k) != want {
			t.Errorf("%s: got %q, want %q", k, f.Get(k), want)
		}
	}
	r.ExtraDisks = []Disk{{SizeGB: 3}, {SizeGB: 4}} // three ide disks: only ide0, ide1 and ide3 are free
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if f = r.createForm(100); f.Get("ide3") != "s:4" {
		t.Errorf("ide3: %q", f.Get("ide3"))
	}
	r.CloudInit = true // ide0 is taken too: two slots left, three disks do not fit
	if r.Validate() == nil {
		t.Error("three ide disks with media and cloud-init accepted")
	}
}

func TestEFIAndTPMStorage(t *testing.T) {
	r := Request{Action: "create", Kind: "qemu", Name: "a", Node: "n", Storage: "s", Cores: 1, MemoryMB: 512, DiskGB: 1,
		BIOS: "ovmf", TPM: true, CPUType: "host", AsyncIO: "native",
		More: More{EFIStorage: "fast", TPMStorage: "slow", CPUFlags: []string{"+aes"}, RNG: true, RNGSource: "/dev/hwrng", Watchdog: "ib700", WDAction: "poweroff"}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	f := r.createForm(100)
	for k, want := range map[string]string{
		"efidisk0": "fast:1,efitype=4m,pre-enrolled-keys=0", "tpmstate0": "slow:1,version=v2.0", "cpu": "host,flags=+aes",
		"scsi0": "s:1,aio=native", "rng0": "source=/dev/hwrng", "watchdog": "model=ib700,action=poweroff",
	} {
		if f.Get(k) != want {
			t.Errorf("%s: got %q, want %q", k, f.Get(k), want)
		}
	}
	if !strings.Contains(r.extras(), "EFI disk on fast") {
		t.Errorf("the approver does not see the EFI storage: %s", r.extras())
	}
}

// The body the wizard sends (see toBody in pve-draft.ts) for a UEFI VM with an IDE disk, CPU flags and the new Extra options.
func TestWizardBodyIsAccepted(t *testing.T) {
	body := `{"action":"create","kind":"qemu","node":"pve","name":"t1","cores":2,"memory_mb":2048,"disk_gb":32,"storage":"local-lvm",
	"bridge":"vmbr0","firewall":true,"ostype":"l26","bios":"ovmf","tpm":true,"scsi_controller":"virtio-scsi-single","sockets":1,
	"cpu_type":"EPYC-Milan","cpu_flags":["+aes","-md-clear"],"disk_bus":"ide","async_io":"native","efi_storage":"dirstore","tpm_storage":"dirstore",
	"rng":true,"rng_source":"/dev/hwrng","watchdog":"ib700","watchdog_action":"poweroff"}`
	var r Request
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	f := r.createForm(100)
	for k, want := range map[string]string{
		"ide0": "local-lvm:32,aio=native", "cpu": "EPYC-Milan,flags=+aes;-md-clear", "efidisk0": "dirstore:1,efitype=4m,pre-enrolled-keys=0",
		"tpmstate0": "dirstore:1,version=v2.0", "rng0": "source=/dev/hwrng", "watchdog": "model=ib700,action=poweroff",
	} {
		if f.Get(k) != want {
			t.Errorf("%s: got %q, want %q", k, f.Get(k), want)
		}
	}
}

// The form keeps its own copy of the lists (web/components/pve-draft.ts): a value the backend knows must be in it, or it is not offered.
func TestFormOffersEveryListedValue(t *testing.T) {
	src, err := os.ReadFile("../../web/components/pve-draft.ts")
	if err != nil {
		t.Skip("no web sources next to the backend")
	}
	for name, list := range map[string][]string{
		"CPUTypes": CPUTypes, "VGATypes": VGATypes, "NICModels": NICModels, "OSTypes": OSTypes,
		// the first of these three is the form's empty choice (the Proxmox default)
		"DiskAsyncIOs": DiskAsyncIOs[1:], "CPUFlags": CPUFlags, "VIOMMUs": VIOMMUs, "rngSources": rngSources[1:], "wdActions": wdActions[1:],
	} {
		for _, v := range list {
			if !strings.Contains(string(src), `"`+v+`"`) {
				t.Errorf("%s: %q is accepted by the API but not offered by the form", name, v)
			}
		}
	}
}

func TestEveryListedValueIsAccepted(t *testing.T) { // the dropdowns of the form offer exactly these
	for _, v := range CPUTypes {
		if err := (&Request{Action: "config", CPUType: v}).Validate(); err != nil {
			t.Errorf("cpu %s: %v", v, err)
		}
	}
	for _, v := range VGATypes {
		if err := (&Request{Action: "config", VGA: v}).Validate(); err != nil {
			t.Errorf("vga %s: %v", v, err)
		}
	}
	for _, v := range NICModels {
		if err := (&Request{Action: "config", NICModel: v}).Validate(); err != nil {
			t.Errorf("nic %s: %v", v, err)
		}
	}
}

func TestNewProxmoxParityFeatures(t *testing.T) {
	on, off, vlan := true, false, 20

	// 1. Multiple NICs on container (create + edit)
	ct := Request{
		Action: "create", Kind: "lxc", Name: "ct1", Node: "pve", Storage: "s", Image: "local:vztmpl/a.tar.zst",
		Cores: 1, MemoryMB: 512, DiskGB: 8, Bridge: "vmbr0", IP: "10.0.0.2/24", Gateway: "10.0.0.1",
		ExtraNICs: []NetCard{{Bridge: "vmbr1", VLAN: &vlan, Firewall: true, IP: "10.1.0.2/24"}, {Bridge: "vmbr2"}},
	}
	if err := ct.Validate(); err != nil {
		t.Fatal(err)
	}
	f := ct.createForm(101)
	for k, want := range map[string]string{
		"net0": "name=eth0,bridge=vmbr0,ip=10.0.0.2/24,gw=10.0.0.1",
		"net1": "name=eth1,bridge=vmbr1,ip=10.1.0.2/24,tag=20,firewall=1",
		"net2": "name=eth2,bridge=vmbr2,ip=dhcp",
	} {
		if f.Get(k) != want {
			t.Errorf("lxc create %s: got %q, want %q", k, f.Get(k), want)
		}
	}

	// 2. Existing container: add NIC, add MP, replace MP, remove MP
	ctCur := map[string]any{
		"rootfs": "s:subvol-101-disk-0,size=8G",
		"mp0":    "s:subvol-101-disk-1,mp=/data,size=10G,backup=0",
		"net0":   "name=eth0,bridge=vmbr0,ip=dhcp",
	}
	ctEdit := Request{
		Action:    "config",
		Kind:      "lxc",
		ExtraNICs: []NetCard{{Bridge: "vmbr1", IP: "10.2.0.5/24", Gateway: "10.2.0.1"}},
		More: More{
			MPs:    []MP{{Storage: "s", SizeGB: 20, Path: "/logs", NoBackup: true}, {Storage: "fast", SizeGB: 50, Path: "/data", Slot: "mp0"}},
			Remove: []string{"net0"},
		},
	}
	if err := ctEdit.Validate(); err != nil {
		t.Fatal(err)
	}
	ef, err := ctEdit.editForm("lxc", ctCur)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"net1":   "name=eth1,bridge=vmbr1,ip=10.2.0.5/24,gw=10.2.0.1",
		"mp1":    "s:20,mp=/logs,backup=0",
		"mp0":    "fast:50,mp=/data",
		"delete": "net0",
	} {
		if ef.Get(k) != want {
			t.Errorf("lxc edit %s: got %q, want %q", k, ef.Get(k), want)
		}
	}
	if d := parseDisk("mp0", str(ctCur["mp0"])); d.Path != "/data" || !d.NoBackup || d.Size != "10G" {
		t.Errorf("parseDisk mp0: %+v", d)
	}

	// 3. Machine version + vIOMMU, backup=0 on disk, CPU hidden & hv-vendor-id
	vm := Request{
		Action: "create", Kind: "qemu", Name: "vm1", Node: "pve", Storage: "s", Cores: 2, MemoryMB: 2048, DiskGB: 32,
		Machine: "pc-q35-9.0", VIOMMU: "intel", CPUType: "host", NoBackup: true,
		ExtraDisks: []Disk{{Storage: "s", SizeGB: 100, Bus: "virtio", NoBackup: true}},
		More:       More{CPUHidden: &on, HVVendorID: "proxmox"},
	}
	if err := vm.Validate(); err != nil {
		t.Fatal(err)
	}
	vf := vm.createForm(102)
	for k, want := range map[string]string{
		"machine": "pc-q35-9.0,viommu=intel",
		"cpu":     "host,hidden=1,hv-vendor-id=proxmox",
		"scsi0":   "s:32,backup=0",
		"virtio0": "s:100,backup=0",
	} {
		if vf.Get(k) != want {
			t.Errorf("vm create %s: got %q, want %q", k, vf.Get(k), want)
		}
	}

	// 4. Edit machine/viommu, CPU hidden/hv-vendor-id, replace disk in-place
	vmCur := map[string]any{
		"machine": "pc-q35-8.1,viommu=intel",
		"cpu":     "host,flags=+aes,hidden=1,hv-vendor-id=proxmox",
		"scsi0":   "s:vm-102-disk-0,size=32G",
	}
	vmEdit := Request{
		Action: "config", Kind: "qemu", Machine: "pc-q35-9.0",
		ExtraDisks: []Disk{{Storage: "fast", SizeGB: 64, Slot: "scsi0", NoBackup: true}},
		More:       More{CPUHidden: &off, Remove: []string{"hv_vendor_id", "viommu"}},
	}
	if err := vmEdit.Validate(); err != nil {
		t.Fatal(err)
	}
	vef, err := vmEdit.editForm("qemu", vmCur)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"machine": "pc-q35-9.0",
		"cpu":     "host,flags=+aes",
		"scsi0":   "fast:64,backup=0",
	} {
		if vef.Get(k) != want {
			t.Errorf("vm edit %s: got %q, want %q", k, vef.Get(k), want)
		}
	}
	// viommu=intel on i440fx must be rejected (both create and edit)
	if err := (&Request{Action: "create", Kind: "qemu", Name: "a", Node: "n", Storage: "s", Cores: 1, MemoryMB: 512, DiskGB: 1, Machine: "pc-i440fx-9.0", VIOMMU: "intel"}).Validate(); err == nil {
		t.Error("viommu=intel accepted on i440fx create")
	}
	if _, err := (&Request{Action: "config", VIOMMU: "intel"}).editForm("qemu", map[string]any{"machine": "pc-i440fx-9.0"}); err == nil {
		t.Error("viommu=intel accepted on i440fx edit")
	}
	// bad hv_vendor_id (>12 chars or comma) rejected
	for _, bad := range []string{"1234567890123", "abc,flags=1", "a=b"} {
		if err := (&Request{Action: "config", More: More{HVVendorID: bad}}).Validate(); err == nil {
			t.Errorf("hv_vendor_id %q accepted", bad)
		}
	}

	// 5. move_disk validation & Overview.Check
	ov := &Overview{
		Nodes: []Node{{Name: "pve", Status: "online"}},
		Storage: []Storage{
			{Name: "lvm", Node: "pve", Status: "available", Type: "lvmthin", Content: []string{"images", "rootdir"}},
			{Name: "nfs", Node: "pve", Status: "available", Type: "nfs", Shared: true, Content: []string{"images", "rootdir"}},
		},
	}
	mvVM := Request{Action: "move_disk", Kind: "qemu", VMID: 100, Name: "web", Disk: "scsi0", Storage: "nfs", DiskFormat: "qcow2", DeleteSource: true}
	if err := mvVM.Validate(); err != nil {
		t.Fatalf("mvVM validate: %v", err)
	}
	if err := ov.Check(mvVM, "pve"); err != nil {
		t.Fatalf("mvVM check: %v", err)
	}
	if !strings.Contains(mvVM.Describe("pve1"), "DELETE original") || !strings.Contains(mvVM.Describe("pve1"), "qcow2") {
		t.Errorf("mvVM describe: %s", mvVM.Describe("pve1"))
	}
	// qcow2 on lvmthin refused
	mvBadFmt := mvVM
	mvBadFmt.Storage = "lvm"
	if ov.Check(mvBadFmt, "pve") == nil {
		t.Error("move_disk qcow2 on lvmthin accepted")
	}
	// rootfs on VM refused, scsi0 on LXC refused
	mvWrongKind := Request{Action: "move_disk", Kind: "qemu", Disk: "rootfs", Storage: "lvm"}
	if ov.Check(mvWrongKind, "pve") == nil {
		t.Error("move_disk rootfs on VM accepted")
	}
	mvLXC := Request{Action: "move_disk", Kind: "lxc", Disk: "rootfs", Storage: "lvm"}
	if err := mvLXC.Validate(); err != nil || ov.Check(mvLXC, "pve") != nil {
		t.Errorf("mvLXC failed: %v %v", err, ov.Check(mvLXC, "pve"))
	}
	mvLXCBad := Request{Action: "move_disk", Kind: "lxc", Disk: "scsi0", Storage: "lvm"}
	if ov.Check(mvLXCBad, "pve") == nil {
		t.Error("move_disk scsi0 on LXC accepted")
	}
	// replacing a slot that doesn't exist must fail
	if _, err := (&Request{Action: "config", ExtraDisks: []Disk{{Storage: "s", SizeGB: 10, Slot: "scsi5"}}}).editForm("qemu", vmCur); err == nil {
		t.Error("replace missing scsi5 accepted")
	}
}
