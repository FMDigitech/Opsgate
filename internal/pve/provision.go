package pve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Everything below ends up inside a Proxmox option string such as "virtio,bridge=vmbr0" or "ide2=<volid>,media=cdrom",
// so every free-text field is matched against a pattern that cannot contain "," or "=": nothing typed by a person
// or an AI can add an option of its own.
var (
	reNode    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,62}$`)
	reName    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,61}[A-Za-z0-9])?$`)
	reStorage = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
	reBridge  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,14}$`)
	reVolID   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}:(iso|vztmpl)/[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)
	reSSHKey  = regexp.MustCompile(`^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com) [A-Za-z0-9+/=]{20,1000}( [^\r\n]{0,100})?$`)
	reSnap    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,39}$`)
)

func validID(n int) bool { return n == 0 || (n >= 100 && n <= 999999999) }

// Validate checks the request on its own (no network) and fills the defaults, so what an approver sees is what runs.
// Call it on a pointer before the request is queued and again, on the stored copy, before it is run.
func (r *Request) Validate() error {
	bad := func(what string) error { return fmt.Errorf("invalid %s", what) }
	switch r.Action {
	case "create":
		if r.Kind != "qemu" && r.Kind != "lxc" {
			return bad("kind (qemu or lxc)")
		}
		if !reName.MatchString(r.Name) {
			return bad("name (letters, digits, dots and dashes)")
		}
		if !reNode.MatchString(r.Node) {
			return bad("node")
		}
		if !reStorage.MatchString(r.Storage) {
			return bad("storage")
		}
		if r.Cores < 1 || r.Cores > 128 {
			return bad("cores (1-128)")
		}
		if r.MemoryMB < 64 || r.MemoryMB > 4<<20 {
			return bad("memory_mb (64-4194304)")
		}
		if r.DiskGB < 1 || r.DiskGB > 65536 {
			return bad("disk_gb (1-65536)")
		}
		if !validID(r.NewID) {
			return bad("new_id")
		}
		if r.Bridge == "" && !r.NoNet {
			r.Bridge = "vmbr0"
		}
		if r.Bridge != "" && !reBridge.MatchString(r.Bridge) {
			return bad("bridge")
		}
		want := map[string]string{"qemu": "iso", "lxc": "vztmpl"}[r.Kind]
		if r.Image == "" && r.Kind == "lxc" {
			return errors.New("a container needs a template")
		}
		cdrom := r.Image == "cdrom" && r.Kind == "qemu" // the physical drive of the node
		if r.Image != "" && !cdrom && (!reVolID.MatchString(r.Image) || !strings.Contains(r.Image, ":"+want+"/")) {
			return bad("image (an " + want + " volume id such as local:" + want + "/name, or cdrom for a VM)")
		}
		if err := r.checkOptions(r.Kind); err != nil {
			return err
		}
		if r.Kind == "qemu" {
			if r.OSType == "" {
				r.OSType = "l26"
			}
			if !slices.Contains(OSTypes, r.OSType) {
				return bad("ostype (" + strings.Join(OSTypes, ", ") + ")")
			}
		}
		if r.SSHKey != "" && !reSSHKey.MatchString(r.SSHKey) { // a container, or a VM with cloud-init (see validateMore)
			return bad("ssh_key (one OpenSSH public key on a single line)")
		}
	case "clone":
		if r.NewName != "" && !reName.MatchString(r.NewName) {
			return bad("new_name")
		}
		if r.Node != "" && !reNode.MatchString(r.Node) {
			return bad("node")
		}
		if r.Storage != "" && !reStorage.MatchString(r.Storage) {
			return bad("storage")
		}
		if !validID(r.NewID) {
			return bad("new_id")
		}
	case "config":
		if r.Cores != 0 && (r.Cores < 1 || r.Cores > 128) {
			return bad("cores (1-128)")
		}
		if r.MemoryMB != 0 && (r.MemoryMB < 64 || r.MemoryMB > 4<<20) {
			return bad("memory_mb (64-4194304)")
		}
		if r.NewName != "" && !reName.MatchString(r.NewName) {
			return bad("new_name")
		}
		if r.Bridge != "" && !reBridge.MatchString(r.Bridge) {
			return bad("bridge")
		}
		if r.Cores == 0 && r.MemoryMB == 0 && r.NewName == "" && !r.changesOptions() {
			return errors.New("nothing to change: give cores, memory_mb, new_name or an option")
		}
	case "move_disk":
		_, qemuSlot := diskSlotBus(r.Disk)
		if !qemuSlot && r.Disk != "efidisk0" && r.Disk != "tpmstate0" && r.Disk != "rootfs" && !reMP.MatchString(r.Disk) {
			return bad("disk (e.g. scsi0, virtio0, efidisk0, rootfs or mp0)")
		}
		if !reStorage.MatchString(r.Storage) {
			return bad("storage")
		}
		if r.DiskFormat != "" && !slices.Contains(DiskFormats, r.DiskFormat) {
			return bad("disk_format (" + strings.Join(DiskFormats, ", ") + ")")
		}
	case "snapshot":
		if r.SnapName != "" && (!reSnap.MatchString(r.SnapName) || r.SnapName == "current") {
			return bad("snap_name (letter followed by letters, digits, _ or -, max 40 chars)")
		}
	case "rollback_snapshot", "delete_snapshot":
		if !reSnap.MatchString(r.SnapName) || r.SnapName == "current" {
			return bad("snap_name (letter followed by letters, digits, _ or -, max 40 chars)")
		}
	case "delete":
		if r.Confirm == "" {
			return errors.New("type the guest's name in confirm to delete it")
		}
	case "backup":
		if !reStorage.MatchString(r.Storage) {
			return bad("storage")
		}
		if r.Mode == "" {
			r.Mode = "snapshot"
		}
		if !slices.Contains([]string{"snapshot", "suspend", "stop"}, r.Mode) {
			return bad("mode (snapshot, suspend or stop)")
		}
	}
	if err := r.validateOptions(); err != nil {
		return err
	}
	return r.checkOptions("") // the kind of an existing guest is only known later, in Check
}

// Check compares the request with the cluster as it is now: the node is online, the storage is usable on that node
// for what is stored there, and the id asked for is free. guestNode is the node of the guest being cloned or backed up.
func (o *Overview) Check(r Request, guestNode string) error {
	if err := r.checkOptions(r.Kind); err != nil {
		return err
	}
	node, content := guestNode, ""
	switch r.Action {
	case "create":
		node = r.Node
		content = map[string]string{"qemu": "images", "lxc": "rootdir"}[r.Kind]
	case "clone":
		if r.Node != "" {
			node = r.Node
		}
		content = map[string]string{"qemu": "images", "lxc": "rootdir"}[r.Kind]
	case "backup":
		content = "backup"
	case "config": // the disks/mount points it adds must fit a storage of the guest's node
		return o.checkHardware(r, guestNode)
	case "move_disk":
		if !slices.ContainsFunc(o.Nodes, func(n Node) bool { return n.Name == node && n.Status == "online" }) {
			return fmt.Errorf("node %q is not online", node)
		}
		return o.checkHardware(r, guestNode)
	default:
		return nil
	}
	if !slices.ContainsFunc(o.Nodes, func(n Node) bool { return n.Name == node && n.Status == "online" }) {
		return fmt.Errorf("node %q is not online", node)
	}
	if r.Storage != "" && !slices.ContainsFunc(o.Storage, func(s Storage) bool {
		return s.Name == r.Storage && s.Status == "available" && slices.Contains(s.Content, content) && (s.Shared || s.Node == node)
	}) {
		return fmt.Errorf("storage %q cannot hold %s on node %s", r.Storage, content, node)
	}
	if _, used := o.Find(r.NewID); r.NewID != 0 && used {
		return fmt.Errorf("id %d is already in use", r.NewID)
	}
	return o.checkHardware(r, node)
}

// newID returns the id asked for, or the next free one in the cluster (chosen now, when the request is approved).
func (c *Config) newID(ctx context.Context, want int) (int, error) {
	if want != 0 {
		return want, nil
	}
	var raw json.RawMessage
	if err := c.do(ctx, "GET", "/cluster/nextid", c.OpsToken, nil, &raw); err != nil {
		return 0, err
	}
	id, err := strconv.Atoi(strings.Trim(string(raw), `"`))
	if err != nil {
		return 0, errors.New("unexpected answer from Proxmox for the next free id")
	}
	return id, nil
}

// create makes a VM (disks, network cards, optional ISO or CD/DVD drive) or an unprivileged container (optional SSH key).
// No password is ever sent: a container without a key is reached from Proxmox, with `pct enter`.
func (c *Config) create(ctx context.Context, r Request) (upid string, err error) {
	id, err := c.newID(ctx, r.NewID)
	if err != nil {
		return "", err
	}
	err = c.do(ctx, "POST", fmt.Sprintf("/nodes/%s/%s", url.PathEscape(r.Node), r.Kind), c.OpsToken, r.createForm(id), &upid)
	return upid, err
}
