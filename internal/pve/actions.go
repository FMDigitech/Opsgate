package pve

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/policy"
)

// Request is a guest action; it travels in approvals.op, so it carries the name seen when it was requested.
// The fields after Action only matter for create, clone, backup, config and delete (see provision.go).
// config reuses Cores, MemoryMB and NewName (0 or empty = leave as it is).
type Request struct {
	Kind   string `json:"kind"` // qemu | lxc
	VMID   int    `json:"vmid"` // the existing guest; 0 for create
	Name   string `json:"name"` // the existing guest, or the name of the new one for create
	Action string `json:"action"`

	Node     string `json:"node,omitempty"`      // create: where; clone: target node (default: same node)
	NewID    int    `json:"new_id,omitempty"`    // create, clone: 0 = next free id, chosen when approved
	NewName  string `json:"new_name,omitempty"`  // clone
	Storage  string `json:"storage,omitempty"`   // create, clone (optional), backup
	Image    string `json:"image,omitempty"`     // create: ISO (VM, optional) or container template (LXC) volume id
	Bridge   string `json:"bridge,omitempty"`    // create, default vmbr0
	OSType   string `json:"ostype,omitempty"`    // create VM, default l26
	SSHKey   string `json:"ssh_key,omitempty"`   // create LXC, optional
	Mode     string `json:"mode,omitempty"`      // backup: snapshot (default), suspend, stop
	Cores    int    `json:"cores,omitempty"`     // create
	MemoryMB int    `json:"memory_mb,omitempty"` // create
	DiskGB   int    `json:"disk_gb,omitempty"`   // create
	Confirm  string `json:"confirm,omitempty"`   // delete: the guest's name, typed by whoever asks
	SnapName string `json:"snap_name,omitempty"` // snapshot / rollback_snapshot / delete_snapshot

	// Options of create and config, see options.go. Unset (nil, 0 or empty) means "Proxmox default" when creating and "leave as it is" when editing.
	Net         string `json:"net,omitempty"`         // config: the network card to change, default net0
	NICModel    string `json:"nic_model,omitempty"`   // VM card model: virtio (default), e1000, e1000e, rtl8139, vmxnet3
	VLAN        *int   `json:"vlan,omitempty"`        // VLAN tag, 0 = none
	Firewall    *bool  `json:"firewall,omitempty"`    // Proxmox firewall on the card
	IP          string `json:"ip,omitempty"`          // create LXC: dhcp (default) or an IPv4 address with prefix
	Gateway     string `json:"gateway,omitempty"`     // create LXC with a static ip
	Machine     string `json:"machine,omitempty"`     // VM: pc, q35, or a version such as pc-q35-9.0
	VIOMMU      string `json:"viommu,omitempty"`      // VM: intel (q35 only) or virtio
	BIOS        string `json:"bios,omitempty"`        // create VM: seabios (default) or ovmf (UEFI, adds an EFI disk)
	TPM         bool   `json:"tpm,omitempty"`         // create VM: add a TPM 2.0 state disk
	DiskBus     string `json:"disk_bus,omitempty"`    // create VM: scsi (default), virtio or sata
	Discard     bool   `json:"discard,omitempty"`     // create VM: pass TRIM through to the disk
	CPUType     string `json:"cpu_type,omitempty"`    // VM
	Sockets     int    `json:"sockets,omitempty"`     // VM
	Agent       *bool  `json:"agent,omitempty"`       // VM: QEMU guest agent
	SwapMB      *int   `json:"swap_mb,omitempty"`     // LXC
	Nesting     bool   `json:"nesting,omitempty"`     // create LXC: allow containers inside (Docker)
	OnBoot      *bool  `json:"onboot,omitempty"`      // start with the node
	Start       bool   `json:"start,omitempty"`       // create: start it once created
	Tags        string `json:"tags,omitempty"`        // semicolon separated
	Description string `json:"description,omitempty"` // shortcut: tags and description can be set or replaced here, not cleared; clear them in Proxmox

	// Hardware, see hardware.go. The flat disk and card fields describe the first disk and the first card.
	Pool           string    `json:"pool,omitempty"`            // create: resource pool, must exist
	VGA            string    `json:"vga,omitempty"`             // VM: graphic card
	SCSIController string    `json:"scsi_controller,omitempty"` // create VM: default virtio-scsi-single
	DiskFormat     string    `json:"disk_format,omitempty"`     // create VM, first disk: raw, qcow2 or vmdk (file based storage only)
	DiskCache      string    `json:"disk_cache,omitempty"`      // create VM, first disk
	IOThread       bool      `json:"iothread,omitempty"`        // create VM, first disk
	SSD            bool      `json:"ssd,omitempty"`             // create VM, first disk: present it as an SSD
	MbpsRd         int       `json:"mbps_rd,omitempty"`         // create VM, first disk: read limit in MB/s
	MbpsWr         int       `json:"mbps_wr,omitempty"`         // create VM, first disk: write limit in MB/s
	AsyncIO        string    `json:"async_io,omitempty"`        // create VM, first disk: io_uring, native or threads
	NoBackup       bool      `json:"no_backup,omitempty"`       // create VM, first disk: exclude from Proxmox backups (backup=0)
	ExtraDisks     []Disk    `json:"extra_disks,omitempty"`     // create/config VM: more disks (config: slot replaces an existing one)
	NoNet          bool      `json:"no_net,omitempty"`          // create: no network card at all
	MAC            string    `json:"mac,omitempty"`             // create, first card: empty = Proxmox picks one
	Rate           int       `json:"rate,omitempty"`            // create, first card: MB/s
	MTU            int       `json:"mtu,omitempty"`             // create, first card
	ExtraNICs      []NetCard `json:"extra_nics,omitempty"`      // create/config: more cards (VM and container)
	Disk           string    `json:"disk,omitempty"`            // move_disk: disk or volume key (scsi0, efidisk0, rootfs, mp0...)
	DeleteSource   bool      `json:"delete_source,omitempty"`   // move_disk: delete the original after moving (default keeps it as unused)
	CPULimit       *int      `json:"cpu_limit,omitempty"`       // vCPUs worth of time the guest may use, 0 = no limit
	CPUUnits       int       `json:"cpu_units,omitempty"`       // CPU weight against other guests, 1-10000
	NUMA           *bool     `json:"numa,omitempty"`            // VM
	BalloonMB      *int      `json:"balloon_mb,omitempty"`      // VM: the least memory the host may leave it, 0 = no ballooning

	More // the less common settings, see more.go

	DryRun bool `json:"-"` // create from the form: check everything and say what would be sent, queue nothing
}

// ActionClass: start, shutdown, reboot and backup are changes; forced stop, snapshot, clone, create, config and delete are privileged.
// Every action waits for a person: there is no "run now" path for Proxmox.
func ActionClass(action string) (policy.Class, error) {
	switch action {
	case "start", "shutdown", "reboot", "backup":
		return policy.Write, nil
	case "stop", "snapshot", "rollback_snapshot", "delete_snapshot", "clone", "create", "config", "delete", "move_disk":
		return policy.Root, nil
	}
	return 0, errors.New("action must be start, shutdown, reboot, stop, snapshot, rollback_snapshot, delete_snapshot, backup, clone, create, config, move_disk or delete")
}

func with(extras string) string {
	if extras == "" {
		return ""
	}
	return ", " + extras
}

func (r Request) Describe(server string) string {
	kind := map[string]string{"qemu": "VM", "lxc": "container"}[r.Kind]
	switch r.Action {
	case "create":
		return fmt.Sprintf("Proxmox %s: create %s %q on %s (%d vCPU, %d MB RAM, %d GB on %s%s)", server, kind, r.Name, r.Node, r.Cores, r.MemoryMB, r.DiskGB, r.Storage, with(r.extras()))
	case "clone":
		return fmt.Sprintf("Proxmox %s: clone %s %d (%s) as %q", server, kind, r.VMID, r.Name, r.NewName)
	case "backup":
		return fmt.Sprintf("Proxmox %s: backup %s %d (%s) to %s (%s)", server, kind, r.VMID, r.Name, r.Storage, r.Mode)
	case "config":
		var ch []string
		if r.Cores > 0 {
			ch = append(ch, fmt.Sprintf("%d vCPU", r.Cores))
		}
		if r.MemoryMB > 0 {
			ch = append(ch, fmt.Sprintf("%d MB RAM", r.MemoryMB))
		}
		if r.NewName != "" {
			ch = append(ch, fmt.Sprintf("rename to %q", r.NewName))
		}
		if x := r.extras(); x != "" {
			ch = append(ch, x)
		}
		return fmt.Sprintf("Proxmox %s: change %s %d (%s): %s", server, kind, r.VMID, r.Name, strings.Join(ch, ", "))
	case "rollback_snapshot":
		return fmt.Sprintf("Proxmox %s: rollback %s %d (%s) to snapshot %q", server, kind, r.VMID, r.Name, r.SnapName)
	case "delete_snapshot":
		return fmt.Sprintf("Proxmox %s: delete snapshot %q of %s %d (%s)", server, r.SnapName, kind, r.VMID, r.Name)
	case "move_disk":
		tail := "keep original as unused"
		if r.DeleteSource {
			tail = "DELETE original"
		}
		if r.DiskFormat != "" {
			tail = r.DiskFormat + ", " + tail
		}
		return fmt.Sprintf("Proxmox %s: move %s of %s %d (%s) to %s (%s)", server, r.Disk, kind, r.VMID, r.Name, r.Storage, tail)
	case "delete":
		return fmt.Sprintf("Proxmox %s: DELETE %s %d (%s) and its disks", server, kind, r.VMID, r.Name)
	}
	return fmt.Sprintf("Proxmox %s: %s %s %d (%s)", server, r.Action, r.Kind, r.VMID, r.Name)
}

// Find returns the guest with this VMID (unique per cluster).
func (o *Overview) Find(vmid int) (Guest, bool) {
	for _, g := range o.Guests {
		if g.VMID == vmid {
			return g, true
		}
	}
	return Guest{}, false
}

// Do runs the action with the operations token. It re-reads the cluster first: node and kind come from Proxmox,
// never from the caller, and a VMID reused by another guest since the request is refused.
func (c *Config) Do(ctx context.Context, r Request) (upid string, err error) {
	if c.OpsToken == "" {
		return "", errors.New("no operations token configured for this server")
	}
	if _, err := ActionClass(r.Action); err != nil {
		return "", err
	}
	if err := r.Validate(); err != nil {
		return "", err
	}
	ov, err := c.Overview(ctx)
	if err != nil {
		return "", err
	}
	if r.Action == "create" {
		if err := ov.Check(r, r.Node); err != nil {
			return "", err
		}
		return c.create(ctx, r)
	}
	g, ok := ov.Find(r.VMID)
	switch {
	case !ok:
		return "", fmt.Errorf("guest %d not found", r.VMID)
	case g.Kind != r.Kind || g.Name != r.Name:
		return "", fmt.Errorf("guest %d is now %s %q, not %s %q: request again", r.VMID, g.Kind, g.Name, r.Kind, r.Name)
	case g.Template && r.Action != "clone" && r.Action != "backup":
		return "", errors.New("templates cannot be changed")
	case r.Action == "delete" && r.Confirm != g.Name:
		return "", errors.New("the confirmation does not match the guest's name")
	case r.Action == "delete" && g.Status != "stopped":
		return "", fmt.Errorf("guest %d is %s: stop it first, a running guest is never deleted", g.VMID, g.Status)
	}
	if err := ov.Check(r, g.Node); err != nil {
		return "", err
	}
	base := fmt.Sprintf("/nodes/%s/%s/%d", url.PathEscape(g.Node), g.Kind, g.VMID)
	form := url.Values{}
	method, path := "POST", base+"/status/"+r.Action
	switch r.Action {
	case "config":
		method, path = "PUT", base+"/config"
		var cur map[string]any // the guest as it is now: only what is asked changes, the MAC address and the other options stay
		if r.needsCurrent() {  // a plain change of cores, memory, name or tags does not depend on it
			if err := c.do(ctx, "GET", base+"/config", c.MonitorToken, nil, &cur); err != nil {
				return "", err
			}
		}
		if form, err = r.editForm(g.Kind, cur); err != nil {
			return "", err
		}
	case "move_disk":
		var cur map[string]any
		if err := c.do(ctx, "GET", base+"/config", c.MonitorToken, nil, &cur); err != nil {
			return "", err
		}
		raw, ok := cur[r.Disk].(string)
		if !ok {
			return "", fmt.Errorf("the guest has no %s", r.Disk)
		}
		if parseDisk(r.Disk, raw).CDROM {
			return "", fmt.Errorf("%s is a CD/DVD drive, not a disk", r.Disk)
		}
		if g.Kind == "qemu" {
			path = base + "/move_disk"
			form.Set("disk", r.Disk)
			if r.DiskFormat != "" {
				form.Set("format", r.DiskFormat)
			}
		} else {
			path = base + "/move_volume"
			form.Set("volume", r.Disk)
		}
		form.Set("storage", r.Storage)
		form.Set("delete", flag(r.DeleteSource))
	case "delete":
		// purge also drops the guest from backup jobs; backups already taken are left alone (shortcut: no option to remove them)
		method, path, form = "DELETE", base+"?purge=1&destroy-unreferenced-disks=1", nil // a DELETE has its parameters in the query
	case "snapshot":
		path = base + "/snapshot"
		snapName := r.SnapName
		if snapName == "" {
			snapName = "opsgate-" + time.Now().UTC().Format("20060102-150405")
		}
		form.Set("snapname", snapName)
		if r.Description != "" {
			form.Set("description", r.Description)
		}
	case "rollback_snapshot":
		path = base + "/snapshot/" + url.PathEscape(r.SnapName) + "/rollback"
	case "delete_snapshot":
		method, path, form = "DELETE", base+"/snapshot/"+url.PathEscape(r.SnapName), nil
	case "backup":
		path = fmt.Sprintf("/nodes/%s/vzdump", url.PathEscape(g.Node))
		form.Set("vmid", strconv.Itoa(g.VMID))
		form.Set("storage", r.Storage)
		form.Set("mode", r.Mode)
		form.Set("compress", "zstd")
	case "clone":
		path = base + "/clone"
		id, err := c.newID(ctx, r.NewID)
		if err != nil {
			return "", err
		}
		form.Set("newid", strconv.Itoa(id))
		form.Set("full", "1") // shortcut: always a full, independent copy; linked clones when someone needs them
		if r.NewName != "" {
			form.Set(map[string]string{"qemu": "name", "lxc": "hostname"}[g.Kind], r.NewName)
		}
		if r.Node != "" {
			form.Set("target", r.Node)
		}
		if r.Storage != "" {
			form.Set("storage", r.Storage)
		}
	}
	if err := c.do(ctx, method, path, c.OpsToken, form, &upid); err != nil {
		return "", err
	}
	return upid, nil
}

// firstNet is the lowest numbered network card in a guest config, or net0 when there is none.
func firstNet(cfg map[string]any) string {
	for i := 0; i < 32; i++ {
		if k := "net" + strconv.Itoa(i); cfg[k] != nil {
			return k
		}
	}
	return "net0"
}
