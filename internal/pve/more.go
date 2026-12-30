package pve

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// More are the less common settings of a guest. Embedded in Request, so they sit flat in the JSON like the others.
// Same rule as options.go: a value is a fixed list, a number, an address or a pattern without "," and "=".
// Not offered on purpose: host device passthrough (hostpci, usb), kvm args, hook scripts and the cloud-init password,
// because each hands the host or a secret to whoever fills the form; use the Proxmox console for those.
// Container fuse, keyctl and mount features and VM affinity are not offered either: Proxmox lets only root@pam set them.
type More struct {
	Protection *bool  `json:"protection,omitempty"`    // refuse delete and disk removal in Proxmox
	StartOrder *int   `json:"startup_order,omitempty"` // container only: on a VM Proxmox asks Sys.Modify on /
	StartUp    int    `json:"startup_up,omitempty"`    // seconds to wait after starting it
	StartDown  int    `json:"startup_down,omitempty"`  // seconds to wait when stopping it
	Nameserver string `json:"nameserver,omitempty"`    // space separated IPs: container, or VM with cloud-init
	SearchDom  string `json:"searchdomain,omitempty"`

	VCPUs     int    `json:"vcpus,omitempty"`           // VM: vCPUs plugged in at start, the rest hot-plugged later
	Hotplug   string `json:"hotplug,omitempty"`         // VM: network,disk,usb,cpu,memory,cloudinit, or 0
	Tablet    *bool  `json:"tablet,omitempty"`          // VM: USB tablet (absolute mouse)
	RNG       bool   `json:"rng,omitempty"`             // create VM: random number generator from the host
	RNGSource string `json:"rng_source,omitempty"`      // create VM: /dev/urandom (default), /dev/random or /dev/hwrng
	Watchdog  string `json:"watchdog,omitempty"`        // create VM: i6300esb or ib700, acts when the guest hangs
	WDAction  string `json:"watchdog_action,omitempty"` // create VM: reset (default), shutdown, poweroff, pause, debug or none
	CloudInit bool   `json:"cloudinit,omitempty"`       // create VM: add a cloud-init drive
	CIUser    string `json:"ci_user,omitempty"`         // VM cloud-init user

	CPUFlags   []string `json:"cpu_flags,omitempty"`    // VM: "+aes", "-md-clear"...; on edit these replace the flags, to drop them all put cpu_flags in remove
	CPUHidden  *bool    `json:"cpu_hidden,omitempty"`   // VM: hide the KVM hypervisor signature (hidden=1)
	HVVendorID string   `json:"hv_vendor_id,omitempty"` // VM: Hyper-V vendor ID (1-12 chars); clear with hv_vendor_id in remove
	EFIStorage string   `json:"efi_storage,omitempty"`  // create VM with UEFI: where the EFI disk goes, default the disk's storage
	TPMStorage string   `json:"tpm_storage,omitempty"`  // create VM with a TPM: where its state goes, default the disk's storage

	// edit: what to take away. A disk, mount point or card key (scsi1, virtio0, sata2, ide1, mp0, net1: a disk/mount point is only detached,
	// Proxmox keeps it as unused and the data stays), or a setting to clear: cpu_flags, hv_vendor_id, machine, viommu, tags, description,
	// vga, nameserver, searchdomain, hotplug, vcpus, timezone, cpu_limit, cpu_units, balloon_mb, startup.
	Remove []string `json:"remove,omitempty"`

	Timezone string `json:"timezone,omitempty"` // LXC
	TTY      *int   `json:"tty,omitempty"`      // LXC: number of consoles
	CMode    string `json:"cmode,omitempty"`    // LXC: tty, console or shell
	MPs      []MP   `json:"mount_points,omitempty"`
}

// MP is a container mount point: a new volume of its own. On config, Slot replaces an existing mount point (Proxmox keeps the old one as unused).
type MP struct {
	Storage  string `json:"storage"`
	SizeGB   int    `json:"size_gb"`
	Path     string `json:"path"`
	NoBackup bool   `json:"no_backup,omitempty"`
	Slot     string `json:"slot,omitempty"` // config only: replace an existing mp0..mp255
}

func (p MP) value() string {
	v := fmt.Sprintf("%s:%d,mp=%s", p.Storage, p.SizeGB, p.Path)
	if p.NoBackup {
		v += ",backup=0"
	}
	return v
}

var (
	hotplugs = []string{"network", "disk", "usb", "cpu", "memory", "cloudinit"}
	reDomain = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	reUser   = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	reZone   = regexp.MustCompile(`^(host|[A-Za-z0-9_+-]{1,30}(/[A-Za-z0-9_+-]{1,30}){0,2})$`)
	reMPPath = regexp.MustCompile(`^/[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+){0,8}$`)
)

func (m More) opts() []opt {
	return []opt{
		{"protection", m.Protection != nil, fK | fCreate | fEdit},
		{"startup_order", m.StartOrder != nil, fL | fCreate | fEdit},
		{"startup_up", m.StartUp != 0, fL | fCreate | fEdit},
		{"startup_down", m.StartDown != 0, fL | fCreate | fEdit},
		{"nameserver", m.Nameserver != "", fK | fCreate | fEdit},
		{"searchdomain", m.SearchDom != "", fK | fCreate | fEdit},
		{"vcpus", m.VCPUs != 0, fQ | fCreate | fEdit},
		{"hotplug", m.Hotplug != "", fQ | fCreate | fEdit},
		{"tablet", m.Tablet != nil, fQ | fCreate | fEdit},
		{"rng", m.RNG, fQ | fCreate},
		{"watchdog", m.Watchdog != "", fQ | fCreate},
		{"watchdog_action", m.WDAction != "", fQ | fCreate},
		{"rng_source", m.RNGSource != "", fQ | fCreate},
		{"cpu_flags", len(m.CPUFlags) > 0, fQ | fCreate | fEdit},
		{"cpu_hidden", m.CPUHidden != nil, fQ | fCreate | fEdit},
		{"hv_vendor_id", m.HVVendorID != "", fQ | fCreate | fEdit},
		{"efi_storage", m.EFIStorage != "", fQ | fCreate},
		{"tpm_storage", m.TPMStorage != "", fQ | fCreate},
		{"remove", len(m.Remove) > 0, fK | fEdit},
		{"cloudinit", m.CloudInit, fQ | fCreate},
		{"ci_user", m.CIUser != "", fQ | fCreate},
		{"timezone", m.Timezone != "", fL | fCreate | fEdit},
		{"tty", m.TTY != nil, fL | fCreate | fEdit},
		{"cmode", m.CMode != "", fL | fCreate | fEdit},
		{"mount_points", len(m.MPs) > 0, fL | fCreate | fEdit},
	}
}

func (r *Request) validateMore() error {
	bad := func(what string) error { return fmt.Errorf("invalid %s", what) }
	m := &r.More
	switch {
	case m.StartOrder != nil && (*m.StartOrder < 0 || *m.StartOrder > 9999):
		return bad("startup_order (0-9999)")
	case m.StartUp < 0 || m.StartUp > 3600 || m.StartDown < 0 || m.StartDown > 3600:
		return bad("startup_up and startup_down (0-3600 seconds)")
	case (m.StartUp != 0 || m.StartDown != 0) && m.StartOrder == nil && r.Action == "create": // an edit keeps the order it has
		return bad("startup_up and startup_down need startup_order")
	case m.VCPUs < 0 || m.VCPUs > 512:
		return bad("vcpus (1-512)")
	case m.Watchdog != "" && !slices.Contains([]string{"i6300esb", "ib700"}, m.Watchdog):
		return bad("watchdog (i6300esb or ib700)")
	case m.CIUser != "" && !reUser.MatchString(m.CIUser):
		return bad("ci_user (a lowercase user name)")
	case m.SearchDom != "" && !reDomain.MatchString(m.SearchDom):
		return bad("searchdomain")
	case m.Timezone != "" && !reZone.MatchString(m.Timezone):
		return bad("timezone (host or such as Europe/Rome)")
	case m.TTY != nil && (*m.TTY < 0 || *m.TTY > 6):
		return bad("tty (0-6)")
	case m.CMode != "" && !slices.Contains([]string{"tty", "console", "shell"}, m.CMode):
		return bad("cmode (tty, console or shell)")
	case len(m.MPs) > 8:
		return bad("mount_points (up to 8)")
	case m.CloudInit && r.Storage == "":
		return bad("cloudinit (it needs a storage)")
	case r.Kind == "qemu" && (m.CIUser != "" || r.SSHKey != "" || r.IP != "") && !m.CloudInit:
		return bad("cloud-init settings (turn on cloudinit)")
	}
	if m.Hotplug != "" && m.Hotplug != "0" {
		for _, h := range strings.Split(m.Hotplug, ",") {
			if !slices.Contains(hotplugs, h) {
				return bad("hotplug (" + strings.Join(hotplugs, ", ") + " or 0)")
			}
		}
	}
	if m.Nameserver != "" {
		fields := strings.Fields(m.Nameserver)
		if len(fields) > 3 || !allAddrs(fields) {
			return bad("nameserver (up to 3 IP addresses separated by spaces)")
		}
		m.Nameserver = strings.Join(fields, " ")
	}
	mpSlots := map[string]bool{}
	for i, p := range m.MPs {
		if !reStorage.MatchString(p.Storage) || p.SizeGB < 1 || p.SizeGB > 1<<20 || !reMPPath.MatchString(p.Path) || strings.Contains(p.Path, "..") {
			return fmt.Errorf("invalid mount point %d (storage, size_gb of at least 1 and an absolute path)", i+1)
		}
		if p.Slot != "" {
			if r.Action != "config" {
				return fmt.Errorf("mount point %d: slot can only be set when editing", i+1)
			}
			if !reMP.MatchString(p.Slot) || mpSlots[p.Slot] {
				return fmt.Errorf("mount point %d: invalid or duplicate slot %q (mp0..mp255)", i+1, p.Slot)
			}
			mpSlots[p.Slot] = true
		}
	}
	return r.validateDevices()
}

func allAddrs(s []string) bool {
	for _, a := range s {
		if _, err := netip.ParseAddr(a); err != nil {
			return false
		}
	}
	return true
}

// setMore puts the settings shared by create and config in a Proxmox form; what is not set is not sent.
func (r Request) setMore(f url.Values) {
	m := r.More
	if m.Protection != nil {
		f.Set("protection", flag(*m.Protection))
	}
	if m.StartOrder != nil && r.Action == "create" { // an edit merges it with the one the guest has, see edit.go
		s := "order=" + strconv.Itoa(*m.StartOrder)
		if m.StartUp > 0 {
			s += ",up=" + strconv.Itoa(m.StartUp)
		}
		if m.StartDown > 0 {
			s += ",down=" + strconv.Itoa(m.StartDown)
		}
		f.Set("startup", s)
	}
	for k, v := range map[string]string{
		"nameserver": m.Nameserver, "searchdomain": m.SearchDom, "hotplug": m.Hotplug,
		"timezone": m.Timezone, "cmode": m.CMode,
	} {
		if v != "" {
			f.Set(k, v)
		}
	}
	if m.VCPUs > 0 {
		f.Set("vcpus", strconv.Itoa(m.VCPUs))
	}
	if m.Tablet != nil {
		f.Set("tablet", flag(*m.Tablet))
	}
	if m.TTY != nil {
		f.Set("tty", strconv.Itoa(*m.TTY))
	}
}

// moreCreate is what only a new guest gets: devices, cloud-init, features and mount points.
func (r Request) moreCreate(f url.Values) {
	m := r.More
	if r.Kind == "qemu" {
		if m.RNG {
			f.Set("rng0", "source="+cmpOr(m.RNGSource, "/dev/urandom"))
		}
		if m.Watchdog != "" {
			f.Set("watchdog", "model="+m.Watchdog+",action="+cmpOr(m.WDAction, "reset"))
		}
		if m.CloudInit {
			f.Set("ide0", r.Storage+":cloudinit")
			ip := "ip=" + r.IP
			if r.Gateway != "" {
				ip += ",gw=" + r.Gateway
			}
			f.Set("ipconfig0", ip)
			if m.CIUser != "" {
				f.Set("ciuser", m.CIUser)
			}
			if r.SSHKey != "" {
				f.Set("sshkeys", strings.ReplaceAll(url.QueryEscape(r.SSHKey), "+", "%20")) // Proxmox wants this value percent encoded on top of the form encoding, "@" included
			}
		}
		return
	}
	if r.Nesting { // the only feature flag a token may set: the others are for root@pam
		f.Set("features", "nesting=1")
	}
	for i, p := range m.MPs {
		f.Set("mp"+strconv.Itoa(i), p.value())
	}
}

// extras says, for the approver, what is set here.
func (m More) extras(add func(bool, string, ...any)) {
	onoff := func(p *bool) string { return map[bool]string{true: "on", false: "off"}[yes(p)] }
	add(m.Protection != nil, "protection %s", onoff(m.Protection))
	add(m.StartOrder != nil, "startup order %d (wait %d s up, %d s down)", num(m.StartOrder), m.StartUp, m.StartDown)
	add(m.Nameserver != "", "nameserver %s", m.Nameserver)
	add(m.SearchDom != "", "search domain %s", m.SearchDom)
	add(m.VCPUs > 0, "%d vCPUs at start", m.VCPUs)
	add(m.Hotplug != "", "hotplug %s", m.Hotplug)
	add(m.Tablet != nil, "tablet %s", onoff(m.Tablet))
	add(m.RNG, "random number generator %s", cmpOr(m.RNGSource, "/dev/urandom"))
	add(m.Watchdog != "", "watchdog %s (%s)", m.Watchdog, cmpOr(m.WDAction, "reset"))
	add(len(m.CPUFlags) > 0, "CPU flags %s", strings.Join(m.CPUFlags, " "))
	add(m.CPUHidden != nil, "hide KVM %s", onoff(m.CPUHidden))
	add(m.HVVendorID != "", "Hyper-V vendor ID %s", m.HVVendorID)
	add(m.EFIStorage != "", "EFI disk on %s", m.EFIStorage)
	add(m.TPMStorage != "", "TPM state on %s", m.TPMStorage)
	add(len(m.Remove) > 0, "REMOVE %s", strings.Join(m.Remove, ", "))
	add(m.CloudInit, "cloud-init")
	add(m.CIUser != "", "cloud-init user %s", m.CIUser)
	add(m.Timezone != "", "timezone %s", m.Timezone)
	add(m.TTY != nil, "%d consoles", num(m.TTY))
	add(m.CMode != "", "console mode %s", m.CMode)
	for i, p := range m.MPs {
		nb := ""
		if p.NoBackup {
			nb = " (no backup)"
		}
		if p.Slot != "" {
			add(true, "REPLACE %s: %s %d GB at %s%s", p.Slot, p.Storage, p.SizeGB, p.Path, nb)
		} else {
			add(true, "mount %d: %s %d GB at %s%s", i+1, p.Storage, p.SizeGB, p.Path, nb)
		}
	}
}
