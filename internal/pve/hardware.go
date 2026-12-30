package pve

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Disks and network cards of a new guest. The first disk and the first card are the flat fields of Request (disk_gb, bridge...),
// the others are ExtraDisks and ExtraNICs: a client that only knows one disk and one card keeps working.
// Like everything in options.go, every value is a fixed list, a number or a pattern without "," and "=".
var (
	SCSIControllers = []string{"virtio-scsi-single", "virtio-scsi-pci", "lsi", "lsi53c810", "megasas", "pvscsi"}
	DiskFormats     = []string{"raw", "qcow2", "vmdk"}
	DiskCaches      = []string{"none", "writethrough", "writeback", "directsync", "unsafe"}
	DiskAsyncIOs    = []string{"io_uring", "native", "threads"}
	VGATypes        = []string{"std", "cirrus", "vmware", "qxl", "qxl2", "qxl3", "qxl4", "virtio", "virtio-gl", "serial0", "serial1", "serial2", "serial3", "none"}
	fileStorages    = []string{"dir", "nfs", "cifs", "glusterfs", "cephfs"} // the only ones that let you choose a disk format

	reMAC  = regexp.MustCompile(`^[0-9A-Fa-f][02468ACEace](:[0-9A-Fa-f]{2}){5}$`) // unicast: Proxmox refuses a multicast address
	rePool = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

const (
	maxExtraDisks = 24
	maxExtraNICs  = 8
	maxAdded      = 8 // disks or cards one edit may add
)

// busLimit is how many disks of each bus a VM can have. On ide the install media (ide2) and the cloud-init drive (ide0) count too, see reservedIDE.
var busLimit = map[string]int{"scsi": 31, "virtio": 16, "sata": 6, "ide": 4}

// Disk is one VM disk. On config, Slot names an existing disk to replace (Proxmox keeps the old one as unused).
type Disk struct {
	Storage  string `json:"storage,omitempty"` // default: the storage of the first disk
	SizeGB   int    `json:"size_gb"`
	Bus      string `json:"bus,omitempty"`    // scsi (default), virtio, sata or ide
	Format   string `json:"format,omitempty"` // raw, qcow2 or vmdk; only on file based storage (directory, NFS...)
	Cache    string `json:"cache,omitempty"`
	IOThread bool   `json:"iothread,omitempty"` // scsi (with the VirtIO SCSI single controller) and virtio
	Discard  bool   `json:"discard,omitempty"`
	SSD      bool   `json:"ssd,omitempty"` // scsi, sata and ide
	MbpsRd   int    `json:"mbps_rd,omitempty"`
	MbpsWr   int    `json:"mbps_wr,omitempty"`
	AsyncIO  string `json:"async_io,omitempty"`  // io_uring, native or threads
	NoBackup bool   `json:"no_backup,omitempty"` // exclude from Proxmox backups (backup=0)
	Slot     string `json:"slot,omitempty"`      // config only: replace an existing slot such as scsi0
}

// NetCard is one network card of a guest.
type NetCard struct {
	Bridge   string `json:"bridge,omitempty"` // default: the bridge of the first card
	Model    string `json:"nic_model,omitempty"`
	VLAN     *int   `json:"vlan,omitempty"`
	Firewall bool   `json:"firewall,omitempty"`
	MAC      string `json:"mac,omitempty"`     // empty: Proxmox picks one
	Rate     int    `json:"rate,omitempty"`    // MB/s, 0 = no limit
	MTU      int    `json:"mtu,omitempty"`     // VirtIO only on VMs; 1 = the bridge's
	IP       string `json:"ip,omitempty"`      // container only: dhcp (default) or IPv4/prefix
	Gateway  string `json:"gateway,omitempty"` // container only: IPv4 gateway, with static ip
}

func (r *Request) firstDisk() Disk {
	return Disk{r.Storage, r.DiskGB, r.DiskBus, r.DiskFormat, r.DiskCache, r.IOThread, r.Discard, r.SSD, r.MbpsRd, r.MbpsWr, r.AsyncIO, r.NoBackup, ""}
}

func (r *Request) firstCard() NetCard {
	c := NetCard{Bridge: r.Bridge, Model: r.NICModel, VLAN: r.VLAN, Firewall: yes(r.Firewall), MAC: r.MAC, Rate: r.Rate, MTU: r.MTU}
	if r.Kind == "lxc" {
		c.IP, c.Gateway = r.IP, r.Gateway
	}
	return c
}

// disks lists every disk of the VM, first one first, with the defaults of the others filled in.
func (r *Request) disks() []Disk {
	out := []Disk{r.firstDisk()}
	for _, d := range r.ExtraDisks {
		d.Storage, d.Bus = cmpOr(d.Storage, r.Storage), cmpOr(d.Bus, r.DiskBus)
		out = append(out, d)
	}
	return out
}

func (r *Request) cards() []NetCard {
	out := []NetCard{r.firstCard()}
	for _, c := range r.ExtraNICs {
		c.Bridge = cmpOr(c.Bridge, r.Bridge)
		if r.Kind == "qemu" {
			c.Model = cmpOr(c.Model, r.NICModel)
		} else {
			c.IP = cmpOr(c.IP, "dhcp")
		}
		out = append(out, c)
	}
	return out
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// value is the disk as Proxmox wants it: "local-lvm:32,cache=writeback,iothread=1".
func (d Disk) value() string {
	s := fmt.Sprintf("%s:%d", d.Storage, d.SizeGB)
	for _, o := range []struct {
		k, v string
		on   bool
	}{
		{"format", d.Format, d.Format != ""}, {"cache", d.Cache, d.Cache != ""}, {"discard", "on", d.Discard},
		{"iothread", "1", d.IOThread}, {"ssd", "1", d.SSD},
		{"mbps_rd", strconv.Itoa(d.MbpsRd), d.MbpsRd > 0}, {"mbps_wr", strconv.Itoa(d.MbpsWr), d.MbpsWr > 0},
		{"aio", d.AsyncIO, d.AsyncIO != ""}, {"backup", "0", d.NoBackup},
	} {
		if o.on {
			s += "," + o.k + "=" + o.v
		}
	}
	return s
}

// tail is the end of a card string: tag, firewall, rate and MTU, for what is set.
func (c NetCard) tail() string {
	s := ""
	if c.VLAN != nil && *c.VLAN > 0 {
		s += ",tag=" + strconv.Itoa(*c.VLAN)
	}
	if c.Firewall {
		s += ",firewall=1"
	}
	if c.Rate > 0 {
		s += ",rate=" + strconv.Itoa(c.Rate)
	}
	if c.MTU > 0 {
		s += ",mtu=" + strconv.Itoa(c.MTU)
	}
	return s
}

// qemu is a VM card: "virtio=BC:24:11:00:00:01,bridge=vmbr0,firewall=1" (the MAC is optional).
func (c NetCard) qemu() string {
	m := cmpOr(c.Model, "virtio")
	if c.MAC != "" {
		m += "=" + c.MAC
	}
	return m + ",bridge=" + c.Bridge + c.tail()
}

// lxc is a container card: "name=eth0,bridge=vmbr0,ip=dhcp". name may be empty when describing the card for an approver.
func (c NetCard) lxc(name string) string {
	var p []string
	if name != "" {
		p = append(p, "name="+name)
	}
	p = append(p, "bridge="+c.Bridge)
	if c.MAC != "" {
		p = append(p, "hwaddr="+c.MAC)
	}
	p = append(p, "ip="+cmpOr(c.IP, "dhcp"))
	if c.Gateway != "" {
		p = append(p, "gw="+c.Gateway)
	}
	return strings.Join(p, ",") + c.tail()
}

func (c NetCard) validate(kind string) error {
	switch {
	case !reBridge.MatchString(c.Bridge):
		return errors.New("invalid bridge")
	case c.Model != "" && !slices.Contains(NICModels, c.Model):
		return errors.New("invalid nic_model (" + strings.Join(NICModels, ", ") + ")")
	case kind == "lxc" && c.Model != "":
		return errors.New("nic_model does not apply to a container")
	case kind == "qemu" && (c.IP != "" || c.Gateway != ""):
		return errors.New("ip and gateway on a network card only apply to containers")
	case c.VLAN != nil && (*c.VLAN < 0 || *c.VLAN > 4094):
		return errors.New("invalid vlan (0-4094)")
	case c.MAC != "" && !reMAC.MatchString(c.MAC):
		return errors.New("invalid mac (six pairs of hex digits with colons, the first one even: BC:24:11:00:00:01)")
	case c.Rate < 0 || c.Rate > 100000:
		return errors.New("invalid rate (MB/s, 0-100000)")
	case c.MTU != 0 && c.MTU != 1 && (c.MTU < 576 || c.MTU > 65520), c.MTU != 0 && kind == "qemu" && cmpOr(c.Model, "virtio") != "virtio":
		return errors.New("invalid mtu (VirtIO cards only: 1 for the bridge's, or 576-65520)")
	}
	if c.IP != "" && c.IP != "dhcp" {
		if p, err := netip.ParsePrefix(c.IP); err != nil || !p.Addr().Is4() {
			return errors.New("invalid ip (dhcp or an IPv4 address with prefix, such as 10.0.0.5/24)")
		}
	}
	if c.Gateway != "" {
		if a, err := netip.ParseAddr(c.Gateway); err != nil || !a.Is4() || c.IP == "" || c.IP == "dhcp" {
			return errors.New("invalid gateway (an IPv4 address, with a static ip)")
		}
	}
	return nil
}

// validate checks one disk. controller is the VM's SCSI controller, empty when it is not known (an edit).
func (d Disk) validate(controller string) error {
	switch {
	case !reStorage.MatchString(d.Storage):
		return errors.New("invalid storage")
	case d.SizeGB < 1 || d.SizeGB > 65536:
		return errors.New("invalid size (1-65536 GB)")
	case busLimit[d.Bus] == 0:
		return errors.New("invalid bus (" + strings.Join(DiskBuses, ", ") + ")")
	case d.Format != "" && !slices.Contains(DiskFormats, d.Format):
		return fmt.Errorf("invalid format (%s)", strings.Join(DiskFormats, ", "))
	case d.Cache != "" && !slices.Contains(DiskCaches, d.Cache):
		return fmt.Errorf("invalid cache (%s)", strings.Join(DiskCaches, ", "))
	case d.AsyncIO != "" && !slices.Contains(DiskAsyncIOs, d.AsyncIO):
		return fmt.Errorf("invalid async_io (%s)", strings.Join(DiskAsyncIOs, ", "))
	case d.IOThread && (d.Bus == "sata" || d.Bus == "ide"), d.SSD && d.Bus == "virtio":
		return errors.New("iothread needs a scsi or virtio disk, ssd a scsi, sata or ide one")
	case d.IOThread && d.Bus == "scsi" && controller != "" && controller != "virtio-scsi-single":
		return errors.New("iothread on a scsi disk needs the virtio-scsi-single controller")
	case d.MbpsRd < 0 || d.MbpsWr < 0 || d.MbpsRd > 1000000 || d.MbpsWr > 1000000:
		return errors.New("invalid speed limit (MB/s)")
	}
	return nil
}

// reservedIDE is how many of the four ide slots a new VM keeps for the install media (ide2) and the cloud-init drive (ide0).
func (r *Request) reservedIDE() (n int) {
	if r.Image != "" {
		n++
	}
	if r.CloudInit {
		n++
	}
	return n
}

// validateAdded checks the disks and cards an edit adds (or replaces) and what it removes. The free slot is found when it runs (edit.go).
func (r *Request) validateAdded() error {
	if len(r.ExtraDisks) > maxAdded || len(r.ExtraNICs) > maxAdded {
		return errors.New("too many disks or network cards in one change")
	}
	slots := map[string]bool{}
	for i := range r.ExtraDisks {
		d := &r.ExtraDisks[i]
		if d.Slot != "" {
			bus, ok := diskSlotBus(d.Slot)
			if !ok {
				return fmt.Errorf("disk %d: invalid slot %q (scsi, virtio, sata or ide within its bus limit)", i+1, d.Slot)
			}
			if d.Bus != "" && d.Bus != bus {
				return fmt.Errorf("disk %d: slot %s does not match bus %s", i+1, d.Slot, d.Bus)
			}
			if slots[d.Slot] {
				return fmt.Errorf("disk %d: slot %s listed twice", i+1, d.Slot)
			}
			slots[d.Slot], d.Bus = true, bus
		}
		d.Bus = cmpOr(d.Bus, "scsi")
		if err := d.validate(""); err != nil {
			return fmt.Errorf("new disk %d: %w", i+1, err)
		}
	}
	for i := range r.ExtraNICs {
		c := &r.ExtraNICs[i]
		if err := c.validate(r.Kind); err != nil {
			return fmt.Errorf("new network card %d: %w", i+1, err)
		}
	}
	return r.validateRemove()
}

// diskSlotBus splits a disk slot like "scsi0" and checks its index fits busLimit.
func diskSlotBus(slot string) (string, bool) {
	m := reDiskSlot.FindStringSubmatch(slot)
	if m == nil {
		return "", false
	}
	n, err := strconv.Atoi(m[2])
	return m[1], err == nil && n >= 0 && n < busLimit[m[1]]
}

// validateHardware checks the disks, the cards, the pool and the controller of a new guest. Call it after the defaults are filled.
func (r *Request) validateHardware() error {
	if r.Action == "config" {
		return r.validateAdded()
	}
	if r.Action != "create" {
		return nil
	}
	if r.NoNet && (r.firstCard() != NetCard{} || len(r.ExtraNICs) > 0 || r.IP != "" || r.Gateway != "") {
		return errors.New("no_net cannot go with network options")
	}
	if r.Pool != "" && !rePool.MatchString(r.Pool) {
		return errors.New("invalid pool")
	}
	if len(r.ExtraDisks) > maxExtraDisks || len(r.ExtraNICs) > maxExtraNICs {
		return errors.New("too many disks or network cards")
	}
	if !r.NoNet {
		for i, c := range r.cards() {
			if err := c.validate(r.Kind); err != nil {
				return fmt.Errorf("network card %d: %w", i+1, err)
			}
		}
	}
	if r.Kind != "qemu" {
		return nil
	}
	if !slices.Contains(SCSIControllers, r.SCSIController) {
		return errors.New("invalid scsi_controller (" + strings.Join(SCSIControllers, ", ") + ")")
	}
	count := map[string]int{}
	for i, d := range r.disks() {
		if d.Slot != "" {
			return fmt.Errorf("disk %d: slot can only be set when editing", i+1)
		}
		if err := d.validate(r.SCSIController); err != nil {
			return fmt.Errorf("disk %d: %w", i+1, err)
		}
		limit := busLimit[d.Bus]
		if d.Bus == "ide" {
			limit -= r.reservedIDE()
		}
		if count[d.Bus]++; count[d.Bus] > limit {
			return fmt.Errorf("a VM cannot have more than %d %s disks here", limit, d.Bus)
		}
	}
	return nil
}

// usable says whether a storage is available on the node and holds this kind of content.
func (o *Overview) usable(name, content, node string) bool {
	return slices.ContainsFunc(o.Storage, func(s Storage) bool {
		return s.Name == name && s.Status == "available" && slices.Contains(s.Content, content) && (s.Shared || s.Node == node)
	})
}

// checkHardware compares with the cluster: the pool exists, every storage can hold disks/volumes, and a disk format is only chosen on
// file based storage. node is where the guest is (edit/move_disk) or will be (create).
func (o *Overview) checkHardware(r Request, node string) error {
	fileOK := func(storage string) bool {
		return slices.ContainsFunc(o.Storage, func(s Storage) bool {
			return s.Name == storage && slices.Contains(fileStorages, s.Type) && (s.Shared || s.Node == node)
		})
	}
	if r.Action == "move_disk" {
		if r.Kind == "qemu" {
			if _, ok := diskSlotBus(r.Disk); !ok && r.Disk != "efidisk0" && r.Disk != "tpmstate0" {
				return fmt.Errorf("invalid disk %q for a VM", r.Disk)
			}
			if !o.usable(r.Storage, "images", node) {
				return fmt.Errorf("storage %q cannot hold disks on node %s", r.Storage, node)
			}
			if r.DiskFormat != "" && !fileOK(r.Storage) {
				return fmt.Errorf("the format can only be chosen on directory, NFS or CIFS storage (%s is not)", r.Storage)
			}
			return nil
		}
		if r.Disk != "rootfs" && !reMP.MatchString(r.Disk) {
			return fmt.Errorf("invalid volume %q for a container (rootfs or mp0..mp255)", r.Disk)
		}
		if !o.usable(r.Storage, "rootdir", node) {
			return fmt.Errorf("storage %q cannot hold container volumes on node %s", r.Storage, node)
		}
		return nil
	}
	if r.Action != "create" && r.Action != "config" {
		return nil
	}
	if r.Pool != "" && !slices.Contains(o.Pools, r.Pool) {
		return fmt.Errorf("pool %q does not exist", r.Pool)
	}
	if r.Action == "config" {
		for i, c := range r.ExtraNICs {
			if err := c.validate(r.Kind); err != nil {
				return fmt.Errorf("new network card %d: %w", i+1, err)
			}
		}
	}
	if r.Kind != "qemu" {
		for i, p := range r.MPs {
			if !o.usable(p.Storage, "rootdir", node) {
				return fmt.Errorf("mount point %d: storage %q cannot hold container volumes on node %s", i+1, p.Storage, node)
			}
		}
		return nil
	}
	disks := r.ExtraDisks // an edit: the disks to add or replace
	if r.Action == "create" {
		disks = r.disks()
	}
	for i, d := range disks {
		if !o.usable(d.Storage, "images", node) {
			return fmt.Errorf("disk %d: storage %q cannot hold disks on node %s", i+1, d.Storage, node)
		}
		if d.Format != "" && !fileOK(d.Storage) {
			return fmt.Errorf("disk %d: the format can only be chosen on directory, NFS or CIFS storage (%s is not)", i+1, d.Storage)
		}
	}
	for _, s := range []string{r.EFIStorage, r.TPMStorage} {
		if s != "" && !o.usable(s, "images", node) {
			return fmt.Errorf("storage %q cannot hold disks on node %s", s, node)
		}
	}
	return nil
}

// createForm is everything a create sends to Proxmox, vmid included.
func (r Request) createForm(id int) url.Values {
	f := url.Values{}
	f.Set("vmid", strconv.Itoa(id))
	f.Set("cores", strconv.Itoa(r.Cores))
	f.Set("memory", strconv.Itoa(r.MemoryMB))
	r.setCommon(f)
	if r.Start {
		f.Set("start", "1")
	}
	if r.Pool != "" {
		f.Set("pool", r.Pool)
	}
	if r.Kind == "qemu" {
		r.qemuForm(f)
	} else {
		r.lxcForm(f)
	}
	r.moreCreate(f)
	return f
}

func (r Request) qemuForm(f url.Values) {
	f.Set("name", r.Name)
	f.Set("ostype", r.OSType)
	f.Set("scsihw", r.SCSIController)
	taken := func(k string) bool { // ide2 holds the install media and ide0 the cloud-init drive
		return f.Has(k) || (k == "ide2" && r.Image != "") || (k == "ide0" && r.CloudInit)
	}
	for _, d := range r.disks() {
		k, _ := freeSlot(d.Bus, taken) // validateHardware has counted them: there is always one
		f.Set(k, d.value())
	}
	if !r.NoNet {
		for i, c := range r.cards() {
			f.Set("net"+strconv.Itoa(i), c.qemu())
		}
	}
	switch r.Image {
	case "":
	case "cdrom": // the drive of the node, not an ISO
		f.Set("ide2", "cdrom,media=cdrom")
	default:
		f.Set("ide2", r.Image+",media=cdrom")
	}
	if m := r.machineValue(""); m != "" {
		f.Set("machine", m)
	}
	if r.BIOS == "ovmf" { // Windows wants Secure Boot keys enrolled, Linux usually boots without
		f.Set("bios", "ovmf")
		f.Set("efidisk0", fmt.Sprintf("%s:1,efitype=4m,pre-enrolled-keys=%s", cmpOr(r.EFIStorage, r.Storage), flag(strings.HasPrefix(r.OSType, "win"))))
	}
	if r.TPM {
		f.Set("tpmstate0", cmpOr(r.TPMStorage, r.Storage)+":1,version=v2.0")
	}
}

func (r Request) lxcForm(f url.Values) {
	f.Set("hostname", r.Name)
	f.Set("ostemplate", r.Image)
	f.Set("rootfs", Disk{Storage: r.Storage, SizeGB: r.DiskGB}.value())
	if !r.NoNet {
		for i, c := range r.cards() {
			f.Set("net"+strconv.Itoa(i), c.lxc("eth"+strconv.Itoa(i)))
		}
	}
	f.Set("unprivileged", "1")
	if r.SSHKey != "" {
		f.Set("ssh-public-keys", r.SSHKey)
	}
}

// Preview is what a create would send to Proxmox, as sorted key and value pairs, for the last step of the form.
func (r Request) Preview() [][2]string {
	f := r.createForm(r.NewID)
	if r.NewID == 0 {
		f.Set("vmid", "next free")
	}
	keys := make([]string, 0, len(f))
	for k := range f {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, len(keys))
	for i, k := range keys {
		out[i] = [2]string{k, f.Get(k)}
	}
	return out
}
