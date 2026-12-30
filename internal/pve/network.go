package pve

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Bridge is a network a guest card can be attached to: a Linux or Open vSwitch bridge of a node, or an SDN virtual network.
type Bridge struct {
	Node      string `json:"node"` // empty for an SDN network: it exists on every node
	Name      string `json:"name"`
	Type      string `json:"type"` // bridge | OVSBridge | vnet
	VLANAware bool   `json:"vlan_aware"`
	Active    bool   `json:"active"`
	CIDR      string `json:"cidr,omitempty"`
	Comment   string `json:"comment,omitempty"`
}

// truthy reads what Proxmox sends for a flag: 1, "1", true.
func truthy(raw json.RawMessage) bool {
	s := strings.Trim(string(raw), `"`)
	return s == "1" || s == "true"
}

// Networks lists the bridges of every online node and the SDN networks, with the monitoring token.
// Without the SDN privilege the SDN part is left out: the bridges are still useful.
func (c *Config) Networks(ctx context.Context) ([]Bridge, error) {
	ov, err := c.Overview(ctx)
	if err != nil {
		return nil, err
	}
	out := []Bridge{}
	for i, n := range ov.Nodes {
		if n.Status != "online" {
			continue
		}
		if i >= maxStorages {
			break
		}
		var rows []struct {
			Iface     string          `json:"iface"`
			Type      string          `json:"type"`
			Active    json.RawMessage `json:"active"`
			VLANAware json.RawMessage `json:"bridge_vlan_aware"`
			CIDR      string          `json:"cidr"`
			Comments  string          `json:"comments"`
		}
		if err := c.do(ctx, "GET", "/nodes/"+url.PathEscape(n.Name)+"/network?type=any_bridge", c.MonitorToken, nil, &rows); err != nil {
			return nil, fmt.Errorf("network of %s: %w", n.Name, err)
		}
		for _, r := range rows {
			out = append(out, Bridge{n.Name, r.Iface, r.Type, truthy(r.VLANAware), truthy(r.Active), r.CIDR, strings.TrimSpace(r.Comments)})
		}
	}
	var vnets []struct {
		VNet      string          `json:"vnet"`
		Zone      string          `json:"zone"`
		Alias     string          `json:"alias"`
		VLANAware json.RawMessage `json:"vlanaware"`
	}
	if c.do(ctx, "GET", "/cluster/sdn/vnets", c.MonitorToken, nil, &vnets) == nil {
		for _, v := range vnets {
			out = append(out, Bridge{"", v.VNet, "vnet", truthy(v.VLANAware), true, "", strings.TrimSpace("zone " + v.Zone + " " + v.Alias)})
		}
	}
	slices.SortStableFunc(out, func(a, b Bridge) int { return strings.Compare(a.Node+"/"+a.Name, b.Node+"/"+b.Name) })
	return out, nil
}

// NIC is one network card of a guest, as Proxmox stores it.
type NIC struct {
	Key      string `json:"key"` // net0, net1...
	Model    string `json:"model,omitempty"`
	MAC      string `json:"mac,omitempty"`
	Bridge   string `json:"bridge"`
	VLAN     int    `json:"vlan"`
	Firewall bool   `json:"firewall"`
	IP       string `json:"ip,omitempty"` // container
}

// GuestConfig is what the edit form shows as "now".
type GuestConfig struct {
	Cores       int    `json:"cores"`
	Sockets     int    `json:"sockets,omitempty"`
	MemoryMB    int    `json:"memory_mb"`
	SwapMB      int    `json:"swap_mb,omitempty"`
	CPUType     string `json:"cpu_type,omitempty"`
	Machine     string `json:"machine,omitempty"`
	VIOMMU      string `json:"viommu,omitempty"`
	BIOS        string `json:"bios,omitempty"`
	OSType      string `json:"ostype,omitempty"`
	OnBoot      bool   `json:"onboot"`
	Agent       bool   `json:"agent"`
	Tags        string `json:"tags,omitempty"`
	Description string `json:"description,omitempty"`
	VGA         string `json:"vga,omitempty"`
	CPULimit    int    `json:"cpu_limit,omitempty"`
	CPUUnits    int    `json:"cpu_units,omitempty"`
	NUMA        bool   `json:"numa,omitempty"`
	BalloonMB   int    `json:"balloon_mb,omitempty"` // 0: not set, or ballooning off

	CPUFlags     []string    `json:"cpu_flags,omitempty"` // "+aes", "-md-clear"
	CPUHidden    bool        `json:"cpu_hidden,omitempty"`
	HVVendorID   string      `json:"hv_vendor_id,omitempty"`
	Protection   bool        `json:"protection,omitempty"`
	Nameserver   string      `json:"nameserver,omitempty"`
	SearchDomain string      `json:"searchdomain,omitempty"`
	VCPUs        int         `json:"vcpus,omitempty"`
	Hotplug      string      `json:"hotplug,omitempty"` // empty: Proxmox's default (network, disk, usb)
	Tablet       bool        `json:"tablet"`            // a VM without the setting has the tablet
	StartOrder   *int        `json:"startup_order,omitempty"`
	StartUp      int         `json:"startup_up,omitempty"`
	StartDown    int         `json:"startup_down,omitempty"`
	Timezone     string      `json:"timezone,omitempty"`
	TTY          int         `json:"tty,omitempty"`
	CMode        string      `json:"cmode,omitempty"`
	Disks        []GuestDisk `json:"disks"`
	NICs         []NIC       `json:"nics"`
}

// GuestDisk is a VM disk/CD-ROM (scsi0, ide2, efidisk0...) or a container volume (rootfs, mp0...).
type GuestDisk struct {
	Key      string `json:"key"` // scsi0, virtio1, sata0, ide2, efidisk0, tpmstate0, rootfs, mp0
	Volume   string `json:"volume"`
	Size     string `json:"size,omitempty"`
	CDROM    bool   `json:"cdrom,omitempty"`
	Path     string `json:"path,omitempty"`      // container mount point: /data
	NoBackup bool   `json:"no_backup,omitempty"` // backup=0
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return flag(x)
	}
	return ""
}

func parseNIC(key, raw string, qemu bool) NIC {
	n := NIC{Key: key}
	for i, p := range strings.Split(raw, ",") {
		k, v, _ := strings.Cut(p, "=")
		switch {
		case i == 0 && qemu:
			n.Model, n.MAC = k, v
		case k == "bridge":
			n.Bridge = v
		case k == "tag":
			n.VLAN, _ = strconv.Atoi(v)
		case k == "firewall":
			n.Firewall = v == "1"
		case k == "hwaddr":
			n.MAC = v
		case k == "ip":
			n.IP = v
		}
	}
	return n
}

// GuestConfigOf reads the configuration of an existing guest with the monitoring token.
func (c *Config) GuestConfigOf(ctx context.Context, vmid int) (*GuestConfig, error) {
	ov, err := c.Overview(ctx)
	if err != nil {
		return nil, err
	}
	g, ok := ov.Find(vmid)
	if !ok {
		return nil, fmt.Errorf("guest %d not found", vmid)
	}
	var raw map[string]any
	if err := c.do(ctx, "GET", fmt.Sprintf("/nodes/%s/%s/%d/config", url.PathEscape(g.Node), g.Kind, g.VMID), c.MonitorToken, nil, &raw); err != nil {
		return nil, err
	}
	atoi := func(k string) int { n, _ := strconv.Atoi(str(raw[k])); return n }
	first := func(k, prefix string) string { // "cputype=host,flags=..." or "host": the first value
		v, _, _ := strings.Cut(str(raw[k]), ",")
		return strings.TrimPrefix(v, prefix)
	}
	gc := &GuestConfig{
		Cores: atoi("cores"), Sockets: atoi("sockets"), MemoryMB: atoi("memory"), SwapMB: atoi("swap"),
		CPUType: first("cpu", "cputype="), BIOS: str(raw["bios"]), OSType: str(raw["ostype"]),
		OnBoot: str(raw["onboot"]) == "1", Agent: first("agent", "enabled=") == "1",
		Tags: str(raw["tags"]), Description: str(raw["description"]), NICs: []NIC{},
		VGA: first("vga", ""), CPULimit: atoi("cpulimit"), CPUUnits: atoi("cpuunits"), NUMA: str(raw["numa"]) == "1", BalloonMB: atoi("balloon"),
	}
	for _, p := range splitProp(str(raw["machine"]), "type") {
		switch p.k {
		case "type":
			gc.Machine = p.v
		case "viommu":
			gc.VIOMMU = p.v
		}
	}
	gc.Disks = []GuestDisk{}
	for k, v := range raw {
		switch {
		case reNet.MatchString(k):
			gc.NICs = append(gc.NICs, parseNIC(k, str(v), g.Kind == "qemu"))
		case g.Kind == "qemu" && (reDiskSlot.MatchString(k) || k == "efidisk0" || k == "tpmstate0"):
			gc.Disks = append(gc.Disks, parseDisk(k, str(v)))
		case g.Kind == "lxc" && (k == "rootfs" || reMP.MatchString(k)):
			gc.Disks = append(gc.Disks, parseDisk(k, str(v)))
		}
	}
	byKey := func(a, b string) int {
		if a == "rootfs" && b != "rootfs" {
			return -1
		}
		if b == "rootfs" && a != "rootfs" {
			return 1
		}
		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	}
	slices.SortFunc(gc.NICs, func(a, b NIC) int { return byKey(a.Key, b.Key) })
	slices.SortFunc(gc.Disks, func(a, b GuestDisk) int { return byKey(a.Key, b.Key) })

	gc.Protection, gc.Tablet = str(raw["protection"]) == "1", raw["tablet"] == nil || str(raw["tablet"]) == "1"
	gc.Nameserver, gc.SearchDomain, gc.Hotplug = str(raw["nameserver"]), str(raw["searchdomain"]), str(raw["hotplug"])
	gc.VCPUs, gc.Timezone, gc.TTY, gc.CMode = atoi("vcpus"), str(raw["timezone"]), atoi("tty"), str(raw["cmode"])
	for _, p := range splitProp(str(raw["cpu"]), "cputype") {
		switch p.k {
		case "flags":
			gc.CPUFlags = strings.Split(p.v, ";")
		case "hidden":
			gc.CPUHidden = p.v == "1"
		case "hv-vendor-id":
			gc.HVVendorID = p.v
		}
	}
	for _, p := range splitProp(str(raw["startup"]), "") {
		n, err := strconv.Atoi(p.v)
		switch {
		case err != nil:
		case p.k == "order":
			gc.StartOrder = &n
		case p.k == "up":
			gc.StartUp = n
		case p.k == "down":
			gc.StartDown = n
		}
	}
	return gc, nil
}

// parseDisk reads "local-lvm:vm-100-disk-0,size=32G,iothread=1,backup=0", "none,media=cdrom" or "local-lvm:subvol-101-disk-1,mp=/data,size=8G,backup=0".
func parseDisk(key, raw string) GuestDisk {
	d := GuestDisk{Key: key}
	for i, p := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(p, "=")
		switch {
		case i == 0 && ok && k == "volume":
			d.Volume = v
		case i == 0:
			d.Volume = k
		case k == "size":
			d.Size = v
		case k == "media":
			d.CDROM = v == "cdrom"
		case k == "mp":
			d.Path = v
		case k == "backup":
			d.NoBackup = v == "0"
		}
	}
	return d
}
