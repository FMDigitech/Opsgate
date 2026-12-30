"use client";

import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";
import { bridgeLabel } from "@/components/pve-options";
import { CpuFlags, CpuOptions } from "@/components/pve-cpu";
import type { PveBridge, PveMedia, PveOverview } from "@/lib/api";
import {
  ASYNC_IOS,
  CPU_FLAGS,
  CPU_GROUPS,
  DISK_CACHES,
  HOTPLUGS,
  MACHINE_VERSIONS,
  WATCHDOGS,
  WD_ACTIONS,
  RNG_SOURCES,
  NIC_MODELS,
  OS_FAMILIES,
  SCSI_CONTROLLERS,
  VGA_TYPES,
  VIOMMUS,
  defaultBridge,
  diskNames,
  ioThreadOk,
  isFileStorage,
  newCard,
  newDisk,
  reservedSlots,
  ssdOk,
  storagesFor,
  type CardDraft,
  type Draft,
  type Extra,
  type DiskDraft,
} from "@/components/pve-draft";

// One function per step of the new guest wizard. Each reads and changes the draft; "adv" shows the extra fields.
type Step = { d: Draft; set: (p: Partial<Draft>) => void; ov: PveOverview; adv: boolean };

function F({ id, label, hint, wide, children }: { id: string; label: string; hint?: string; wide?: boolean; children: ReactNode }) {
  return (
    <div className={cn("space-y-1.5", wide && "col-span-2")}>
      <Label htmlFor={id}>{label}</Label>
      {children}
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  );
}

function Check({ label, hint, checked, onChange, disabled }: { label: string; hint?: string; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  return (
    <label className={cn("col-span-2 flex items-start gap-2 text-sm", disabled && "opacity-50")}>
      <input type="checkbox" className="mt-0.5" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span>
        {label}
        {hint && <span className="block text-xs text-muted-foreground">{hint}</span>}
      </span>
    </label>
  );
}

const grid = "grid grid-cols-2 gap-3";
const intOr = (v: string) => Number(v) || 0;

export function GeneralStep({ d, set, ov, adv, nodes, setKind }: Step & { nodes: string[]; setKind: (k: "qemu" | "lxc") => void }) {
  const taken = d.vmid ? ov.guests.find((g) => g.vmid === Number(d.vmid)) : undefined;
  return (
    <div className={grid}>
      <F id="pc-kind" label="What do you want to create?" wide hint={d.kind === "qemu" ? "A virtual machine runs a complete operating system of its own." : "A container shares the host's kernel: lighter and faster to start, for Linux only."}>
        <select id="pc-kind" value={d.kind} onChange={(e) => setKind(e.target.value as "qemu" | "lxc")}>
          <option value="qemu">Virtual machine</option>
          <option value="lxc">LXC container</option>
        </select>
      </F>
      <F id="pc-name" label={d.kind === "lxc" ? "Hostname" : "Name"} wide>
        <Input data-initial-focus id="pc-name" required maxLength={63} placeholder="web-2" pattern="[A-Za-z0-9]([A-Za-z0-9.\-]*[A-Za-z0-9])?" title="Letters, digits, dots and dashes" value={d.name} onChange={(e) => set({ name: e.target.value })} />
      </F>
      <F id="pc-node" label="Node" hint="The Proxmox server that will run it.">
        <select id="pc-node" value={d.node} onChange={(e) => set({ node: e.target.value })}>
          {nodes.map((n) => (
            <option key={n}>{n}</option>
          ))}
        </select>
      </F>
      <F id="pc-vmid" label="ID" hint={taken ? `Already used by ${taken.name}.` : "Empty: Proxmox picks the next free number."}>
        <Input id="pc-vmid" type="number" min={100} placeholder="automatic" value={d.vmid} onChange={(e) => set({ vmid: e.target.value })} aria-invalid={!!taken} />
      </F>
      {!!ov.pools?.length && (
        <F id="pc-pool" label="Resource pool" wide hint="Optional. Pools group guests for permissions and overview.">
          <select id="pc-pool" value={d.pool} onChange={(e) => set({ pool: e.target.value })}>
            <option value="">None</option>
            {ov.pools.map((p) => (
              <option key={p}>{p}</option>
            ))}
          </select>
        </F>
      )}
      {adv && (
        <>
          <F id="pc-tags" label="Tags" wide hint="Separated by commas, for example web, prod.">
            <Input id="pc-tags" pattern="[A-Za-z0-9_.+\-;, ]*" title="Letters, digits and _ . + -, separated by commas" value={d.tags} onChange={(e) => set({ tags: e.target.value })} />
          </F>
          <F id="pc-desc" label="Note" wide>
            <textarea id="pc-desc" rows={2} maxLength={1000} value={d.description} onChange={(e) => set({ description: e.target.value })} />
          </F>
          <Check label="Start at boot" hint="Start it automatically when the node starts." checked={d.onboot} onChange={(v) => set({ onboot: v })} />
        </>
      )}
    </div>
  );
}

// VM: what to install from, and what kind of system it is. Container: the template.
export function OsStep({ d, set, images, loaded }: Step & { images: PveMedia["media"]; loaded: boolean }) {
  const byStorage = new Map<string, PveMedia["media"]>();
  for (const m of images) byStorage.set(m.storage, [...(byStorage.get(m.storage) ?? []), m]);
  const fam = OS_FAMILIES[d.family];
  const pickOs = (ostype: string) => {
    // Windows 11 will not install without UEFI and a TPM: set them, the System step shows them
    set(ostype === "win11" ? { ostype, bios: "ovmf", tpm: true, machine: "q35" } : { ostype });
  };
  const lxc = d.kind === "lxc";
  return (
    <div className="space-y-4">
      {lxc ? (
        <F id="pc-image" label="Template" hint={loaded && !images.length ? "No container template found: download one in Proxmox first (storage > CT Templates)." : "The system the container starts from."}>
          <select id="pc-image" required value={d.image} onChange={(e) => set({ image: e.target.value })}>
            <option value="">Choose a template…</option>
            {images.map((m) => (
              <option key={m.volid} value={m.volid}>
                {m.name} · {m.storage}
              </option>
            ))}
          </select>
        </F>
      ) : (
        <>
          <fieldset className="space-y-2">
            <legend className="mb-1 text-sm font-medium">Install from</legend>
            {(
              [
                ["iso", "An ISO image", "The usual choice for a new system."],
                ["cdrom", "The CD/DVD drive of the node", "Uses the physical drive."],
                ["none", "Nothing", "Attach media later, or boot from the network or a disk."],
              ] as const
            ).map(([v, label, hint]) => (
              <label key={v} className="flex items-start gap-2 text-sm">
                <input type="radio" name="pc-media" className="mt-0.5" checked={d.media === v} onChange={() => set({ media: v })} />
                <span>
                  {label}
                  <span className="block text-xs text-muted-foreground">{hint}</span>
                </span>
              </label>
            ))}
          </fieldset>
          {d.media === "iso" && (
            <F id="pc-image" label="ISO image" hint={loaded && !images.length ? "No ISO found on the storage of this node. Upload one in Proxmox, or pick another option above." : undefined}>
              <select id="pc-image" required={!!images.length} value={d.image} onChange={(e) => set({ image: e.target.value })}>
                <option value="">Choose an ISO…</option>
                {[...byStorage].map(([storage, list]) => (
                  <optgroup key={storage} label={storage}>
                    {list.map((m) => (
                      <option key={m.volid} value={m.volid}>
                        {m.name}
                      </option>
                    ))}
                  </optgroup>
                ))}
              </select>
            </F>
          )}
          <div className={grid}>
            <F id="pc-family" label="Guest system">
              <select
                id="pc-family"
                value={d.family}
                onChange={(e) => set({ family: e.target.value, ostype: OS_FAMILIES[e.target.value].versions[0][0] })}
              >
                {Object.entries(OS_FAMILIES).map(([k, f]) => (
                  <option key={k} value={k}>
                    {f.label}
                  </option>
                ))}
              </select>
            </F>
            <F id="pc-ostype" label="Version">
              <select id="pc-ostype" value={d.ostype} onChange={(e) => pickOs(e.target.value)}>
                {fam.versions.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
            </F>
            <p className="col-span-2 text-xs text-muted-foreground">
              It only tunes the virtual hardware for that system; it does not install anything.
              {d.ostype === "win11" && " Windows 11 needs UEFI and a TPM: they are turned on in the next step."}
            </p>
          </div>
        </>
      )}
      {lxc && (
        <>
          <F id="pc-key" label="SSH public key (optional)" hint="No password is set. Without a key, open the container from Proxmox (pct enter).">
            <textarea id="pc-key" rows={2} className="font-mono text-xs" placeholder="ssh-ed25519 AAAA… you@laptop" value={d.sshKey} onChange={(e) => set({ sshKey: e.target.value })} />
          </F>
          <Check label="Allow containers inside (nesting)" hint="Needed to run Docker in it." checked={d.nesting} onChange={(v) => set({ nesting: v })} />
        </>
      )}
    </div>
  );
}

export function SystemStep({ d, set, ov, adv }: Step) {
  const stores = storagesFor(ov, d.node, "images");
  const storeSelect = (id: string, value: string, onChange: (v: string) => void) => (
    <select id={id} value={value} onChange={(e) => onChange(e.target.value)}>
      <option value="">Same as the first disk</option>
      {stores.map((s) => (
        <option key={s.name} value={s.name}>
          {s.name} ({s.type})
        </option>
      ))}
    </select>
  );
  return (
    <div className={grid}>
      <F id="pc-vga" label="Graphic card" hint="Standard is fine for almost everything.">
        <select id="pc-vga" value={d.vga} onChange={(e) => set({ vga: e.target.value })}>
          {VGA_TYPES.map(([v, l]) => (
            <option key={v} value={v}>
              {l}
            </option>
          ))}
        </select>
      </F>
      <F id="pc-machine" label="Machine type">
        <select
          id="pc-machine"
          value={d.machine}
          onChange={(e) => set({ machine: e.target.value, viommu: e.target.value !== "q35" && d.viommu === "intel" ? "" : d.viommu })}
        >
          <option value="">Default (i440fx)</option>
          <option value="q35">q35 (modern, PCIe)</option>
        </select>
      </F>
      {adv && (
        <>
          <F
            id="pc-mver"
            label="Machine version"
            hint={`Empty: latest. Produces pc-${d.machine === "q35" ? "q35" : "i440fx"}-${d.machineVersion.trim() || "9.0"}.`}
          >
            <Input
              id="pc-mver"
              list="pc-mver-list"
              placeholder="latest (e.g. 9.0)"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              value={d.machineVersion}
              onChange={(e) => set({ machineVersion: e.target.value })}
            />
            <datalist id="pc-mver-list">
              {MACHINE_VERSIONS.map((v) => (
                <option key={v} value={v} />
              ))}
            </datalist>
          </F>
          <F id="pc-viommu" label="vIOMMU" hint="Virtual IOMMU for nested virtualization or device isolation.">
            <select id="pc-viommu" value={d.viommu} onChange={(e) => set({ viommu: e.target.value })}>
              {VIOMMUS.map(([v, l]) => (
                <option key={v} value={v} disabled={v === "intel" && d.machine !== "q35"}>
                  {l}
                </option>
              ))}
            </select>
          </F>
        </>
      )}
      <F id="pc-bios" label="Firmware">
        <select id="pc-bios" value={d.bios} onChange={(e) => set({ bios: e.target.value })}>
          <option value="">SeaBIOS (default)</option>
          <option value="ovmf">UEFI (OVMF)</option>
        </select>
      </F>
      <F id="pc-scsi" label="SCSI controller" hint="Leave it unless the system needs another.">
        <select id="pc-scsi" value={d.scsi} onChange={(e) => set({ scsi: e.target.value })}>
          {SCSI_CONTROLLERS.map(([v, l]) => (
            <option key={v} value={v}>
              {l}
            </option>
          ))}
        </select>
      </F>
      {adv && d.bios === "ovmf" && (
        <F id="pc-efis" label="EFI disk storage" hint="Where the UEFI settings are kept.">
          {storeSelect("pc-efis", d.efiStorage, (v) => set({ efiStorage: v }))}
        </F>
      )}
      <Check label="Add a TPM 2.0" hint="Required by Windows 11, together with UEFI." checked={d.tpm} onChange={(v) => set({ tpm: v })} />
      {adv && d.tpm && (
        <F id="pc-tpms" label="TPM state storage" hint="Where the TPM keeps its data.">
          {storeSelect("pc-tpms", d.tpmStorage, (v) => set({ tpmStorage: v }))}
        </F>
      )}
      <Check label="QEMU guest agent" hint="Install the agent inside the guest: clean shutdown and the IP shown in Proxmox." checked={d.agent} onChange={(v) => set({ agent: v })} />
    </div>
  );
}

function DiskCard({ i, x, name, d, ov, adv, change, remove }: { i: number; x: DiskDraft; name: string; d: Draft; ov: PveOverview; adv: boolean; change: (p: Partial<DiskDraft>) => void; remove?: () => void }) {
  const stores = storagesFor(ov, d.node, "images");
  const io = ioThreadOk(x, d.scsi);
  const id = `pc-d${i}`;
  return (
    <div className="space-y-3 rounded-lg border p-3">
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-medium">
          Disk {i + 1} <span className="font-mono text-xs text-muted-foreground">{name}</span>
        </h3>
        {remove && (
          <Button type="button" size="sm" variant="ghost" onClick={remove}>
            Remove
          </Button>
        )}
      </div>
      <div className={grid}>
        <F id={id + "s"} label="Storage">
          <select id={id + "s"} required value={x.storage} onChange={(e) => change({ storage: e.target.value, format: isFileStorage(ov, e.target.value) ? x.format : "" })}>
            {stores.map((s) => (
              <option key={s.name} value={s.name}>
                {s.name} ({s.type})
              </option>
            ))}
          </select>
        </F>
        <F id={id + "z"} label="Size (GB)">
          <Input id={id + "z"} type="number" min={1} max={65536} required value={x.size || ""} onChange={(e) => change({ size: intOr(e.target.value) })} />
        </F>
        <F id={id + "b"} label="Connected as">
          <select id={id + "b"} value={x.bus} onChange={(e) => {
            const bus = e.target.value as DiskDraft["bus"];
            change({ bus, iothread: (bus === "scsi" || bus === "virtio") && x.iothread, ssd: bus !== "virtio" && x.ssd });
          }}>
            <option value="scsi">SCSI (recommended)</option>
            <option value="virtio">VirtIO block</option>
            <option value="sata">SATA</option>
            <option value="ide">IDE (old systems)</option>
          </select>
        </F>
        <F id={id + "c"} label="Cache" hint="Default (no cache) is the safe choice.">
          <select id={id + "c"} value={x.cache} onChange={(e) => change({ cache: e.target.value })}>
            <option value="">Default (no cache)</option>
            {DISK_CACHES.filter((c) => c !== "none").map((c) => (
              <option key={c}>{c}</option>
            ))}
          </select>
        </F>
        {isFileStorage(ov, x.storage) && (
          <F id={id + "f"} label="Format" hint="qcow2 allows snapshots on directory storage.">
            <select id={id + "f"} value={x.format} onChange={(e) => change({ format: e.target.value })}>
              <option value="">Default</option>
              <option>raw</option>
              <option>qcow2</option>
              <option>vmdk</option>
            </select>
          </F>
        )}
        <Check label="IO thread" hint={io ? "Faster disk access on busy VMs." : "Needs a VirtIO disk, or SCSI with the VirtIO SCSI single controller."} checked={x.iothread && io} disabled={!io} onChange={(v) => change({ iothread: v })} />
        <Check label="Discard" hint="Free the space on the storage when the guest deletes files (TRIM)." checked={x.discard} onChange={(v) => change({ discard: v })} />
        {adv && (
          <>
            <Check label="Include in backups" hint="Untick to skip this disk during Proxmox backups (backup=0)." checked={!x.noBackup} onChange={(v) => change({ noBackup: !v })} />
            <Check label="SSD emulation" hint="Tell the guest the disk is an SSD." checked={x.ssd && ssdOk(x)} disabled={!ssdOk(x)} onChange={(v) => change({ ssd: v })} />
            <F id={id + "a"} label="Async IO" hint="How the host reads and writes the disk.">
              <select id={id + "a"} value={x.asyncIo} onChange={(e) => change({ asyncIo: e.target.value })}>
                {ASYNC_IOS.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
            </F>
            <F id={id + "r"} label="Read limit (MB/s)">
              <Input id={id + "r"} type="number" min={0} placeholder="unlimited" value={x.mbpsRd} onChange={(e) => change({ mbpsRd: e.target.value })} />
            </F>
            <F id={id + "w"} label="Write limit (MB/s)">
              <Input id={id + "w"} type="number" min={0} placeholder="unlimited" value={x.mbpsWr} onChange={(e) => change({ mbpsWr: e.target.value })} />
            </F>
          </>
        )}
      </div>
    </div>
  );
}

export function DisksStep({ d, set, ov, adv }: Step) {
  const stores = storagesFor(ov, d.node, d.kind === "lxc" ? "rootdir" : "images");
  const change = (i: number, p: Partial<DiskDraft>) => set({ disks: d.disks.map((x, j) => (j === i ? { ...x, ...p } : x)) });
  if (d.kind === "lxc") {
    const x = d.disks[0];
    return (
      <div className={grid}>
        <F id="pc-d0s" label="Storage">
          <select id="pc-d0s" required value={x.storage} onChange={(e) => change(0, { storage: e.target.value })}>
            {stores.map((s) => (
              <option key={s.name} value={s.name}>
                {s.name} ({s.type})
              </option>
            ))}
          </select>
        </F>
        <F id="pc-d0z" label="Disk size (GB)">
          <Input id="pc-d0z" type="number" min={1} required value={x.size || ""} onChange={(e) => change(0, { size: intOr(e.target.value) })} />
        </F>
        {!stores.length && <p className="col-span-2 text-xs text-primary">No storage on this node can hold container disks.</p>}
      </div>
    );
  }
  const names = diskNames(d.disks, reservedSlots(d));
  return (
    <div className="space-y-3">
      {d.disks.map((x, i) => (
        <DiskCard key={i} i={i} x={x} name={names[i]} d={d} ov={ov} adv={adv} change={(p) => change(i, p)} remove={i ? () => set({ disks: d.disks.filter((_, j) => j !== i) }) : undefined} />
      ))}
      {!stores.length && <p className="text-xs text-primary">No storage on this node can hold VM disks.</p>}
      <Button type="button" variant="outline" size="sm" disabled={d.disks.length >= 16} onClick={() => set({ disks: [...d.disks, newDisk(stores[0]?.name ?? "", 32)] })}>
        Add a disk
      </Button>
    </div>
  );
}

export function CpuStep({ d, set, adv }: Step) {
  const vm = d.kind === "qemu";
  const total = d.sockets * d.cores;
  return (
    <div className={grid}>
      {vm && (
        <F id="pc-sockets" label="Sockets" hint="Leave 1 unless the guest software is licensed per socket.">
          <Input id="pc-sockets" type="number" min={1} max={16} required value={d.sockets || ""} onChange={(e) => set({ sockets: intOr(e.target.value) })} />
        </F>
      )}
      <F id="pc-cores" label={vm ? "Cores per socket" : "Cores"} hint={vm ? `Total: ${total || 0} virtual CPUs` : undefined}>
        <Input id="pc-cores" type="number" min={1} max={128} required value={d.cores || ""} onChange={(e) => set({ cores: intOr(e.target.value) })} />
      </F>
      {vm && (
        <F id="pc-cpu" label="Processor type" wide hint="x86-64-v2-AES works on nearly every host and allows live migration. “host” is fastest but ties the VM to this CPU model.">
          <select id="pc-cpu" value={d.cpuType} onChange={(e) => set({ cpuType: e.target.value })}>
            <CpuOptions />
          </select>
        </F>
      )}
      {adv && (
        <>
          {vm && <CpuFlags value={d.cpuFlags} onChange={(v) => set({ cpuFlags: v })} />}
          {vm && (
            <>
              <Check label="Hide KVM" hint="Hides the KVM hypervisor signature from the guest (hidden=1)." checked={d.cpuHidden} onChange={(v) => set({ cpuHidden: v })} />
              <F id="pc-hvid" label="Hyper-V vendor ID" wide hint="Optional override for Windows guests, 1–12 characters (hv-vendor-id).">
                <Input id="pc-hvid" maxLength={12} pattern="[A-Za-z0-9._\-]{1,12}" autoCorrect="off" autoCapitalize="none" spellCheck={false} placeholder="proxmox" value={d.hvVendorId} onChange={(e) => set({ hvVendorId: e.target.value })} />
              </F>
            </>
          )}
          <F id="pc-climit" label="CPU limit" hint="Most CPUs worth of time it may use.">
            <Input id="pc-climit" type="number" min={0} max={128} placeholder="unlimited" value={d.cpuLimit} onChange={(e) => set({ cpuLimit: e.target.value })} />
          </F>
          <F id="pc-cunits" label="CPU weight" hint="Higher gets more when the host is busy.">
            <Input id="pc-cunits" type="number" min={1} max={10000} placeholder="100" value={d.cpuUnits} onChange={(e) => set({ cpuUnits: e.target.value })} />
          </F>
          {vm && <Check label="Enable NUMA" hint="For guests with a lot of CPUs and memory." checked={d.numa} onChange={(v) => set({ numa: v })} />}
        </>
      )}
    </div>
  );
}

export function MemoryStep({ d, set, adv }: Step) {
  return (
    <div className={grid}>
      <F id="pc-mem" label="Memory (MB)" hint={`${(d.memory / 1024).toFixed(d.memory % 1024 ? 1 : 0)} GB`}>
        <Input id="pc-mem" type="number" min={64} step={64} required value={d.memory || ""} onChange={(e) => set({ memory: intOr(e.target.value) })} />
      </F>
      {adv && d.kind === "qemu" && (
        <F id="pc-balloon" label="Minimum memory (MB)" hint="Proxmox may take memory back down to this when the host is short. Empty: the VM keeps all of it.">
          <Input id="pc-balloon" type="number" min={0} max={d.memory} placeholder="same as memory" value={d.balloon} onChange={(e) => set({ balloon: e.target.value })} />
        </F>
      )}
      {d.kind === "lxc" && (
        <F id="pc-swap" label="Swap (MB)" hint="Empty: Proxmox default (512).">
          <Input id="pc-swap" type="number" min={0} placeholder="512" value={d.swap} onChange={(e) => set({ swap: e.target.value })} />
        </F>
      )}
    </div>
  );
}

function CardBox({ i, c, d, bridges, adv, change, remove }: { i: number; c: CardDraft; d: Draft; bridges: PveBridge[]; adv: boolean; change: (p: Partial<CardDraft>) => void; remove?: () => void }) {
  const here = bridges.filter((b) => b.node === d.node || b.node === "");
  const vm = d.kind === "qemu";
  const id = `pc-n${i}`;
  return (
    <div className="space-y-3 rounded-lg border p-3">
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-medium">
          Network card {i + 1} <span className="font-mono text-xs text-muted-foreground">net{i}</span>
        </h3>
        {remove && (
          <Button type="button" size="sm" variant="ghost" onClick={remove}>
            Remove
          </Button>
        )}
      </div>
      <div className={grid}>
        <F id={id + "b"} label="Connected to" wide>
          {here.length ? (
            <select id={id + "b"} value={c.bridge} onChange={(e) => change({ bridge: e.target.value })}>
              {here.map((b) => (
                <option key={b.node + b.name} value={b.name}>
                  {bridgeLabel(b)}
                </option>
              ))}
            </select>
          ) : (
            <Input id={id + "b"} required pattern="[A-Za-z][A-Za-z0-9_.\-]{0,14}" value={c.bridge} onChange={(e) => change({ bridge: e.target.value })} />
          )}
        </F>
        {vm && (
          <F id={id + "m"} label="Card model" hint="VirtIO is fastest; use Intel E1000 if the system has no VirtIO driver.">
            <select id={id + "m"} value={c.model} onChange={(e) => change({ model: e.target.value, mtu: e.target.value === "virtio" ? c.mtu : "" })}>
              {NIC_MODELS.map((m) => (
                <option key={m}>{m}</option>
              ))}
            </select>
          </F>
        )}
        <F id={id + "v"} label="VLAN tag" hint="Empty: no VLAN.">
          <Input id={id + "v"} type="number" min={1} max={4094} placeholder="none" value={c.vlan} onChange={(e) => change({ vlan: e.target.value })} />
        </F>
        {!vm && (
          <>
            <F id={id + "ip"} label="IPv4 address" hint="Empty: DHCP.">
              <Input id={id + "ip"} placeholder="10.0.0.5/24" pattern="[0-9]{1,3}(\.[0-9]{1,3}){3}/[0-9]{1,2}" title="An address with prefix, such as 10.0.0.5/24" autoCorrect="off" autoCapitalize="none" spellCheck={false} value={c.ip} onChange={(e) => change({ ip: e.target.value })} />
            </F>
            <F id={id + "gw"} label="Gateway" hint="With a fixed address.">
              <Input id={id + "gw"} pattern="[0-9]{1,3}(\.[0-9]{1,3}){3}" autoCorrect="off" autoCapitalize="none" spellCheck={false} value={c.gateway} onChange={(e) => change({ gateway: e.target.value })} />
            </F>
          </>
        )}
        <Check label="Firewall" hint="Proxmox firewall on this card. It filters only if the firewall is also enabled for the datacenter and the guest." checked={c.firewall} onChange={(v) => change({ firewall: v })} />
        {adv && (
          <>
            <F id={id + "a"} label="MAC address" hint="Empty: automatic.">
              <Input id={id + "a"} placeholder="BC:24:11:00:00:01" pattern="[0-9A-Fa-f][02468ACEace](:[0-9A-Fa-f]{2}){5}" title="Six pairs of hex digits with colons, the first one even" value={c.mac} onChange={(e) => change({ mac: e.target.value })} />
            </F>
            <F id={id + "r"} label="Speed limit (MB/s)">
              <Input id={id + "r"} type="number" min={0} placeholder="unlimited" value={c.rate} onChange={(e) => change({ rate: e.target.value })} />
            </F>
            {(!vm || c.model === "virtio") && (
              <F id={id + "t"} label="MTU" hint="Empty: default. 1 follows the bridge.">
                <Input id={id + "t"} type="number" min={1} max={65520} placeholder="1500" value={c.mtu} onChange={(e) => change({ mtu: e.target.value })} />
              </F>
            )}
          </>
        )}
      </div>
    </div>
  );
}

export function NetworkStep({ d, set, adv, bridges }: Step & { bridges: PveBridge[] }) {
  const change = (i: number, p: Partial<CardDraft>) => set({ cards: d.cards.map((x, j) => (j === i ? { ...x, ...p } : x)) });
  return (
    <div className="space-y-3">
      <Check label="No network device" hint="The guest starts without any network card." checked={d.noNet} onChange={(v) => set({ noNet: v })} />
      {!d.noNet && (
        <>
          {d.cards.map((c, i) => (
            <CardBox key={i} i={i} c={c} d={d} bridges={bridges} adv={adv} change={(p) => change(i, p)} remove={i ? () => set({ cards: d.cards.filter((_, j) => j !== i) }) : undefined} />
          ))}
          <Button type="button" variant="outline" size="sm" disabled={d.cards.length >= 9} onClick={() => set({ cards: [...d.cards, newCard(defaultBridge(bridges, d.node))] })}>
            Add a network card
          </Button>
        </>
      )}
    </div>
  );
}

// Optional settings most people leave alone. Container: startup order, time zone, consoles, extra volumes. VM: hotplug, devices, cloud-init.
export function ExtraStep({ d, set, ov }: Step) {
  const vm = d.kind === "qemu";
  const x = d.x;
  const sx = (p: Partial<Extra>) => set({ x: { ...x, ...p } });
  const volumes = storagesFor(ov, d.node, "rootdir");
  const mp = (i: number, p: Partial<Extra["mps"][number]>) => sx({ mps: x.mps.map((m, j) => (j === i ? { ...m, ...p } : m)) });
  return (
    <div className={grid}>
      <p className="col-span-2 text-xs text-muted-foreground">Optional. If you are unsure, leave everything as it is and go on.</p>
      <Check label="Protection" hint="Proxmox refuses to delete it, or remove its disks, until you turn this off." checked={x.protection} onChange={(v) => sx({ protection: v })} />
      <F id="px-ns" label="DNS servers" hint="Up to 3 addresses, separated by spaces. Empty: the host's.">
        <Input id="px-ns" placeholder="1.1.1.1 8.8.8.8" value={x.nameserver} onChange={(e) => sx({ nameserver: e.target.value })} />
      </F>
      <F id="px-sd" label="DNS search domain">
        <Input id="px-sd" placeholder="example.org" value={x.searchdomain} onChange={(e) => sx({ searchdomain: e.target.value })} />
      </F>
      {vm ? (
        <>
          <F id="px-vcpus" label="vCPUs at start" hint="Fewer than the total, to add the rest while it runs.">
            <Input id="px-vcpus" type="number" min={1} max={512} value={x.vcpus} onChange={(e) => sx({ vcpus: e.target.value })} />
          </F>
          <F id="px-wd" label="Watchdog" hint="Acts when the guest hangs.">
            <select id="px-wd" value={x.watchdog} onChange={(e) => sx({ watchdog: e.target.value })}>
              <option value="">None</option>
              {WATCHDOGS.map((w) => (
                <option key={w}>{w}</option>
              ))}
            </select>
          </F>
          {x.watchdog && (
            <F id="px-wda" label="Watchdog action">
              <select id="px-wda" value={x.wdAction} onChange={(e) => sx({ wdAction: e.target.value })}>
                {WD_ACTIONS.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
            </F>
          )}
          <div className="col-span-2 space-y-1">
            <Label>Hotplug</Label>
            <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
              {HOTPLUGS.map((h) => (
                <label key={h} className="flex items-center gap-1.5">
                  <input type="checkbox" checked={x.hotplug.includes(h)} onChange={(e) => sx({ hotplug: e.target.checked ? [...x.hotplug, h] : x.hotplug.filter((y) => y !== h) })} />
                  {h}
                </label>
              ))}
            </div>
            <p className="text-xs text-muted-foreground">What may be added or removed while the VM runs. None ticked: Proxmox default (network, disk, usb).</p>
          </div>
          <Check label="USB tablet" hint="Keeps the mouse in step in the console. Turn it off only for console-less servers." checked={x.tablet} onChange={(v) => sx({ tablet: v })} />
          <Check label="Random number generator" hint="Feeds the guest entropy from the host." checked={x.rng} onChange={(v) => sx({ rng: v })} />
          {x.rng && (
            <F id="px-rngs" label="Entropy source" wide>
              <select id="px-rngs" value={x.rngSource} onChange={(e) => sx({ rngSource: e.target.value })}>
                {RNG_SOURCES.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
            </F>
          )}
          <Check label="Cloud-init" hint="Adds a drive that sets the user, SSH key and network on first boot. Needs a cloud image." checked={x.cloudinit} onChange={(v) => sx({ cloudinit: v })} />
          {x.cloudinit && (
            <>
              <F id="px-ciu" label="User">
                <Input id="px-ciu" placeholder="image default" value={x.ciUser} onChange={(e) => sx({ ciUser: e.target.value })} />
              </F>
              <F id="px-cip" label="IP address" hint="dhcp, or 10.0.0.5/24. Empty: dhcp.">
                <Input id="px-cip" placeholder="dhcp" value={d.ip} onChange={(e) => set({ ip: e.target.value })} />
              </F>
              <F id="px-cig" label="Gateway">
                <Input id="px-cig" placeholder="10.0.0.1" value={d.gateway} onChange={(e) => set({ gateway: e.target.value })} />
              </F>
              <F id="px-cik" label="SSH public key" wide>
                <Input id="px-cik" placeholder="ssh-ed25519 AAAA… you@laptop" value={d.sshKey} onChange={(e) => set({ sshKey: e.target.value })} />
              </F>
            </>
          )}
        </>
      ) : (
        <>
          <F id="px-so" label="Start order" hint="Lower starts first at boot. Empty: not ordered.">
            <Input id="px-so" type="number" min={0} max={9999} value={x.startOrder} onChange={(e) => sx({ startOrder: e.target.value })} />
          </F>
          <F id="px-su" label="Wait after start (s)">
            <Input id="px-su" type="number" min={0} max={3600} disabled={!x.startOrder} value={x.startUp} onChange={(e) => sx({ startUp: e.target.value })} />
          </F>
          <F id="px-sd2" label="Wait after stop (s)">
            <Input id="px-sd2" type="number" min={0} max={3600} disabled={!x.startOrder} value={x.startDown} onChange={(e) => sx({ startDown: e.target.value })} />
          </F>
          <F id="px-tz" label="Time zone" hint="host, or such as Europe/Rome.">
            <Input id="px-tz" placeholder="host" value={x.timezone} onChange={(e) => sx({ timezone: e.target.value })} />
          </F>
          <F id="px-tty" label="Consoles">
            <Input id="px-tty" type="number" min={0} max={6} placeholder="2" value={x.tty} onChange={(e) => sx({ tty: e.target.value })} />
          </F>
          <F id="px-cm" label="Console mode" wide>
            <select id="px-cm" value={x.cmode} onChange={(e) => sx({ cmode: e.target.value })}>
              <option value="">Default (tty)</option>
              <option value="console">console</option>
              <option value="shell">shell (no login)</option>
            </select>
          </F>
          <div className="col-span-2 space-y-2">
            <Label>Extra volumes</Label>
            {x.mps.map((m, i) => (
              <div key={i} className="space-y-2 rounded-lg border p-2.5">
                <div className="grid grid-cols-[1fr_5rem_1fr_auto] gap-2">
                  <select aria-label="Storage" value={m.storage} onChange={(e) => mp(i, { storage: e.target.value })}>
                    {volumes.map((v) => (
                      <option key={v.name}>{v.name}</option>
                    ))}
                  </select>
                  <Input aria-label="Size in GB" type="number" min={1} value={m.size || ""} onChange={(e) => mp(i, { size: intOr(e.target.value) })} />
                  <Input aria-label="Path inside the container" placeholder="/data" value={m.path} onChange={(e) => mp(i, { path: e.target.value })} />
                  <Button type="button" variant="ghost" onClick={() => sx({ mps: x.mps.filter((_, j) => j !== i) })}>
                    Remove
                  </Button>
                </div>
                <label className="flex items-center gap-2 text-xs text-muted-foreground">
                  <input type="checkbox" checked={m.noBackup} onChange={(e) => mp(i, { noBackup: e.target.checked })} /> Exclude from backups (backup=0)
                </label>
              </div>
            ))}
            {x.mps.length < 8 && (
              <Button type="button" variant="outline" onClick={() => sx({ mps: [...x.mps, { storage: volumes[0]?.name ?? "", size: 8, path: "", noBackup: false }] })}>
                Add a volume
              </Button>
            )}
          </div>
        </>
      )}
    </div>
  );
}
