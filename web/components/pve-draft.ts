import type { PveBridge, PveOverview, PveStorage } from "@/lib/api";

// The state of the "new guest" wizard and its conversion to the API's request. Numbers are kept as text while the person
// types, so an empty box means "not set" (the Proxmox default) and not 0.

export type DiskDraft = {
  storage: string;
  size: number;
  bus: "scsi" | "virtio" | "sata" | "ide";
  format: string; // "" = the storage's default; only on directory, NFS and CIFS storage
  cache: string;
  asyncIo: string; // "" = Proxmox's default
  iothread: boolean;
  discard: boolean;
  ssd: boolean;
  noBackup: boolean;
  mbpsRd: string;
  mbpsWr: string;
};

export type CardDraft = {
  bridge: string;
  model: string;
  vlan: string;
  firewall: boolean;
  mac: string;
  rate: string;
  mtu: string;
  ip: string;
  gateway: string;
};

export type Draft = {
  kind: "qemu" | "lxc";
  node: string;
  vmid: string;
  name: string;
  pool: string;
  tags: string;
  onboot: boolean;
  description: string;
  start: boolean;
  // OS (VM) or template (container)
  media: "iso" | "cdrom" | "none";
  image: string;
  family: string;
  ostype: string;
  sshKey: string;
  nesting: boolean;
  // System (VM)
  machine: string;
  machineVersion: string;
  viommu: string;
  bios: string;
  tpm: boolean;
  vga: string;
  scsi: string;
  agent: boolean;
  disks: DiskDraft[];
  // CPU and memory
  sockets: number;
  cores: number;
  cpuType: string;
  cpuFlags: string[]; // "+aes", "-md-clear"
  cpuHidden: boolean;
  hvVendorId: string;
  efiStorage: string; // "" = the first disk's
  tpmStorage: string;
  cpuLimit: string;
  cpuUnits: string;
  numa: boolean;
  memory: number;
  balloon: string;
  swap: string;
  // Network
  noNet: boolean;
  cards: CardDraft[];
  ip: string;
  gateway: string;
  x: Extra;
};

// The less common settings (internal/pve/more.go). Startup order is for containers only, the rest of the second block for VMs.
export type Extra = {
  protection: boolean; nameserver: string; searchdomain: string;
  startOrder: string; startUp: string; startDown: string;
  vcpus: string; hotplug: string[]; tablet: boolean; rng: boolean; rngSource: string; watchdog: string; wdAction: string; cloudinit: boolean; ciUser: string;
  timezone: string; tty: string; cmode: string; mps: { storage: string; size: number; path: string; noBackup: boolean }[];
};

export const VIOMMUS: [string, string][] = [
  ["", "Default (none)"],
  ["intel", "Intel (q35 only)"],
  ["virtio", "VirtIO"],
];
export const MACHINE_VERSIONS = ["9.2", "9.0", "8.1", "8.0", "7.2", "6.2"];

export const HOTPLUGS = ["network", "disk", "usb", "cpu", "memory", "cloudinit"];
export const WATCHDOGS = ["i6300esb", "ib700"];
export const WD_ACTIONS: [string, string][] = [
  ["", "Reset the guest"],
  ["shutdown", "Shut it down cleanly"],
  ["poweroff", "Power it off"],
  ["pause", "Pause it"],
  ["debug", "Print a debug message"],
  ["none", "Do nothing"],
];
export const RNG_SOURCES: [string, string][] = [
  ["", "/dev/urandom (recommended)"],
  ["/dev/random", "/dev/random (can stall the host)"],
  ["/dev/hwrng", "/dev/hwrng (a hardware generator)"],
];
export const ASYNC_IOS: [string, string][] = [
  ["", "Default (io_uring)"],
  ["native", "native"],
  ["threads", "threads"],
];
// The flags a CPU type can switch on (+) or off (-); see internal/pve/options.go.
export const CPU_FLAGS = ["aes", "md-clear", "pcid", "spec-ctrl", "ssbd", "ibpb", "virt-ssbd", "amd-ssbd", "amd-no-ssb", "pdpe1gb", "hv-tlbflush", "hv-evmcs"];

export const OS_FAMILIES: Record<string, { label: string; versions: [string, string][] }> = {
  linux: { label: "Linux", versions: [["l26", "6.x – 2.6 kernel"], ["l24", "2.4 kernel"]] },
  windows: {
    label: "Microsoft Windows",
    versions: [
      ["win11", "11 / Server 2022 and later"],
      ["win10", "10 / Server 2016–2019"],
      ["win8", "8.x / Server 2012"],
      ["win7", "7 / Server 2008 R2"],
      ["w2k8", "Server 2008"],
      ["wvista", "Vista"],
      ["w2k3", "Server 2003"],
      ["wxp", "XP"],
      ["w2k", "2000"],
    ],
  },
  solaris: { label: "Solaris", versions: [["solaris", "Solaris / OpenIndiana"]] },
  other: { label: "Other", versions: [["other", "Other"]] },
};

export const VGA_TYPES: [string, string][] = [
  ["", "Default"],
  ["std", "Standard VGA"],
  ["virtio", "VirtIO-GPU"],
  ["virtio-gl", "VirtIO-GPU with 3D (VirGL)"],
  ["qxl", "SPICE (QXL)"],
  ["qxl2", "SPICE, 2 displays"],
  ["qxl3", "SPICE, 3 displays"],
  ["qxl4", "SPICE, 4 displays"],
  ["vmware", "VMware compatible"],
  ["cirrus", "Cirrus (old systems)"],
  ["serial0", "Serial terminal 0"],
  ["serial1", "Serial terminal 1"],
  ["serial2", "Serial terminal 2"],
  ["serial3", "Serial terminal 3"],
  ["none", "None"],
];

export const SCSI_CONTROLLERS: [string, string][] = [
  ["virtio-scsi-single", "VirtIO SCSI single (recommended)"],
  ["virtio-scsi-pci", "VirtIO SCSI"],
  ["lsi", "LSI 53C895A"],
  ["lsi53c810", "LSI 53C810"],
  ["megasas", "MegaRAID SAS 8708EM2"],
  ["pvscsi", "VMware PVSCSI"],
];

// The CPU models of Proxmox 8, as in internal/pve/options.go. One that the node's QEMU lacks is refused by Proxmox itself.
export const CPU_GROUPS: [string, string[]][] = [
  ["Recommended", ["x86-64-v2-AES", "x86-64-v2", "x86-64-v3", "x86-64-v4", "host", "max"]],
  ["Generic QEMU", ["kvm64", "kvm32", "qemu64", "qemu32"]],
  ["Intel", ["Nehalem", "Westmere", "SandyBridge", "IvyBridge", "Haswell", "Broadwell", "Skylake-Client", "Skylake-Server", "Cascadelake-Server", "Cooperlake", "Icelake-Client", "Icelake-Server", "SapphireRapids", "GraniteRapids"]],
  ["AMD", ["EPYC", "EPYC-IBPB", "EPYC-Rome", "EPYC-Milan", "Opteron_G1", "Opteron_G2", "Opteron_G3", "Opteron_G4", "Opteron_G5", "phenom"]],
  ["Old", ["Conroe", "Penryn", "core2duo", "coreduo", "athlon", "pentium", "pentium2", "pentium3", "486"]],
];
export const CPU_TYPES = CPU_GROUPS.flatMap(([, l]) => l);
export const NIC_MODELS = ["virtio", "e1000", "e1000e", "e1000-82540em", "e1000-82544gc", "e1000-82545em", "i82551", "i82557b", "i82559er", "ne2k_isa", "ne2k_pci", "pcnet", "rtl8139", "vmxnet3"];
export const DISK_CACHES = ["none", "writethrough", "writeback", "directsync", "unsafe"];

const FILE_STORAGES = ["dir", "nfs", "cifs", "glusterfs", "cephfs"];

// A storage can be used on a node if it is shared or lives on that node, is available, and holds this kind of content.
export function storagesFor(ov: PveOverview, node: string, content: string): PveStorage[] {
  const seen = new Set<string>();
  return ov.storage.filter((s) => {
    const ok = s.status === "available" && s.content.includes(content) && (s.shared || s.node === node);
    if (!ok || seen.has(s.name)) return false;
    seen.add(s.name);
    return true;
  });
}

export const isFileStorage = (ov: PveOverview, name: string) =>
  ov.storage.some((s) => s.name === name && FILE_STORAGES.includes(s.type));

// IO threads exist on VirtIO disks, and on SCSI disks only with the "single" controller; SSD emulation is for SCSI and SATA.
export const ioThreadOk = (d: DiskDraft, scsi: string) => d.bus === "virtio" || (d.bus === "scsi" && scsi === "virtio-scsi-single");
export const ssdOk = (d: DiskDraft) => d.bus !== "virtio";

// The ide slots a new VM keeps for the install media (ide2) and the cloud-init drive (ide0).
export const reservedSlots = (d: Draft): string[] => [
  ...(d.media === "cdrom" || (d.media === "iso" && d.image) ? ["ide2"] : []),
  ...(d.x.cloudinit ? ["ide0"] : []),
];

// The names Proxmox will give the disks: scsi0, scsi1, sata0, ide1...
export function diskNames(disks: DiskDraft[], reserved: string[] = []): string[] {
  const used = new Set(reserved);
  return disks.map((d) => {
    for (let i = 0; ; i++) {
      const k = d.bus + i;
      if (!used.has(k)) return used.add(k) && k;
    }
  });
}

export const newDisk = (storage: string, size: number): DiskDraft => ({
  storage, size, bus: "scsi", format: "", cache: "", asyncIo: "", iothread: true, discard: false, ssd: false, noBackup: false, mbpsRd: "", mbpsWr: "",
});

export const newCard = (bridge: string, firewall = true): CardDraft => ({
  bridge, model: "virtio", vlan: "", firewall, mac: "", rate: "", mtu: "", ip: "", gateway: "",
});

// The bridge a new card is plugged into: vmbr0 if the node has it, else the first network of the node.
export function defaultBridge(bridges: PveBridge[], node: string): string {
  const here = bridges.filter((b) => b.node === node || b.node === "");
  return (here.find((b) => b.name === "vmbr0") ?? here[0])?.name ?? "vmbr0";
}

export function newDraft(ov: PveOverview, node: string, bridge: string): Draft {
  return {
    kind: "qemu", node, vmid: "", name: "", pool: "", tags: "", onboot: false, description: "", start: false,
    media: "iso", image: "", family: "linux", ostype: "l26", sshKey: "", nesting: false,
    machine: "", machineVersion: "", viommu: "", bios: "", tpm: false, vga: "", scsi: "virtio-scsi-single", agent: false,
    disks: [newDisk(storagesFor(ov, node, "images")[0]?.name ?? "", 32)],
    sockets: 1, cores: 2, cpuType: "x86-64-v2-AES", cpuFlags: [], cpuHidden: false, hvVendorId: "", efiStorage: "", tpmStorage: "", cpuLimit: "", cpuUnits: "", numa: false,
    memory: 2048, balloon: "", swap: "",
    noNet: false, cards: [newCard(bridge)], ip: "", gateway: "",
    x: {
      protection: false, nameserver: "", searchdomain: "", startOrder: "", startUp: "", startDown: "",
      vcpus: "", hotplug: [], tablet: true, rng: false, rngSource: "", watchdog: "", wdAction: "", cloudinit: false, ciUser: "",
      timezone: "", tty: "", cmode: "", mps: [],
    },
  };
}

const num = (s: string) => (s.trim() ? Number(s) : undefined);
const on = (b: boolean) => (b ? true : undefined);

// The request the API takes. The first disk and the first card are flat fields, the others are lists (see internal/pve/hardware.go).
export function toBody(d: Draft): Record<string, unknown> {
  const lxc = d.kind === "lxc";
  const [d0, ...more] = d.disks;
  const [c0, ...cards] = d.cards;
  const body: Record<string, unknown> = {
    kind: d.kind, node: d.node, name: d.name.trim(), new_id: num(d.vmid), pool: d.pool || undefined,
    tags: d.tags.trim() || undefined, description: d.description.trim() || undefined, onboot: on(d.onboot), start: on(d.start),
    cores: d.cores, memory_mb: d.memory, disk_gb: d0.size, storage: d0.storage,
    cpu_limit: num(d.cpuLimit), cpu_units: num(d.cpuUnits), no_net: on(d.noNet),
  };
  const x = d.x;
  const text = (s: string) => s.trim() || undefined;
  Object.assign(body, { protection: on(x.protection), nameserver: text(x.nameserver), searchdomain: text(x.searchdomain) });
  if (!d.noNet) {
    Object.assign(body, {
      bridge: c0.bridge, vlan: num(c0.vlan), firewall: on(c0.firewall), mac: c0.mac.trim() || undefined,
      rate: num(c0.rate), mtu: num(c0.mtu),
    });
  }
  if (lxc) {
    return Object.assign(body, {
      image: d.image, ssh_key: d.sshKey.trim() || undefined, nesting: on(d.nesting), swap_mb: num(d.swap),
      ip: d.noNet ? undefined : text(c0.ip), gateway: d.noNet ? undefined : text(c0.gateway),
      extra_nics: !d.noNet && cards.length
        ? cards.map((c) => ({
            bridge: c.bridge, vlan: num(c.vlan), firewall: on(c.firewall), mac: text(c.mac),
            rate: num(c.rate), mtu: num(c.mtu), ip: text(c.ip), gateway: text(c.gateway),
          }))
        : undefined,
      startup_order: num(x.startOrder), startup_up: num(x.startUp), startup_down: num(x.startDown),
      timezone: text(x.timezone), tty: num(x.tty), cmode: x.cmode || undefined,
      mount_points: x.mps.length ? x.mps.map((m) => ({ storage: m.storage, size_gb: m.size, path: m.path.trim(), no_backup: on(m.noBackup) })) : undefined,
    });
  }
  const disk = (x: DiskDraft) => ({
    format: x.format || undefined, cache: x.cache || undefined, async_io: x.asyncIo || undefined, iothread: on(x.iothread && ioThreadOk(x, d.scsi)),
    discard: on(x.discard), ssd: on(x.ssd && ssdOk(x)), no_backup: on(x.noBackup), mbps_rd: num(x.mbpsRd), mbps_wr: num(x.mbpsWr),
  });
  const ver = d.machineVersion.trim();
  const machine = ver ? (ver.startsWith("pc-") ? ver : `pc-${d.machine === "q35" ? "q35" : "i440fx"}-${ver}`) : d.machine || undefined;
  const first = disk(d0);
  return Object.assign(body, {
    image: d.media === "iso" ? d.image || undefined : d.media === "cdrom" ? "cdrom" : undefined,
    ostype: d.ostype, machine, viommu: d.viommu || undefined, bios: d.bios || undefined, tpm: on(d.tpm), vga: d.vga || undefined,
    scsi_controller: d.scsi, agent: on(d.agent), sockets: d.sockets, cpu_type: d.cpuType, numa: on(d.numa),
    balloon_mb: num(d.balloon), disk_bus: d0.bus, disk_format: first.format, disk_cache: first.cache, async_io: first.async_io, iothread: first.iothread,
    cpu_flags: d.cpuFlags.length ? d.cpuFlags : undefined, cpu_hidden: on(d.cpuHidden), hv_vendor_id: text(d.hvVendorId),
    efi_storage: d.bios === "ovmf" ? d.efiStorage || undefined : undefined,
    tpm_storage: d.tpm ? d.tpmStorage || undefined : undefined,
    rng_source: x.rng ? x.rngSource || undefined : undefined, watchdog_action: x.watchdog ? x.wdAction || undefined : undefined,
    ssd: first.ssd, discard: first.discard, no_backup: first.no_backup, mbps_rd: first.mbps_rd, mbps_wr: first.mbps_wr,
    vcpus: num(x.vcpus), hotplug: x.hotplug.length ? x.hotplug.join(",") : undefined, tablet: x.tablet ? undefined : false,
    rng: on(x.rng), watchdog: x.watchdog || undefined, cloudinit: on(x.cloudinit), ci_user: x.cloudinit ? text(x.ciUser) : undefined,
    ...(x.cloudinit && {
      ssh_key: text(d.sshKey), ip: d.noNet ? undefined : text(d.ip), gateway: d.noNet ? undefined : text(d.gateway),
    }),
    extra_disks: more.length
      ? more.map((x) => ({ storage: x.storage, size_gb: x.size, bus: x.bus, ...disk(x) }))
      : undefined,
    extra_nics: !d.noNet && cards.length
      ? cards.map((c) => ({
          bridge: c.bridge, nic_model: c.model, vlan: num(c.vlan), firewall: on(c.firewall), mac: c.mac.trim() || undefined,
          rate: num(c.rate), mtu: num(c.mtu),
        }))
      : undefined,
  });
}
