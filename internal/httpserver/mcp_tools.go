package httpserver

// Strumenti MCP. Ognuno passa dagli stessi percorsi della UI (execBatch, policy, coda di approvazione, audit):
// il modello propone, il backend decide.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/docker"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/users"
)

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func prop(typ, desc string) map[string]any { return map[string]any{"type": typ, "description": desc} }

func schema(required []string, props map[string]any) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

var (
	pHost      = prop("string", "Host name (or numeric id) from list_hosts")
	pCommand   = prop("string", "Shell command")
	pTimeout   = prop("integer", "Timeout in seconds (default 60, max 600)")
	pLimit     = prop("integer", "How many entries to return")
	pContainer = prop("string", "Container name or id")
	pPath      = prop("string", "Absolute path on the host, e.g. /etc/nginx")
)

var mcpTools = []mcpTool{
	{"list_hosts", "List the servers OpsGate can reach: id, name, address, group, tags and profile (trusted/restricted).", schema(nil, map[string]any{})},
	{"check_command", "Dry run: say how a command would be handled (read/write/root/destructive/forbidden) without running it.", schema([]string{"command"}, map[string]any{"command": pCommand})},
	{"run_command", "Run a command on one host. May return status pending_approval: do not retry, use get_job.", schema([]string{"host", "command"}, map[string]any{"host": pHost, "command": pCommand, "timeout_seconds": pTimeout})},
	{"run_on_hosts", "Run the same command on several hosts in parallel; each host has its own result.", schema([]string{"hosts", "command"}, map[string]any{"hosts": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Host names or ids"}, "command": pCommand, "timeout_seconds": pTimeout})},
	{"host_stats", "Uptime, memory and disk usage of a host (read-only).", schema([]string{"host"}, map[string]any{"host": pHost})},
	{"get_job", "State of an approval request (pending, running, executed, denied, expired) and, once run, its result.", schema([]string{"job_id"}, map[string]any{"job_id": prop("integer", "approval_id returned by run_command")})},
	{"list_pending_approvals", "Commands waiting for a person to approve them.", schema(nil, map[string]any{})},
	{"get_logs", "Most recent commands run on a host, with their output.", schema([]string{"host"}, map[string]any{"host": pHost, "limit": pLimit})},
	{"list_dir", "List a directory on a host over SFTP (read-only).", schema([]string{"host", "path"}, map[string]any{"host": pHost, "path": pPath})},
	{"read_file", "Read a small text file (up to 256 KB) on a host over SFTP (read-only).", schema([]string{"host", "path"}, map[string]any{"host": pHost, "path": pPath})},
	{"write_file", "Create a new text file. Fails if it exists, unless overwrite is true: replacing needs privileged level (runs immediately on trusted hosts unless the path is sensitive; waits for approval on restricted hosts or sensitive paths). Creating needs exec level (restricted hosts wait for approval).", schema([]string{"host", "path", "content"}, map[string]any{"host": pHost, "path": pPath, "content": prop("string", "File content (up to ~60 KB)"), "overwrite": prop("boolean", "Replace the file if it exists (needs privileged level)")})},
	{"make_dir", "Create a directory on a host. Needs exec level; restricted hosts need approval.", schema([]string{"host", "path"}, map[string]any{"host": pHost, "path": pPath})},
	{"rename_path", "Rename or move a file/directory (fails if the destination exists). Needs exec level; restricted hosts need approval.", schema([]string{"host", "path", "to"}, map[string]any{"host": pHost, "path": pPath, "to": prop("string", "New absolute path")})},
	{"delete_path", "Delete a file or a directory (recursive=true also deletes everything inside it). Always needs human approval (returns pending_approval: do not retry, use get_job). Needs privileged level.", schema([]string{"host", "path"}, map[string]any{"host": pHost, "path": pPath, "recursive": prop("boolean", "Delete a non-empty directory with all its contents")})},
	{"list_containers", "Docker containers, stacks (compose projects), images and volumes with state and CPU/memory, on every host or on one (read-only).", schema(nil, map[string]any{"host": prop("string", "Host name or id; omit for all hosts")})},
	{"container_logs", "Last log lines of a Docker container (read-only).", schema([]string{"host", "container"}, map[string]any{"host": pHost, "container": pContainer, "tail": prop("integer", "Lines to return (default 200, max 1000)")})},
	{"container_action", "Start, stop, restart or kill a container. start needs exec level; stop, restart and kill need privileged level. kill (SIGKILL, for a container that does not stop) always waits for human approval. On trusted hosts the others run immediately; on restricted hosts they wait for human approval (pending_approval: do not retry, use get_job).", schema([]string{"host", "container", "action"}, map[string]any{"host": pHost, "container": pContainer, "action": prop("string", "start, stop, restart or kill")})},
	{"pve_overview", "Proxmox VE (read-only): without a server, lists the registered servers; with a server name/id, returns its nodes, VMs, containers (LXC) and storage with status, CPU, memory and disk; with server=\"all\", returns every registered cluster in one call.", schema(nil, map[string]any{"server": prop("string", "Server name, numeric id, or \"all\" for every cluster")})},
	{"pve_media", "Proxmox VE (read-only): the ISO images and container templates available on the storages, with name, storage, node and size.", schema([]string{"server"}, map[string]any{"server": prop("string", "Server name or id")})},
	{"pve_networks", "Proxmox VE (read-only): the bridges of every node and the SDN networks a network card can be attached to, with type, VLAN awareness and addresses. Use these names for the bridge option of pve_create and pve_action config.", schema([]string{"server"}, map[string]any{"server": prop("string", "Server name or id")})},
	{"pve_guest_config", "Proxmox VE (read-only): the current configuration of one VM or container: vCPUs, sockets, RAM, swap, CPU type, flags, hidden, hv_vendor_id, machine, viommu, BIOS, OS type, start at boot, guest agent, tags, description, every disk or container volume (rootfs, mp*) and every network card (model, MAC, bridge, VLAN, firewall, IP).", schema([]string{"server", "vmid"}, map[string]any{"server": prop("string", "Server name or id"), "vmid": prop("integer", "VM or container id (from pve_overview)")})},
	{"pve_stats", "Proxmox VE (read-only): history of CPU, memory, network and disk of a VM/container (vmid) or of a node (node), as samples over a timeframe.", schema([]string{"server"}, map[string]any{"server": prop("string", "Server name or id"), "vmid": prop("integer", "VM or container id; omit to read a node"), "node": prop("string", "Node name, when vmid is omitted"), "timeframe": prop("string", "hour (default), day, week, month or year")})},
	{"pve_backups", "Proxmox VE (read-only): the backup files (vzdump) on the storages, newest first, with the VM they belong to.", schema([]string{"server"}, map[string]any{"server": prop("string", "Server name or id")})},
	{"pve_task_status", "Proxmox VE (read-only): live status (running/stopped, exitstatus) and log lines of a Proxmox task UPID returned by an approved action.", schema([]string{"server", "upid"}, map[string]any{"server": prop("string", "Server name or id"), "upid": prop("string", "Proxmox task UPID (UPID:...)")})},
	{"pve_snapshots", "Proxmox VE (read-only): list snapshots of a VM or container.", schema([]string{"server", "vmid"}, map[string]any{"server": prop("string", "Server name or id"), "vmid": prop("integer", "VM or container id (from pve_overview)")})},
	{"pve_action", "Start, shutdown, reboot, stop (forced), snapshot, rollback_snapshot, delete_snapshot, backup, clone, config (change vCPUs, RAM, name, network card or other options), move_disk (move a VM disk or container volume to another storage) or delete a Proxmox VM or container. Always waits for human approval (returns pending_approval: do not retry, use get_job). start, shutdown, reboot and backup need exec level; stop, snapshot, rollback_snapshot, delete_snapshot, clone, config, move_disk and delete need privileged level. rollback_snapshot and delete_snapshot take snap_name (from pve_snapshots). config takes any of cores, memory_mb, new_name and the options of pve_create that can change on an existing guest: bridge, vlan, firewall, nic_model (a VM) and net (which card, default net0), sockets, cpu_type, cpu_flags, cpu_hidden, hv_vendor_id, machine (pc, q35, pc-q35-9.0...), viommu (intel, virtio), agent (a VM), swap_mb (a container), onboot, tags, description, protection, nameserver, searchdomain, vcpus, hotplug, tablet, vga, cpu_limit, cpu_units, balloon_mb, numa; container: startup_order, startup_up, startup_down, timezone, tty, cmode, mount_points (to ADD mount points, or with slot e.g. mp0 to REPLACE an existing one). extra_disks adds disks to a VM (or with slot e.g. scsi0 REPLACES an existing disk; Proxmox keeps the old one as unused); each disk takes storage, size_gb, optional bus, format, cache, discard, no_backup. extra_nics adds cards to a VM or container (container cards take bridge, optional ip, gateway, vlan, firewall, mac, rate, mtu). remove takes a list to take away: a disk, mount point or card key such as scsi1, mp0 or net1 (disks/mount points are only detached as unused), or a setting to clear: cpu_flags, hv_vendor_id, machine, viommu, tags, description, vga, nameserver, searchdomain, hotplug, vcpus, timezone, cpu_limit, cpu_units, balloon_mb, startup. move_disk moves an existing VM disk (scsi0, virtio0, efidisk0, tpmstate0...) or container volume (rootfs, mp0...) to storage, with optional disk_format (VM on file storage) and delete_source (default false: keeps original as unused). What is omitted stays as it is (read it with pve_guest_config); the MAC address of a card and the other CPU/machine options are kept. delete removes the guest and its disks for good: it needs confirm set to the guest's exact name and the guest must already be stopped; existing backups are kept. backup needs storage (one that holds backups, see pve_overview) and optional mode (snapshot, suspend, stop); clone is always a full copy and takes optional new_name, new_id (default: next free), node (target node) and storage.", schema([]string{"server", "vmid", "action"}, map[string]any{"server": prop("string", "Server name or id"), "vmid": prop("integer", "VM or container id (from pve_overview)"), "action": prop("string", "start, shutdown, reboot, stop, snapshot, rollback_snapshot, delete_snapshot, backup, clone, config, move_disk or delete"), "snap_name": prop("string", "snapshot (optional custom name), rollback_snapshot, delete_snapshot: snapshot name"), "cores": prop("integer", "config: new vCPU count"), "bridge": prop("string", "config: move the card to this bridge or SDN network (see pve_networks)"), "vlan": prop("integer", "config: VLAN tag of the card, 0 removes it"), "firewall": prop("boolean", "config: firewall on the card"), "nic_model": prop("string", "config, VM: a card model, as in pve_create (virtio, e1000, e1000e, rtl8139, vmxnet3...)"), "net": prop("string", "config: which card, net0 (default) to net31"), "sockets": prop("integer", "config, VM: CPU sockets"), "cpu_type": prop("string", "config, VM: CPU type, as in pve_create"), "cpu_hidden": prop("boolean", "config, VM: hide KVM hypervisor signature"), "hv_vendor_id": prop("string", "config, VM: Hyper-V vendor ID (1-12 chars)"), "machine": prop("string", "config, VM: pc, q35, or a version such as pc-q35-9.0"), "viommu": prop("string", "config, VM: intel (q35 only) or virtio"), "agent": prop("boolean", "config, VM: QEMU guest agent"), "swap_mb": prop("integer", "config, container: swap in MB"), "onboot": prop("boolean", "config: start with the node"), "tags": prop("string", "config: tags separated by semicolons"), "description": prop("string", "config: note"), "memory_mb": prop("integer", "config: new RAM in MB"), "disk": prop("string", "move_disk: disk or volume key (e.g. scsi0, efidisk0, rootfs, mp0)"), "disk_format": prop("string", "move_disk, VM on file storage: raw, qcow2 or vmdk"), "delete_source": prop("boolean", "move_disk: delete the original disk after moving (default false keeps it as unused)"), "confirm": prop("string", "delete: the guest's exact name"), "storage": prop("string", "backup: where to save it; clone: where to put the disks; move_disk: target storage"), "mode": prop("string", "backup: snapshot (default), suspend or stop"), "new_name": prop("string", "clone: name of the copy"), "new_id": prop("integer", "clone: id of the copy; omit for the next free one"), "node": prop("string", "clone: target node; omit for the same node")})},
	{"pve_create", "Create a Proxmox VM (kind qemu: one disk, one network card, optional ISO to install from) or an unprivileged LXC container (kind lxc: needs a template from pve_media; DHCP unless ip is given). Always waits for human approval (returns pending_approval: do not retry, use get_job). Needs privileged level. Pick node, storage and image from pve_overview and pve_media, and the bridge from pve_networks. Every option is optional; what is not given is the Proxmox default. More hardware: pool (must exist, see pve_overview pools), vga (std, cirrus, vmware, qxl, qxl2-4, virtio, virtio-gl, serial0-3, none), scsi_controller (virtio-scsi-single default, virtio-scsi-pci, lsi, lsi53c810, megasas, pvscsi), machine (pc, q35, or a version such as pc-q35-9.0 or pc-i440fx-9.0), viommu (intel on q35, or virtio), balloon_mb (minimum memory, 0 = no ballooning), cpu_limit, cpu_units, numa. The first disk is disk_gb/storage/disk_bus plus disk_format (raw, qcow2, vmdk; directory, NFS or CIFS storage only), disk_cache (none, writethrough, writeback, directsync, unsafe), async_io (io_uring, native, threads), iothread, ssd, discard, no_backup (backup=0), mbps_rd, mbps_wr; more disks go in extra_disks, a list of {size_gb, storage, bus (scsi, virtio, sata, ide), format, cache, async_io, iothread, discard, ssd, no_backup, mbps_rd, mbps_wr}. On ide the install media (ide2) and the cloud-init drive (ide0) take a slot each. The first card is bridge/nic_model/vlan/firewall plus mac (empty = automatic), rate (MB/s) and mtu (VirtIO); more cards go in extra_nics, a list of {bridge, nic_model (VM), vlan, firewall, mac, rate, mtu, ip (container), gateway (container)}; no_net creates the guest without any network card. image may be cdrom for a VM to attach the node's physical CD/DVD drive. More settings, all optional: protection, nameserver (up to 3 IPs, space separated), searchdomain; VM: vcpus, hotplug (network,disk,usb,cpu,memory,cloudinit), tablet, rng with rng_source (/dev/urandom default, /dev/random, /dev/hwrng), watchdog (i6300esb or ib700) with watchdog_action (reset default, shutdown, poweroff, pause, debug, none), cpu_flags (a list of strings like +aes or -md-clear; needs cpu_type; allowed: aes, md-clear, pcid, spec-ctrl, ssbd, ibpb, virt-ssbd, amd-ssbd, amd-no-ssb, pdpe1gb, hv-tlbflush, hv-evmcs), cpu_hidden (hide KVM), hv_vendor_id (1-12 chars), efi_storage and tpm_storage (where the EFI disk and the TPM state go, default storage), cloudinit with ci_user, ssh_key, ip and gateway; container: startup_order with startup_up and startup_down, timezone, tty (0-6), cmode (tty, console, shell), mount_points, a list of {storage, size_gb, path, no_backup}. Not available: host device passthrough, kvm args, cloud-init password, VM startup order, CPU affinity and the container fuse, keyctl and mount features (Proxmox lets only root@pam set those).", schema([]string{"server", "kind", "node", "name", "cores", "memory_mb", "disk_gb", "storage"}, map[string]any{"server": prop("string", "Server name or id"), "kind": prop("string", "qemu (VM) or lxc (container)"), "node": prop("string", "Node to create it on"), "name": prop("string", "Name or hostname: letters, digits, dots, dashes"), "cores": prop("integer", "vCPUs, 1-128"), "memory_mb": prop("integer", "RAM in MB"), "disk_gb": prop("integer", "Disk size in GB"), "storage": prop("string", "Storage for the disk (content images for a VM, rootdir for a container)"), "image": prop("string", "VM: ISO volume id such as local:iso/debian.iso (optional). Container: template volume id such as local:vztmpl/debian-12.tar.zst (required)"), "bridge": prop("string", "Bridge or SDN network name from pve_networks, default vmbr0"), "ostype": prop("string", "VM only: l26 (default), l24, win11, win10, win8, win7, w2k8, wvista, w2k3, wxp, w2k, solaris or other"), "nic_model": prop("string", "VM only: virtio (default), e1000, e1000e, e1000-82540em, e1000-82544gc, e1000-82545em, i82551, i82557b, i82559er, ne2k_isa, ne2k_pci, pcnet, rtl8139 or vmxnet3"), "vlan": prop("integer", "VLAN tag of the network card, 1-4094"), "firewall": prop("boolean", "Enable the Proxmox firewall on the network card"), "ip": prop("string", "Container only: dhcp (default) or a static IPv4 address with prefix such as 10.0.0.5/24"), "gateway": prop("string", "Container only: IPv4 gateway, with a static ip"), "machine": prop("string", "VM only: pc (i440fx, default), q35, or a version such as pc-q35-9.0"), "viommu": prop("string", "VM only: intel (q35 only) or virtio"), "bios": prop("string", "VM only: seabios (default) or ovmf (UEFI, adds an EFI disk)"), "tpm": prop("boolean", "VM only: add a TPM 2.0 (Windows 11)"), "disk_bus": prop("string", "VM only: scsi (default), virtio, sata or ide"), "discard": prop("boolean", "VM only: pass TRIM through to the disk"), "no_backup": prop("boolean", "VM only: exclude the first disk from backups (backup=0)"), "cpu_type": prop("string", "VM only: x86-64-v2-AES (default in the form), x86-64-v2, v3, v4, host, max, kvm64, qemu64 or a named model such as Skylake-Server, Haswell, EPYC-Milan (the node's QEMU refuses the ones it lacks)"), "cpu_hidden": prop("boolean", "VM only: hide KVM hypervisor signature (hidden=1)"), "hv_vendor_id": prop("string", "VM only: Hyper-V vendor ID (1-12 chars)"), "sockets": prop("integer", "VM only: CPU sockets, 1-16"), "agent": prop("boolean", "VM only: enable the QEMU guest agent"), "swap_mb": prop("integer", "Container only: swap in MB"), "nesting": prop("boolean", "Container only: allow running containers inside (Docker)"), "onboot": prop("boolean", "Start with the node"), "start": prop("boolean", "Start it once created"), "tags": prop("string", "Tags, separated by semicolons or commas"), "description": prop("string", "Free text note, up to 1000 characters"), "ssh_key": prop("string", "Container only: one OpenSSH public key allowed to log in as root"), "new_id": prop("integer", "Id of the new guest; omit for the next free one")})},
	{"k8s_overview", "Kubernetes (read-only): without a cluster, lists the registered clusters; with one, its nodes, namespaces and pods.", schema(nil, map[string]any{"cluster": prop("string", "Cluster name or id from the list")})},
	{"list_backup_jobs", "List configured backup jobs (PostgreSQL, MySQL, Docker volumes, directories) with target, schedules, retention, encryption and last backup/verification status (read-only).", schema(nil, map[string]any{})},
	{"list_backups", "List executed backup runs (archive size, SHA-256, encryption, status and latest restore-verification outcome). Filter optionally by job name or id (read-only).", schema(nil, map[string]any{"job": prop("string", "Backup job name or id (optional)"), "limit": pLimit})},
	{"get_backup_verifications", "Get automated restore-verification reports (checksum, isolated Docker restore and check query/file check outcomes). Filter optionally by job or run_id (read-only).", schema(nil, map[string]any{"job": prop("string", "Backup job name or id (optional)"), "run_id": prop("integer", "Specific backup run id (optional)"), "limit": pLimit})},
	{"run_backup", "Run a configured backup job now and store the (encrypted) archive on its target. Needs exec level.", schema([]string{"job"}, map[string]any{"job": prop("string", "Backup job name or id from list_backup_jobs")})},
	{"verify_backup", "Launch an automated restore verification on the job's dedicated Docker host (decrypts archive, checks SHA-256, restores into an isolated --network none container, runs integrity check and returns the full report). Pass run_id or job (verifies latest successful run). Needs exec level.", schema(nil, map[string]any{"job": prop("string", "Backup job name or id (verifies latest successful backup)"), "run_id": prop("integer", "Specific backup run id from list_backups")})},
	{"fleet_overview", "Fleet-wide monitoring summary (read-only): all monitored targets (hosts with the agent, SNMP devices/NAS, node_exporter) with latest CPU, RAM, disk, load, network and status, service checks, firing alerts and backup counts.", schema(nil, map[string]any{})},
	{"metric_history", "Historical metric samples (CPU, RAM, disk, load, network, uptime) for a monitored target over a timeframe (read-only).", schema([]string{"target"}, map[string]any{"target": prop("string", "Monitor target name, host name or numeric id (from fleet_overview)"), "timeframe": prop("string", "1h (default), 6h, 24h, 7d or 30d")})},
	{"recent_errors", "Consolidated recent infrastructure problems (read-only): firing alerts, unreachable monitoring targets, down HTTP/TCP service checks, failed commands and failed backups.", schema(nil, map[string]any{"limit": pLimit})},
	{"list_services", "Configured HTTP/TCP service checks and discovered systemd units + listening TCP ports from the hosts with the agent (read-only).", schema(nil, map[string]any{"target": prop("string", "Optional target or host name/id for full systemd unit and port list")})},
	{"list_alerts", "Alert rules (thresholds, current state) and recent alert firing/resolved events with delivery outcomes (read-only).", schema(nil, map[string]any{"status": prop("string", "Optional filter: firing or resolved"), "limit": pLimit})},
	{"audit_recent", "Most recent entries of the audit log.", schema(nil, map[string]any{"limit": pLimit})},
}

// Questi strumenti scrivono già un proprio audit (command.exec, file.*): niente voce generica in più.
var execTools = map[string]bool{"run_command": true, "run_on_hosts": true, "host_stats": true,
	"list_dir": true, "read_file": true, "write_file": true, "make_dir": true, "rename_path": true, "delete_path": true,
	"list_containers": true, "container_logs": true, "container_action": true}

// fileTools traduce lo strumento nell'operazione su file.
var fileTools = map[string]string{"list_dir": "list", "read_file": "read", "write_file": "write", "make_dir": "mkdir", "rename_path": "rename", "delete_path": "delete"}

const statsCommand = "uptime; free -m; df -h"

func toolOut(text string, isErr bool) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": isErr}
}

func (s *Server) callTool(w http.ResponseWriter, r *http.Request, c mcpCaller, name string, raw json.RawMessage) map[string]any {
	text, isErr := s.invokeTool(w, r, c, name, raw)
	return toolOut(text, isErr)
}

// invokeTool è il registro unico degli strumenti: lo usano il server MCP e la chat integrata.
func (s *Server) invokeTool(w http.ResponseWriter, r *http.Request, c mcpCaller, name string, raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	if !canUseTool(c.user, name) {
		s.record(r, c.user, "access.denied", name, audit.OutcomeDenied, map[string]any{"via": c.via(), "reason": "section not allowed for the directory groups of this person"})
		return "your group has no access to this section of OpsGate", true
	}
	out, err := s.runTool(w, r, c, name, raw)
	if !execTools[name] {
		outcome, detail := audit.OutcomeOK, map[string]any{"via": c.via()}
		if err != nil {
			outcome, detail["error"] = audit.OutcomeError, err.Error()
		}
		s.record(r, c.user, "mcp."+name, "", outcome, detail)
	}
	if err != nil {
		return err.Error(), true
	}
	b, _ := json.Marshal(out)
	return string(b), false
}

func (s *Server) runTool(w http.ResponseWriter, r *http.Request, c mcpCaller, name string, raw json.RawMessage) (any, error) {
	ctx := r.Context()
	var a struct {
		Host           string   `json:"host"`
		Hosts          []string `json:"hosts"`
		Command        string   `json:"command"`
		TimeoutSeconds int      `json:"timeout_seconds"`
		JobID          int64    `json:"job_id"`
		Limit          int      `json:"limit"`
		Path           string   `json:"path"`
		To             string   `json:"to"`
		Content        string   `json:"content"`
		Overwrite      bool     `json:"overwrite"`
		Recursive      bool     `json:"recursive"`
		Container      string   `json:"container"`
		Action         string   `json:"action"`
		Tail           int      `json:"tail"`
		Cluster        string   `json:"cluster"`
		Server         string   `json:"server"`
		UPID           string   `json:"upid"`
		VMID           int      `json:"vmid"`
		Node           string   `json:"node"`
		Timeframe      string   `json:"timeframe"`
		Job            string   `json:"job"`
		RunID          int64    `json:"run_id"`
		Target         string   `json:"target"`
		Status         string   `json:"status"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	limit := 10
	if a.Limit > 0 {
		limit = min(a.Limit, 50)
	}

	if opName, ok := fileTools[name]; ok {
		ids, err := s.resolveHosts(r, c.user, []string{a.Host})
		if err != nil {
			return nil, err
		}
		h, err := s.hostFor(ctx, c.user, ids[0])
		if err != nil {
			return nil, errors.New("host not found")
		}
		return s.fileDo(ctx, r, c.user, h, fileOp{Op: opName, Path: a.Path, To: a.To, Overwrite: a.Overwrite, Recursive: a.Recursive}, fileOpts{via: c.via(), maxClass: c.maxClass, content: strings.NewReader(a.Content)})
	}

	switch name {
	case "list_hosts":
		hosts, err := s.hostsFor(ctx, c.user)
		if err != nil {
			return nil, errors.New("could not list hosts")
		}
		type view struct {
			ID      int64    `json:"id"`
			Name    string   `json:"name"`
			Address string   `json:"address"`
			Group   *string  `json:"group"`
			Profile string   `json:"profile"`
			Tags    []string `json:"tags"`
		}
		out := make([]view, len(hosts))
		for i, h := range hosts {
			out[i] = view{h.ID, h.Name, h.Address, h.GroupName, h.Profile, []string{}}
			for _, t := range h.Tags {
				out[i].Tags = append(out[i].Tags, t.Name)
			}
		}
		return out, nil

	case "check_command":
		class := policy.Classify(a.Command)
		how := func(profile string) string {
			return map[policy.Decision]string{policy.Allow: "runs immediately", policy.NeedsApproval: "needs human approval", policy.Deny: "forbidden"}[policy.Decide(profile, class)]
		}
		return map[string]any{"class": class.String(), "trusted_host": how(policy.ProfileTrusted), "restricted_host": how(policy.ProfileRestricted), "allowed_for_this_token": class <= c.maxClass}, nil

	case "run_command":
		return s.mcpExec(w, r, c, []string{a.Host}, a.Command, a.TimeoutSeconds)
	case "run_on_hosts":
		return s.mcpExec(w, r, c, a.Hosts, a.Command, a.TimeoutSeconds)
	case "host_stats":
		return s.mcpExec(w, r, c, []string{a.Host}, statsCommand, 30)

	case "list_containers":
		hostID := int64(0)
		if a.Host != "" {
			ids, err := s.resolveHosts(r, c.user, []string{a.Host})
			if err != nil {
				return nil, err
			}
			hostID = ids[0]
		}
		return s.dockerOverview(w, r, c.user, c.via(), hostID, false)
	case "container_logs":
		cmd, err := docker.LogsCommand(a.Container, a.Tail)
		if err != nil {
			return nil, err
		}
		return s.mcpExec(w, r, c, []string{a.Host}, cmd, 30)
	case "container_action":
		cmd, err := docker.ActionCommand(a.Action, a.Container)
		if err != nil {
			return nil, err
		}
		return s.mcpExec(w, r, c, []string{a.Host}, cmd, 60)
	case "k8s_overview":
		clusters, err := s.K8s.List(ctx)
		if err != nil {
			return nil, errors.New("could not list clusters")
		}
		if a.Cluster == "" {
			return clusters, nil
		}
		for _, cl := range clusters {
			if strings.EqualFold(cl.Name, a.Cluster) || strconv.FormatInt(cl.ID, 10) == a.Cluster {
				return s.k8sOverview(r, c.user, c.via(), cl.ID)
			}
		}
		return nil, fmt.Errorf("unknown cluster %q (call k8s_overview without arguments to list them)", a.Cluster)

	case "pve_overview":
		if a.Server == "" {
			return s.PVE.List(ctx)
		}
		if a.Server == "all" { // every cluster in one answer; an unreachable one carries its error
			return s.pveAll(r, c.user, c.via())
		}
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		return s.pveOverview(r, c.user, c.via(), id)

	case "pve_media":
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		return s.pveMediaFor(r, c.user, c.via(), id, false)

	case "pve_networks":
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		return s.pveNetworksFor(r, c.user, c.via(), id)

	case "pve_guest_config":
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		return s.pveGuestConfigFor(r, c.user, c.via(), id, a.VMID)

	case "pve_backups":
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		return s.pveMediaFor(r, c.user, c.via(), id, true)

	case "pve_task_status":
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		return s.pveTaskStatusFor(r, c.user, c.via(), id, a.UPID)

	case "pve_snapshots":
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		return s.pveSnapshotsFor(r, c.user, c.via(), id, a.VMID)

	case "pve_stats":
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		if a.VMID == 0 && a.Node == "" {
			return nil, errors.New("give vmid or node")
		}
		return s.pveStatsFor(r, c.user, c.via(), id, a.VMID, a.Node, a.Timeframe)

	case "pve_action", "pve_create":
		id, err := s.pveServerArg(ctx, a.Server)
		if err != nil {
			return nil, err
		}
		var req pve.Request // the argument names are the Request's JSON names
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
		if name == "pve_create" {
			req.Action = "create"
		}
		return s.pveQueue(r, c.user, c.via(), c.maxClass, id, req)

	case "get_job":
		if c.user.Role == users.RoleReadonly {
			return nil, errors.New("approval queue requires operator or admin role")
		}
		ap, err := s.Approvals.Get(ctx, a.JobID)
		if errors.Is(err, approvals.ErrNotFound) {
			return nil, errors.New("job not found")
		}
		if err == nil && c.user.Role != users.RoleAdmin && ap.UserID != c.user.ID {
			return nil, errors.New("job not found")
		}
		return ap, err

	case "list_pending_approvals":
		if c.user.Role == users.RoleReadonly {
			return nil, errors.New("approval queue requires operator or admin role")
		}
		list, err := s.Approvals.List(ctx, 50)
		if err != nil {
			return nil, errors.New("could not list approvals")
		}
		pending := []approvals.Approval{}
		for _, ap := range list {
			if ap.Status == approvals.StatusPending && (c.user.Role == users.RoleAdmin || ap.UserID == c.user.ID) {
				pending = append(pending, ap)
			}
		}
		return pending, nil

	case "get_logs":
		ids, err := s.resolveHosts(r, c.user, []string{a.Host})
		if err != nil {
			return nil, err
		}
		list, err := s.Runs.ListByHost(ctx, ids[0], limit)
		if err != nil {
			return nil, errors.New("could not read logs")
		}
		for i := range list {
			list[i].Stdout, list[i].Stderr = clip(list[i].Stdout, 2000), clip(list[i].Stderr, 2000)
		}
		return list, nil

	case "list_backup_jobs", "list_backups", "get_backup_verifications", "run_backup", "verify_backup":
		return s.mcpBackupTool(w, r, c, name, a.Job, a.RunID, limit)

	case "fleet_overview", "metric_history", "recent_errors", "list_services", "list_alerts":
		ref := a.Target
		if ref == "" {
			ref = a.Host
		}
		return s.mcpMonitorTool(ctx, c.user, name, ref, a.Timeframe, a.Status, limit)

	case "audit_recent":
		return s.auditFor(ctx, c.user, audit.Filter{Limit: limit})
	}
	return nil, fmt.Errorf("unknown tool %q", name)
}

// resolveHosts traduce nomi (o id) di host negli id dell'inventario.
func (s *Server) resolveHosts(r *http.Request, u *users.User, refs []string) ([]int64, error) {
	hosts, err := s.hostsFor(r.Context(), u)
	if err != nil {
		return nil, errors.New("could not list hosts")
	}
	ids := make([]int64, 0, len(refs))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		found := false
		for _, h := range hosts {
			if strings.EqualFold(h.Name, ref) || strconv.FormatInt(h.ID, 10) == ref {
				ids, found = append(ids, h.ID), true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown host %q (use list_hosts)", ref)
		}
	}
	return ids, nil
}

func (s *Server) mcpExec(w http.ResponseWriter, r *http.Request, c mcpCaller, refs []string, command string, timeoutSec int) (any, error) {
	switch {
	case len(refs) == 0 || len(refs) > maxExecHosts:
		return nil, fmt.Errorf("hosts must contain 1-%d entries", maxExecHosts)
	case command == "" || len(command) > maxCommandLen:
		return nil, fmt.Errorf("command must be 1-%d characters", maxCommandLen)
	}
	if timeoutSec == 0 {
		timeoutSec = defaultTimeout
	}
	if timeoutSec < 1 || timeoutSec > maxTimeout {
		return nil, fmt.Errorf("timeout_seconds must be 1-%d", maxTimeout)
	}
	ids, err := s.resolveHosts(r, c.user, refs)
	if err != nil {
		return nil, err
	}
	timeout := time.Duration(timeoutSec) * time.Second
	extendWriteDeadline(w, timeout)
	batch, class, results := s.execBatch(r, c.user, ids, command, timeout, execOpts{via: c.via(), maxClass: c.maxClass})
	return map[string]any{"batch_id": batch, "class": class.String(), "results": results}, nil
}
