package pve

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Editing an existing guest (action config), and the devices that need the guest's current configuration: the free slot
// for a new disk, mount point or card, the CPU and machine options merged with the ones it has.
// Same rule as options.go: nothing here takes a free-form value into a Proxmox option string.

var (
	reDiskSlot = regexp.MustCompile(`^(scsi|virtio|sata|ide)([0-9]|[12][0-9]|3[01])$`)
	reMP       = regexp.MustCompile(`^mp([0-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5])$`)
	// A disk, mount point or card of a guest. Removing a disk or mount point only detaches it: Proxmox keeps it as unused, nothing is deleted.
	reDevice   = regexp.MustCompile(`^((scsi|virtio|sata|ide)([0-9]|[12][0-9]|3[01])|mp([0-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5])|net([0-9]|[12][0-9]|3[01]))$`)
	reHVVendor = regexp.MustCompile(`^[A-Za-z0-9._-]{1,12}$`)
	// The settings an edit may clear: the name in the API, and the key Proxmox removes.
	clearKeys = map[string]string{
		"tags": "tags", "description": "description", "vga": "vga", "nameserver": "nameserver", "searchdomain": "searchdomain",
		"hotplug": "hotplug", "vcpus": "vcpus", "timezone": "timezone", "cpu_limit": "cpulimit", "cpu_units": "cpuunits",
		"balloon_mb": "balloon", "startup": "startup", "machine": "machine",
	}
	rngSources = []string{"/dev/urandom", "/dev/random", "/dev/hwrng"}
	wdActions  = []string{"reset", "shutdown", "poweroff", "pause", "debug", "none"}
)

// validateDevices checks the settings of devices: CPU flags/hidden/hv-vendor-id, entropy source, watchdog action, EFI and TPM storage.
func (r *Request) validateDevices() error {
	m := &r.More
	bad := func(what string) error { return fmt.Errorf("invalid %s", what) }
	switch {
	case m.RNGSource != "" && !slices.Contains(rngSources, m.RNGSource):
		return bad("rng_source (" + strings.Join(rngSources, ", ") + ")")
	case m.RNGSource != "" && !m.RNG:
		return bad("rng_source (turn on rng)")
	case m.WDAction != "" && !slices.Contains(wdActions, m.WDAction):
		return bad("watchdog_action (" + strings.Join(wdActions, ", ") + ")")
	case m.WDAction != "" && m.Watchdog == "":
		return bad("watchdog_action (choose a watchdog)")
	case m.EFIStorage != "" && (!reStorage.MatchString(m.EFIStorage) || r.BIOS != "ovmf"):
		return bad("efi_storage (a storage name, and bios ovmf)")
	case m.TPMStorage != "" && (!reStorage.MatchString(m.TPMStorage) || !r.TPM):
		return bad("tpm_storage (a storage name, and tpm)")
	case len(m.CPUFlags) > len(CPUFlags):
		return bad("cpu_flags (too many)")
	case len(m.CPUFlags) > 0 && r.Action == "create" && r.CPUType == "":
		return bad("cpu_flags (choose a cpu_type)")
	case m.HVVendorID != "" && !reHVVendor.MatchString(m.HVVendorID):
		return bad("hv_vendor_id (1-12 letters, digits, . _ -)")
	case (yes(m.CPUHidden) || m.HVVendorID != "") && r.Action == "create" && r.CPUType == "":
		return bad("cpu_hidden or hv_vendor_id (choose a cpu_type)")
	}
	seen := map[string]bool{}
	for _, f := range m.CPUFlags {
		if len(f) < 2 || (f[0] != '+' && f[0] != '-') || !slices.Contains(CPUFlags, f[1:]) || seen[f[1:]] {
			return bad("cpu_flags (each +name or -name, once: " + strings.Join(CPUFlags, ", ") + ")")
		}
		seen[f[1:]] = true
	}
	return nil
}

// validateRemove checks the remove list of an edit: known devices and settings only, and nothing set and cleared at once.
func (r *Request) validateRemove() error {
	if len(r.Remove) > 16 {
		return fmt.Errorf("invalid remove (up to 16 entries)")
	}
	sub := func(k string) bool { return k == "cpu_flags" || k == "hv_vendor_id" || k == "viommu" }
	seen := map[string]bool{}
	for _, k := range r.Remove {
		if !reDevice.MatchString(k) && clearKeys[k] == "" && !sub(k) || seen[k] {
			return fmt.Errorf("invalid remove %q (once each: a disk, mount point or card such as scsi1, mp0 or net1, or cpu_flags, hv_vendor_id, machine, viommu, tags, description, vga, nameserver, searchdomain, hotplug, vcpus, timezone, cpu_limit, cpu_units, balloon_mb, startup)", k)
		}
		seen[k] = true
	}
	for _, o := range r.opts() {
		if o.set && o.name != "remove" && seen[o.name] ||
			o.set && strings.HasPrefix(o.name, "startup_") && seen["startup"] ||
			o.set && o.name == "viommu" && seen["machine"] {
			return fmt.Errorf("%s is set and removed in the same request", o.name)
		}
	}
	return nil
}

type kv struct{ k, v string }

// splitProp reads a Proxmox property string ("host,flags=+aes;-pcid"). pos names the key of a first value given without one.
func splitProp(s, pos string) []kv {
	var out []kv
	for i, p := range strings.Split(s, ",") {
		if p == "" {
			continue
		}
		k, v, ok := strings.Cut(p, "=")
		if !ok && i == 0 && pos != "" {
			k, v = pos, p
		}
		out = append(out, kv{k, v})
	}
	return out
}

// mergeProp changes some keys of a property string and keeps the others ("" removes a key). The pos key stays first and bare.
func mergeProp(cur, pos string, set []kv) string {
	parts := splitProp(cur, pos)
	for _, s := range set {
		switch i := slices.IndexFunc(parts, func(p kv) bool { return p.k == s.k }); {
		case i >= 0 && s.v == "":
			parts = slices.Delete(parts, i, i+1)
		case i >= 0:
			parts[i].v = s.v
		case s.v != "":
			parts = append(parts, s)
		}
	}
	out := make([]string, len(parts))
	for i, p := range parts {
		switch {
		case i == 0 && p.k == pos:
			out[i] = p.v
		case p.v == "":
			out[i] = p.k
		default:
			out[i] = p.k + "=" + p.v
		}
	}
	return strings.Join(out, ",")
}

// cpuValue is the VM's cpu option: type, flags, hidden and hv-vendor-id on top of cur (empty for a new VM). "" = nothing to set.
func (r *Request) cpuValue(cur string) string {
	var set []kv
	if r.CPUType != "" {
		set = append(set, kv{"cputype", r.CPUType})
	}
	switch {
	case len(r.CPUFlags) > 0:
		set = append(set, kv{"flags", strings.Join(r.CPUFlags, ";")})
	case slices.Contains(r.Remove, "cpu_flags"):
		set = append(set, kv{"flags", ""})
	}
	if r.CPUHidden != nil {
		if *r.CPUHidden {
			set = append(set, kv{"hidden", "1"})
		} else {
			set = append(set, kv{"hidden", ""})
		}
	}
	switch {
	case r.HVVendorID != "":
		set = append(set, kv{"hv-vendor-id", r.HVVendorID})
	case slices.Contains(r.Remove, "hv_vendor_id"):
		set = append(set, kv{"hv-vendor-id", ""})
	}
	if len(set) == 0 {
		return ""
	}
	out := mergeProp(cur, "cputype", set)
	if out != "" && cur == "" && r.CPUType == "" {
		out = "kvm64," + out
	}
	return out
}

// machineValue is the VM's machine option: type/version and viommu on top of cur.
func (r *Request) machineValue(cur string) string {
	v, _, _ := r.machineEdit(cur)
	return v
}

func (r *Request) machineEdit(cur string) (val string, clearKey bool, err error) {
	if slices.Contains(r.Remove, "machine") {
		return "", false, nil
	}
	var set []kv
	if r.Machine != "" {
		set = append(set, kv{"type", r.Machine})
	}
	switch {
	case r.VIOMMU != "":
		set = append(set, kv{"viommu", r.VIOMMU})
	case slices.Contains(r.Remove, "viommu"):
		set = append(set, kv{"viommu", ""})
	}
	if len(set) == 0 {
		return "", false, nil
	}
	out := mergeProp(cur, "type", set)
	var mtype, viommu string
	for _, p := range splitProp(out, "type") {
		if p.k == "type" {
			mtype = p.v
		} else if p.k == "viommu" {
			viommu = p.v
		}
	}
	if viommu == "intel" && !isQ35(mtype) {
		return "", false, errors.New("viommu=intel requires a q35 machine")
	}
	if out == "" {
		return "", cur != "", nil
	}
	return out, false, nil
}

// freeSlot is the first key of a bus (scsi0, scsi1..., mp0..., or net0...) that taken does not refuse.
func freeSlot(bus string, taken func(string) bool) (string, bool) {
	n := busLimit[bus]
	switch bus {
	case "net":
		n = 32
	case "mp":
		n = 256
	}
	for i := 0; i < n; i++ {
		if k := bus + strconv.Itoa(i); !taken(k) {
			return k, true
		}
	}
	return "", false
}

// freeEth is the lowest ethN interface name not already used by a container's network cards.
func freeEth(cur map[string]any, f url.Values) string {
	used := map[string]bool{}
	scan := func(s string) {
		for _, p := range strings.Split(s, ",") {
			if k, v, ok := strings.Cut(p, "="); ok && k == "name" {
				used[v] = true
			}
		}
	}
	for k, v := range cur {
		if reNet.MatchString(k) {
			scan(str(v))
		}
	}
	for k := range f {
		if reNet.MatchString(k) {
			scan(f.Get(k))
		}
	}
	for i := 0; i < 32; i++ {
		if name := "eth" + strconv.Itoa(i); !used[name] {
			return name
		}
	}
	return "eth0"
}

// needsCurrent says whether editForm must know the guest's configuration: a card, CPU, machine or startup order is merged
// with what it has, a new disk/mount point/card takes a free slot, a replacement or removal must name something that exists.
func (r *Request) needsCurrent() bool {
	return r.Bridge != "" || r.NICModel != "" || r.VLAN != nil || r.Firewall != nil ||
		r.CPUType != "" || len(r.CPUFlags) > 0 || r.CPUHidden != nil || r.HVVendorID != "" ||
		r.Machine != "" || r.VIOMMU != "" ||
		r.StartOrder != nil || r.StartUp > 0 || r.StartDown > 0 ||
		len(r.ExtraDisks) > 0 || len(r.ExtraNICs) > 0 || len(r.MPs) > 0 ||
		slices.ContainsFunc(r.Remove, func(k string) bool {
			return k == "cpu_flags" || k == "hv_vendor_id" || k == "viommu" || reDevice.MatchString(k)
		})
}

// editForm is what a config sends to Proxmox. cur is the guest's configuration now: only what is asked changes, a card keeps
// its MAC address, the CPU and machine keep their other options.
func (r *Request) editForm(kind string, cur map[string]any) (url.Values, error) {
	r.Kind = kind
	f := url.Values{}
	if r.Cores > 0 {
		f.Set("cores", strconv.Itoa(r.Cores))
	}
	if r.MemoryMB > 0 {
		f.Set("memory", strconv.Itoa(r.MemoryMB))
	}
	if r.NewName != "" {
		f.Set(map[string]string{"qemu": "name", "lxc": "hostname"}[kind], r.NewName)
	}
	r.setCommon(f)
	if r.Bridge != "" || r.NICModel != "" || r.VLAN != nil || r.Firewall != nil {
		key := cmp.Or(r.Net, firstNet(cur)) // a guest may have net1 only
		s, ok := cur[key].(string)
		if !ok {
			return nil, errNoCard
		}
		f.Set(key, r.editNIC(s))
	}
	if cpu := r.cpuValue(str(cur["cpu"])); cpu != "" {
		f.Set("cpu", cpu)
	}
	var del []string
	if m, clr, err := r.machineEdit(str(cur["machine"])); err != nil {
		return nil, err
	} else if clr {
		del = append(del, "machine")
	} else if m != "" {
		f.Set("machine", m)
	}
	if r.StartOrder != nil || r.StartUp > 0 || r.StartDown > 0 { // the order, the waits, or both: each keeps the others it has
		var set []kv
		if r.StartOrder != nil {
			set = append(set, kv{"order", strconv.Itoa(*r.StartOrder)})
		}
		if r.StartUp > 0 {
			set = append(set, kv{"up", strconv.Itoa(r.StartUp)})
		}
		if r.StartDown > 0 {
			set = append(set, kv{"down", strconv.Itoa(r.StartDown)})
		}
		f.Set("startup", mergeProp(str(cur["startup"]), "", set))
	}
	removed := map[string]bool{}
	for _, k := range r.Remove {
		removed[k] = true
	}
	taken := func(k string) bool { return cur[k] != nil || f.Has(k) || removed[k] }
	for _, d := range r.ExtraDisks {
		if d.Slot != "" {
			if cur[d.Slot] == nil {
				return nil, fmt.Errorf("the VM has no %s to replace", d.Slot)
			}
			f.Set(d.Slot, d.value())
			continue
		}
		k, ok := freeSlot(d.Bus, taken)
		if !ok {
			return nil, fmt.Errorf("the VM has no free %s slot", d.Bus)
		}
		f.Set(k, d.value())
	}
	for _, c := range r.ExtraNICs {
		k, ok := freeSlot("net", taken)
		if !ok {
			return nil, fmt.Errorf("the guest has no free network card slot")
		}
		if kind == "lxc" {
			f.Set(k, c.lxc(freeEth(cur, f)))
		} else {
			f.Set(k, c.qemu())
		}
	}
	for _, p := range r.MPs {
		if p.Slot != "" {
			if cur[p.Slot] == nil {
				return nil, fmt.Errorf("the container has no %s to replace", p.Slot)
			}
			f.Set(p.Slot, p.value())
			continue
		}
		k, ok := freeSlot("mp", taken)
		if !ok {
			return nil, errors.New("the container has no free mount point slot")
		}
		f.Set(k, p.value())
	}
	for _, k := range r.Remove {
		switch {
		case k == "cpu_flags", k == "hv_vendor_id", k == "viommu": // part of cpu or machine, above
		case reDevice.MatchString(k):
			if cur[k] == nil {
				return nil, fmt.Errorf("the guest has no %s", k)
			}
			if f.Has(k) {
				return nil, fmt.Errorf("%s is changed and removed in the same request", k)
			}
			del = append(del, k)
		default:
			del = append(del, clearKeys[k])
		}
	}
	if len(del) > 0 {
		f.Set("delete", strings.Join(del, ","))
	}
	return f, nil
}
