package pve

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The options of create and config. Every value is either a fixed list, a number, an address or a pattern without "," and "=",
// so nothing typed by a person or an AI can add an option of its own to a Proxmox option string (see provision.go).
var (
	NICModels = []string{"virtio", "e1000", "e1000e", "e1000-82540em", "e1000-82544gc", "e1000-82545em", "i82551", "i82557b", "i82559er", "ne2k_isa", "ne2k_pci", "pcnet", "rtl8139", "vmxnet3"}
	OSTypes   = []string{"l26", "l24", "win11", "win10", "win8", "win7", "w2k8", "wvista", "w2k3", "wxp", "w2k", "solaris", "other"}
	// The models of Proxmox 8 (QEMU x86). One that the node's QEMU lacks is refused by Proxmox itself, with its own message.
	CPUTypes = []string{
		"x86-64-v2-AES", "x86-64-v2", "x86-64-v3", "x86-64-v4", "host", "max", "kvm64", "kvm32", "qemu64", "qemu32",
		"Nehalem", "Westmere", "SandyBridge", "IvyBridge", "Haswell", "Broadwell", "Skylake-Client", "Skylake-Server",
		"Cascadelake-Server", "Cooperlake", "Icelake-Client", "Icelake-Server", "SapphireRapids", "GraniteRapids",
		"EPYC", "EPYC-IBPB", "EPYC-Rome", "EPYC-Milan", "Opteron_G1", "Opteron_G2", "Opteron_G3", "Opteron_G4", "Opteron_G5", "phenom",
		"Conroe", "Penryn", "core2duo", "coreduo", "athlon", "pentium", "pentium2", "pentium3", "486",
	}
	CPUFlags  = []string{"aes", "md-clear", "pcid", "spec-ctrl", "ssbd", "ibpb", "virt-ssbd", "amd-ssbd", "amd-no-ssb", "pdpe1gb", "hv-tlbflush", "hv-evmcs"}
	DiskBuses = []string{"scsi", "virtio", "sata", "ide"}
	VIOMMUs   = []string{"intel", "virtio"}

	reTags    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]{0,31}(;[A-Za-z0-9_][A-Za-z0-9_.+-]{0,31}){0,15}$`)
	reNet     = regexp.MustCompile(`^net([0-9]|[12][0-9]|3[01])$`)
	reMachine = regexp.MustCompile(`^(pc|q35|pc-(i440fx|q35)-[0-9]+(\.[0-9]+){1,2}(\+pve[0-9]+)?)$`)
)

func isQ35(m string) bool { return m == "q35" || strings.HasPrefix(m, "pc-q35-") }

// What an option applies to: the kind of guest and the action. Used by checkOptions to refuse an option that would be ignored,
// so the request an approver reads never shows a setting that does not happen.
const (
	fQ      = 1 << iota // VM
	fL                  // container
	fCreate             // when creating
	fEdit               // when editing (config)
	fMove               // when moving a disk (move_disk)
	fK      = fQ | fL
)

type opt struct {
	name string
	set  bool
	f    int
}

func (r *Request) opts() []opt {
	return append([]opt{
		{"bridge", r.Bridge != "", fK | fCreate | fEdit},
		{"vlan", r.VLAN != nil, fK | fCreate | fEdit},
		{"firewall", r.Firewall != nil, fK | fCreate | fEdit},
		{"net", r.Net != "", fK | fEdit},
		{"nic_model", r.NICModel != "", fQ | fCreate | fEdit},
		{"ip", r.IP != "", fK | fCreate}, // a VM only with cloud-init, see validateMore
		{"gateway", r.Gateway != "", fK | fCreate},
		{"machine", r.Machine != "", fQ | fCreate | fEdit},
		{"viommu", r.VIOMMU != "", fQ | fCreate | fEdit},
		{"bios", r.BIOS != "", fQ | fCreate},
		{"tpm", r.TPM, fQ | fCreate},
		{"disk_bus", r.DiskBus != "", fQ | fCreate},
		{"discard", r.Discard, fQ | fCreate},
		{"cpu_type", r.CPUType != "", fQ | fCreate | fEdit},
		{"sockets", r.Sockets != 0, fQ | fCreate | fEdit},
		{"agent", r.Agent != nil, fQ | fCreate | fEdit},
		{"swap_mb", r.SwapMB != nil, fL | fCreate | fEdit},
		{"nesting", r.Nesting, fL | fCreate},
		{"onboot", r.OnBoot != nil, fK | fCreate | fEdit},
		{"start", r.Start, fK | fCreate},
		{"tags", r.Tags != "", fK | fCreate | fEdit},
		{"description", r.Description != "", fK | fCreate | fEdit},
		{"pool", r.Pool != "", fK | fCreate},
		{"vga", r.VGA != "", fQ | fCreate | fEdit},
		{"scsi_controller", r.SCSIController != "", fQ | fCreate},
		{"disk_format", r.DiskFormat != "", fQ | fCreate | fMove},
		{"disk_cache", r.DiskCache != "", fQ | fCreate},
		{"iothread", r.IOThread, fQ | fCreate},
		{"ssd", r.SSD, fQ | fCreate},
		{"mbps_rd", r.MbpsRd != 0, fQ | fCreate},
		{"mbps_wr", r.MbpsWr != 0, fQ | fCreate},
		{"async_io", r.AsyncIO != "", fQ | fCreate},
		{"no_backup", r.NoBackup, fQ | fCreate},
		{"extra_disks", len(r.ExtraDisks) > 0, fQ | fCreate | fEdit}, // when editing: disks to add or replace
		{"no_net", r.NoNet, fK | fCreate},
		{"mac", r.MAC != "", fK | fCreate},
		{"rate", r.Rate != 0, fK | fCreate},
		{"mtu", r.MTU != 0, fK | fCreate},
		{"extra_nics", len(r.ExtraNICs) > 0, fK | fCreate | fEdit}, // when editing: cards to add
		{"disk", r.Disk != "", fK | fMove},
		{"delete_source", r.DeleteSource, fK | fMove},
		{"cpu_limit", r.CPULimit != nil, fK | fCreate | fEdit},
		{"cpu_units", r.CPUUnits != 0, fK | fCreate | fEdit},
		{"numa", r.NUMA != nil, fQ | fCreate | fEdit},
		{"balloon_mb", r.BalloonMB != nil, fQ | fCreate | fEdit},
	}, r.More.opts()...)
}

// checkOptions refuses an option that does not apply to this kind of guest or action. kind is empty when it is not known yet.
func (r *Request) checkOptions(kind string) error {
	for _, o := range r.opts() {
		switch {
		case !o.set:
		case r.Action != "create" && r.Action != "config" && r.Action != "move_disk":
			return fmt.Errorf("%s only applies to create, config or move_disk", o.name)
		case kind == "qemu" && o.f&fQ == 0, kind == "lxc" && o.f&fL == 0:
			return fmt.Errorf("%s does not apply to %s", o.name, map[string]string{"qemu": "a VM", "lxc": "a container"}[kind])
		case r.Action == "create" && o.f&fCreate == 0, r.Action == "config" && o.f&fEdit == 0, r.Action == "move_disk" && o.f&fMove == 0:
			return fmt.Errorf("%s cannot be set when %s", o.name, map[string]string{"create": "creating", "config": "editing", "move_disk": "moving a disk"}[r.Action])
		}
	}
	return nil
}

// changesOptions says whether an edit asks for anything beyond cores, memory and name.
func (r *Request) changesOptions() bool {
	return slices.ContainsFunc(r.opts(), func(o opt) bool { return o.set })
}

// validateOptions checks the value of each option that is set and fills the defaults of a new guest.
func (r *Request) validateOptions() error {
	bad := func(what string) error { return fmt.Errorf("invalid %s", what) }
	in := func(v string, list ...string) bool { return v == "" || slices.Contains(list, v) }
	create := r.Action == "create"
	switch {
	case !in(r.NICModel, NICModels...):
		return bad("nic_model (" + strings.Join(NICModels, ", ") + ")")
	case r.VLAN != nil && (*r.VLAN < 0 || *r.VLAN > 4094):
		return bad("vlan (0-4094)")
	case r.Net != "" && !reNet.MatchString(r.Net):
		return bad("net (net0 to net31)")
	case r.Machine != "" && !reMachine.MatchString(r.Machine):
		return bad("machine (pc, q35, or a version such as pc-q35-9.0)")
	case !in(r.VIOMMU, VIOMMUs...):
		return bad("viommu (" + strings.Join(VIOMMUs, ", ") + ")")
	case r.VIOMMU == "intel" && create && !isQ35(r.Machine):
		return bad("viommu (intel requires a q35 machine)")
	case !in(r.BIOS, "seabios", "ovmf"):
		return bad("bios (seabios or ovmf)")
	case !in(r.CPUType, CPUTypes...):
		return bad("cpu_type (" + strings.Join(CPUTypes, ", ") + ")")
	case r.Sockets < 0 || r.Sockets > 16:
		return bad("sockets (1-16)")
	case !in(r.DiskBus, DiskBuses...):
		return bad("disk_bus (" + strings.Join(DiskBuses, ", ") + ")")
	case r.SwapMB != nil && (*r.SwapMB < 0 || *r.SwapMB > 4<<20):
		return bad("swap_mb (0-4194304)")
	case len(r.Description) > 1000 || strings.ContainsAny(r.Description, "\x00\r"):
		return bad("description (up to 1000 characters)")
	case !in(r.VGA, VGATypes...):
		return bad("vga (" + strings.Join(VGATypes, ", ") + ")")
	case r.CPULimit != nil && (*r.CPULimit < 0 || *r.CPULimit > 128):
		return bad("cpu_limit (0-128, 0 = no limit)")
	case r.CPUUnits < 0 || r.CPUUnits > 10000:
		return bad("cpu_units (1-10000)")
	case r.BalloonMB != nil && (*r.BalloonMB < 0 || *r.BalloonMB > 4<<20 || (r.MemoryMB > 0 && *r.BalloonMB > r.MemoryMB)):
		return bad("balloon_mb (0 to disable, or at most the memory)")
	}
	if r.Tags != "" {
		r.Tags = strings.ReplaceAll(strings.ReplaceAll(r.Tags, " ", ""), ",", ";") // "a, b" is how a person types them
		if !reTags.MatchString(r.Tags) {
			return bad("tags (letters, digits, _ . + - ; up to 16)")
		}
	}
	// shortcut: IPv4 only for a static container address; add ip6 when someone needs it
	if r.IP != "" && r.IP != "dhcp" {
		if p, err := netip.ParsePrefix(r.IP); err != nil || !p.Addr().Is4() {
			return bad("ip (dhcp or an IPv4 address with prefix, such as 10.0.0.5/24)")
		}
	}
	if r.Gateway != "" {
		if a, err := netip.ParseAddr(r.Gateway); err != nil || !a.Is4() || r.IP == "" || r.IP == "dhcp" {
			return bad("gateway (an IPv4 address, with a static ip)")
		}
	}
	if create && r.Kind == "qemu" {
		if r.NICModel == "" && !r.NoNet {
			r.NICModel = "virtio"
		}
		if r.DiskBus == "" {
			r.DiskBus = "scsi"
		}
		if r.SCSIController == "" {
			r.SCSIController = "virtio-scsi-single"
		}
	}
	if create && (r.Kind == "lxc" || r.CloudInit) && r.IP == "" && !r.NoNet {
		r.IP = "dhcp"
	}
	if err := r.validateMore(); err != nil {
		return err
	}
	return r.validateHardware()
}

func yes(p *bool) bool { return p != nil && *p }

func num(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func flag(b bool) string { return map[bool]string{true: "1", false: "0"}[b] }

// tagFirewall is the end of a network card string: ",tag=10,firewall=1" for what is set.
func (r *Request) tagFirewall() string {
	return NetCard{VLAN: r.VLAN, Firewall: yes(r.Firewall)}.tail()
}

// setCommon puts the options shared by create and config in a Proxmox form; what is not set is not sent.
func (r *Request) setCommon(f url.Values) {
	if r.Sockets > 0 {
		f.Set("sockets", strconv.Itoa(r.Sockets))
	}
	if cpu := r.cpuValue(""); cpu != "" && r.Action == "create" { // an edit merges it with the guest's own, see editForm
		f.Set("cpu", cpu)
	}
	if r.Agent != nil {
		f.Set("agent", flag(*r.Agent))
	}
	if r.SwapMB != nil {
		f.Set("swap", strconv.Itoa(*r.SwapMB))
	}
	if r.OnBoot != nil {
		f.Set("onboot", flag(*r.OnBoot))
	}
	if r.Tags != "" {
		f.Set("tags", r.Tags)
	}
	if r.Description != "" {
		f.Set("description", r.Description)
	}
	if r.VGA != "" {
		f.Set("vga", r.VGA)
	}
	if r.CPULimit != nil {
		f.Set("cpulimit", strconv.Itoa(*r.CPULimit))
	}
	if r.CPUUnits > 0 {
		f.Set("cpuunits", strconv.Itoa(r.CPUUnits))
	}
	if r.NUMA != nil {
		f.Set("numa", flag(*r.NUMA))
	}
	if r.BalloonMB != nil {
		f.Set("balloon", strconv.Itoa(*r.BalloonMB))
	}
	r.setMore(f)
}

// editNIC changes some settings of a card as Proxmox returned it ("virtio=BC:24:11:AA:BB:CC,bridge=vmbr0,tag=10"),
// and keeps everything else, the MAC address included: setting net0 from scratch would give the guest a new MAC.
func (r *Request) editNIC(cur string) string {
	var out []string
	for i, p := range strings.Split(cur, ",") {
		k, v, _ := strings.Cut(p, "=")
		switch {
		case i == 0 && r.Kind == "qemu" && r.NICModel != "":
			out = append(out, r.NICModel+"="+v)
		case k == "bridge" && r.Bridge != "":
			out = append(out, "bridge="+r.Bridge)
		case k == "tag" && r.VLAN != nil, k == "firewall" && r.Firewall != nil:
		default:
			out = append(out, p)
		}
	}
	return strings.Join(out, ",") + r.tagFirewall()
}

// extras says, for the approver, every option that is set, in the same words as the form.
func (r Request) extras() string {
	var x []string
	add := func(ok bool, format string, a ...any) {
		if ok {
			x = append(x, fmt.Sprintf(format, a...))
		}
	}
	onoff := func(p *bool) string { return map[bool]string{true: "on", false: "off"}[yes(p)] }
	add(r.Net != "", "card %s", r.Net)
	add(r.Bridge != "", "bridge %s", r.Bridge)
	add(r.NICModel != "", "%s card", r.NICModel)
	add(r.VLAN != nil, "VLAN %d", num(r.VLAN))
	add(r.Firewall != nil, "firewall %s", onoff(r.Firewall))
	add(r.IP != "", "ip %s", r.IP)
	add(r.Gateway != "", "gateway %s", r.Gateway)
	add(r.Machine != "", "machine %s", r.Machine)
	add(r.VIOMMU != "", "vIOMMU %s", r.VIOMMU)
	add(r.BIOS != "", "bios %s", r.BIOS)
	add(r.TPM, "TPM")
	add(r.DiskBus != "", "%s disk", r.DiskBus)
	add(r.Discard, "discard")
	add(r.CPUType != "", "cpu %s", r.CPUType)
	add(r.Sockets > 0, "%d sockets", r.Sockets)
	add(r.Agent != nil, "guest agent %s", onoff(r.Agent))
	add(r.SwapMB != nil, "swap %d MB", num(r.SwapMB))
	add(r.Nesting, "nesting")
	add(r.OnBoot != nil, "start at boot %s", onoff(r.OnBoot))
	add(r.Start, "start after creation")
	add(r.Tags != "", "tags %s", r.Tags)
	add(r.Description != "", "description")
	add(r.Pool != "", "pool %s", r.Pool)
	add(r.VGA != "", "graphics %s", r.VGA)
	add(r.SCSIController != "" && r.SCSIController != "virtio-scsi-single", "%s controller", r.SCSIController)
	add(r.DiskFormat != "", "%s format", r.DiskFormat)
	add(r.DiskCache != "", "cache %s", r.DiskCache)
	add(r.IOThread, "IO thread")
	add(r.SSD, "SSD")
	add(r.MbpsRd > 0 || r.MbpsWr > 0, "disk limit %d/%d MB/s read/write", r.MbpsRd, r.MbpsWr)
	add(r.AsyncIO != "", "async IO %s", r.AsyncIO)
	add(r.NoBackup, "exclude first disk from backups")
	for i, d := range r.addedDisks() { // the approver sees every disk, not just how many
		if d.Slot != "" {
			add(true, "REPLACE %s: %s", d.Slot, d.value())
		} else {
			add(true, "%s: %s %s", r.slotWord("disk", i), d.Bus, d.value())
		}
	}
	add(r.NoNet, "no network card")
	add(r.MAC != "", "MAC %s", r.MAC)
	add(r.Rate > 0, "rate %d MB/s", r.Rate)
	add(r.MTU > 0, "MTU %d", r.MTU)
	for i, c := range r.addedCards() {
		if r.Kind == "lxc" {
			add(true, "%s: %s", r.slotWord("card", i), c.lxc(""))
		} else {
			add(true, "%s: %s", r.slotWord("card", i), c.qemu())
		}
	}
	add(r.CPULimit != nil, "CPU limit %d", num(r.CPULimit))
	add(r.CPUUnits > 0, "CPU units %d", r.CPUUnits)
	add(r.NUMA != nil, "NUMA %s", onoff(r.NUMA))
	add(r.BalloonMB != nil, "minimum memory %d MB", num(r.BalloonMB))
	r.More.extras(add)
	return strings.Join(x, ", ")
}

var errNoCard = errors.New("the guest has no such network card")

// addedDisks and addedCards are the devices after the first: the others of a new VM, or the ones an edit adds.
func (r *Request) addedDisks() []Disk {
	if r.Action == "config" {
		return r.ExtraDisks
	}
	return r.disks()[1:]
}

func (r *Request) addedCards() []NetCard {
	if r.Action == "config" {
		return r.ExtraNICs
	}
	return r.cards()[1:]
}

// slotWord names the i-th added device for the approver: "disk 2" on a new VM, "add disk" on an edit.
func (r *Request) slotWord(what string, i int) string {
	if r.Action == "config" {
		return "add " + what
	}
	return fmt.Sprintf("%s %d", what, i+2)
}
