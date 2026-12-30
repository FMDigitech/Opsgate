"use client";

import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, type PveBridge, type PveGuestConfig, type PveOverview } from "@/lib/api";
import { CpuFlags } from "@/components/pve-cpu";
import { DISK_CACHES, HOTPLUGS, NIC_MODELS, isFileStorage, storagesFor } from "@/components/pve-draft";

// More of the edit form: the settings of the wizard's Extra step, and adding or taking away disks and cards of a VM.
// Plain fields carry the API's name (see changedFields in pve-options.tsx); lists travel in a hidden "json:" field.

// The cluster, to know which storages can hold a new disk. Without it the disk section is left out.
function useOverview(serverId: number) {
  const [ov, setOv] = useState<PveOverview>();
  useEffect(() => {
    api<PveOverview>(`/pve/servers/${serverId}/overview`).then(setOv).catch(() => setOv(undefined));
  }, [serverId]);
  return ov;
}

// A list the form cannot hold in plain fields. initial is what the guest has now: the field counts as changed when it differs.
function JsonField({ name, value, initial }: { name: string; value: unknown; initial: unknown }) {
  return <input type="hidden" name={"json:" + name} value={JSON.stringify(value)} data-initial={JSON.stringify(initial)} readOnly />;
}

function Num({ id, label, name, value, hint, min = 0, max }: { id: string; label: string; name: string; value?: number; hint?: string; min?: number; max?: number }) {
  return (
    <div className="space-y-2">
      <Label htmlFor={id}>{label}</Label>
      <Input id={id} name={name} type="number" min={min} max={max} defaultValue={value ?? ""} />
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  );
}

// The CPU flags of a VM in the edit form: the list travels in a hidden field, and emptying it clears the flags.
export function CpuFlagsEdit({ initial }: { initial: string[] }) {
  const [flags, setFlags] = useState(initial);
  return (
    <>
      <CpuFlags value={flags} onChange={setFlags} />
      <JsonField name="cpu_flags" value={flags} initial={initial} />
    </>
  );
}

// Protection, DNS, hotplug, tablet; for a container the startup order, time zone and consoles.
export function MoreSettings({ lxc, cfg }: { lxc: boolean; cfg?: PveGuestConfig }) {
  const initial = cfg?.hotplug ? cfg.hotplug.split(",") : [];
  const [hotplug, setHotplug] = useState(initial);
  return (
    <details className="text-sm">
      <summary>More settings</summary>
      <div className="mt-2 grid grid-cols-2 gap-3">
        <label className="col-span-2 flex items-start gap-2">
          <input type="checkbox" name="protection" defaultChecked={cfg?.protection} className="mt-0.5" />
          <span>
            Protection
            <span className="block text-xs text-muted-foreground">Proxmox refuses to delete it, or remove its disks, until you turn this off.</span>
          </span>
        </label>
        <div className="space-y-2">
          <Label htmlFor="pg-ns">DNS servers</Label>
          <Input id="pg-ns" name="nameserver" placeholder="1.1.1.1 8.8.8.8" defaultValue={cfg?.nameserver ?? ""} />
        </div>
        <div className="space-y-2">
          <Label htmlFor="pg-sd">DNS search domain</Label>
          <Input id="pg-sd" name="searchdomain" placeholder="example.org" defaultValue={cfg?.searchdomain ?? ""} />
        </div>
        {lxc ? (
          <>
            <Num id="pg-so" label="Start order" name="startup_order" value={cfg?.startup_order} max={9999} hint="Lower starts first at boot. Empty: not ordered." />
            <Num id="pg-su" label="Wait after start (s)" name="startup_up" value={cfg?.startup_up} max={3600} />
            <Num id="pg-sdn" label="Wait after stop (s)" name="startup_down" value={cfg?.startup_down} max={3600} />
            <div className="space-y-2">
              <Label htmlFor="pg-tz">Time zone</Label>
              <Input id="pg-tz" name="timezone" placeholder="host" defaultValue={cfg?.timezone ?? ""} />
            </div>
            <Num id="pg-tty" label="Consoles" name="tty" value={cfg?.tty} max={6} />
            <div className="space-y-2">
              <Label htmlFor="pg-cm">Console mode</Label>
              <select id="pg-cm" name="cmode" defaultValue={cfg?.cmode ?? ""}>
                <option value="">Default (tty)</option>
                <option value="console">console</option>
                <option value="shell">shell (no login)</option>
              </select>
            </div>
          </>
        ) : (
          <>
            <Num id="pg-vcpus" label="vCPUs at start" name="vcpus" value={cfg?.vcpus} min={1} max={512} hint="Fewer than the total, to add the rest while it runs." />
            <label className="flex items-center gap-2 self-end pb-2">
              <input type="checkbox" name="tablet" defaultChecked={cfg?.tablet ?? true} /> USB tablet
            </label>
            <div className="col-span-2 space-y-1">
              <Label>Hotplug</Label>
              <div className="flex flex-wrap gap-x-4 gap-y-1">
                {HOTPLUGS.map((h) => (
                  <label key={h} className="flex items-center gap-1.5">
                    <input type="checkbox" checked={hotplug.includes(h)} onChange={(e) => setHotplug(e.target.checked ? [...hotplug, h] : hotplug.filter((y) => y !== h))} />
                    {h}
                  </label>
                ))}
              </div>
              <p className="text-xs text-muted-foreground">What may be added or removed while the VM runs. None ticked: Proxmox default (network, disk, usb).</p>
              <input type="hidden" name="hotplug" value={hotplug.join(",")} data-initial={initial.join(",")} readOnly />
            </div>
          </>
        )}
      </div>
    </details>
  );
}

type NewDisk = { storage: string; size: number; bus: string; cache: string; format: string; discard: boolean; noBackup: boolean; slot?: string };
type NewMP = { storage: string; size: number; path: string; noBackup: boolean; slot?: string };
type NewCard = { bridge: string; model: string; vlan: string; firewall: boolean; ip: string; gateway: string };

const RE_VM_DISK = /^(scsi|virtio|sata|ide)\d+$/;

// The disks/mount points and network cards of a guest: tick one to take it away (disks/mount points are only detached,
// Proxmox keeps them as unused), replace a disk/mount point in-place, or add new ones.
export function Devices({ serverId, node, lxc, cfg, bridges }: { serverId: number; node: string; lxc: boolean; cfg: PveGuestConfig; bridges: PveBridge[] }) {
  const ov = useOverview(serverId);
  const stores = ov ? storagesFor(ov, node, lxc ? "rootdir" : "images") : [];
  const here = bridges.filter((b) => b.node === node || b.node === "");
  const [disks, setDisks] = useState<NewDisk[]>([]);
  const [mps, setMPs] = useState<NewMP[]>([]);
  const [cards, setCards] = useState<NewCard[]>([]);
  const chg = <T,>(list: T[], set: (l: T[]) => void, i: number, p: Partial<T>) => set(list.map((x, j) => (j === i ? { ...x, ...p } : x)));
  const replacingDisk = (key: string) => disks.some((d) => d.slot === key);
  const replacingMP = (key: string) => mps.some((m) => m.slot === key);
  return (
    <div className="space-y-3">
      <h3 className="text-sm font-medium">{lxc ? "Volumes and network cards" : "Disks and network cards"}</h3>
      <ul className="space-y-1 text-sm">
        {cfg.disks.map((d) => {
          const removable = lxc ? d.key.startsWith("mp") : RE_VM_DISK.test(d.key);
          const replaceable = removable && !d.cdrom && stores.length > 0;
          const busy = lxc ? replacingMP(d.key) : replacingDisk(d.key);
          return (
            <li key={d.key} className="flex items-center gap-2">
              {removable ? (
                <input type="checkbox" id={`rm-${d.key}`} name={`remove:${d.key}`} disabled={busy} aria-label={`Remove ${d.key}`} />
              ) : (
                <span className="inline-block size-3.5 shrink-0" aria-hidden />
              )}
              <label htmlFor={removable ? `rm-${d.key}` : undefined} className="min-w-0 flex-1 truncate">
                <span className="font-mono text-xs">{d.key}</span> · {d.cdrom ? "CD/DVD " : ""}
                {d.path ? `${d.path} · ` : ""}
                {d.volume}
                {d.size ? ` · ${d.size}` : ""}
                {d.no_backup ? " · no backup" : ""}
              </label>
              {replaceable && !busy && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    if (lxc) {
                      setMPs([...mps, { storage: stores[0].name, size: 8, path: d.path || "/data", noBackup: !!d.no_backup, slot: d.key }]);
                    } else {
                      const bus = d.key.replace(/\d+$/, "");
                      setDisks([...disks, { storage: stores[0].name, size: 32, bus, cache: "", format: "", discard: false, noBackup: !!d.no_backup, slot: d.key }]);
                    }
                  }}
                >
                  Replace
                </Button>
              )}
            </li>
          );
        })}
        {cfg.nics.map((n) => (
          <li key={n.key} className="flex items-center gap-2">
            <input type="checkbox" id={`rm-${n.key}`} name={`remove:${n.key}`} aria-label={`Remove ${n.key}`} />
            <label htmlFor={`rm-${n.key}`} className="min-w-0 flex-1 truncate">
              <span className="font-mono text-xs">{n.key}</span>
              {n.model ? ` · ${n.model}` : ""} · {n.bridge}
              {n.ip ? ` · ${n.ip}` : ""}
              {n.vlan ? ` · VLAN ${n.vlan}` : ""}
            </label>
          </li>
        ))}
      </ul>
      <p className="text-xs text-muted-foreground">
        Tick what to take away. A removed or replaced {lxc ? "volume" : "disk"} is not deleted: Proxmox keeps it as unused. To move data to another storage, use Move disk in the guest menu.
      </p>

      {!lxc &&
        disks.map((x, i) => (
          <div key={i} className="grid grid-cols-2 gap-2 rounded-lg border p-3">
            {x.slot && (
              <p className="col-span-2 text-xs font-medium">
                Replace <span className="font-mono">{x.slot}</span>{" "}
                <span className="font-normal text-muted-foreground">(Proxmox keeps the old disk as unused)</span>
              </p>
            )}
            <select aria-label="Storage" value={x.storage} onChange={(e) => chg(disks, setDisks, i, { storage: e.target.value, format: isFileStorage(ov!, e.target.value) ? x.format : "" })}>
              {stores.map((s) => (
                <option key={s.name} value={s.name}>
                  {s.name} ({s.type})
                </option>
              ))}
            </select>
            <Input aria-label="Size in GB" type="number" min={1} max={65536} required value={x.size || ""} onChange={(e) => chg(disks, setDisks, i, { size: Number(e.target.value) || 0 })} />
            <select aria-label="Connected as" disabled={!!x.slot} value={x.bus} onChange={(e) => chg(disks, setDisks, i, { bus: e.target.value })}>
              <option value="scsi">SCSI</option>
              <option value="virtio">VirtIO block</option>
              <option value="sata">SATA</option>
              <option value="ide">IDE</option>
            </select>
            <select aria-label="Cache" value={x.cache} onChange={(e) => chg(disks, setDisks, i, { cache: e.target.value })}>
              <option value="">Default (no cache)</option>
              {DISK_CACHES.filter((c) => c !== "none").map((c) => (
                <option key={c}>{c}</option>
              ))}
            </select>
            {ov && isFileStorage(ov, x.storage) && (
              <select aria-label="Format" value={x.format} onChange={(e) => chg(disks, setDisks, i, { format: e.target.value })}>
                <option value="">Default format</option>
                <option>raw</option>
                <option>qcow2</option>
                <option>vmdk</option>
              </select>
            )}
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={x.discard} onChange={(e) => chg(disks, setDisks, i, { discard: e.target.checked })} /> Discard (TRIM)
            </label>
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={x.noBackup} onChange={(e) => chg(disks, setDisks, i, { noBackup: e.target.checked })} /> Exclude from backups (backup=0)
            </label>
            <Button type="button" size="sm" variant="ghost" className="col-span-2 justify-self-end" onClick={() => setDisks(disks.filter((_, j) => j !== i))}>
              {x.slot ? `Cancel replacing ${x.slot}` : "Remove this new disk"}
            </Button>
          </div>
        ))}
      {lxc &&
        mps.map((x, i) => (
          <div key={i} className="grid grid-cols-2 gap-2 rounded-lg border p-3">
            {x.slot && (
              <p className="col-span-2 text-xs font-medium">
                Replace <span className="font-mono">{x.slot}</span>{" "}
                <span className="font-normal text-muted-foreground">(Proxmox keeps the old volume as unused)</span>
              </p>
            )}
            <select aria-label="Storage" value={x.storage} onChange={(e) => chg(mps, setMPs, i, { storage: e.target.value })}>
              {stores.map((s) => (
                <option key={s.name} value={s.name}>
                  {s.name} ({s.type})
                </option>
              ))}
            </select>
            <Input aria-label="Size in GB" type="number" min={1} max={1048576} required value={x.size || ""} onChange={(e) => chg(mps, setMPs, i, { size: Number(e.target.value) || 0 })} />
            <Input
              aria-label="Path inside the container"
              className="col-span-2"
              required
              placeholder="/data"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              value={x.path}
              onChange={(e) => chg(mps, setMPs, i, { path: e.target.value })}
            />
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={x.noBackup} onChange={(e) => chg(mps, setMPs, i, { noBackup: e.target.checked })} /> Exclude from backups (backup=0)
            </label>
            <Button type="button" size="sm" variant="ghost" className="justify-self-end" onClick={() => setMPs(mps.filter((_, j) => j !== i))}>
              {x.slot ? `Cancel replacing ${x.slot}` : "Remove this mount point"}
            </Button>
          </div>
        ))}
      {cards.map((x, i) => (
        <div key={i} className="grid grid-cols-2 gap-2 rounded-lg border p-3">
          <select aria-label="Connected to" className="col-span-2" value={x.bridge} onChange={(e) => chg(cards, setCards, i, { bridge: e.target.value })}>
            {here.map((b) => (
              <option key={b.node + b.name} value={b.name}>
                {b.name}
              </option>
            ))}
          </select>
          {!lxc && (
            <select aria-label="Card model" value={x.model} onChange={(e) => chg(cards, setCards, i, { model: e.target.value })}>
              {NIC_MODELS.map((m) => (
                <option key={m}>{m}</option>
              ))}
            </select>
          )}
          <Input aria-label="VLAN tag" type="number" min={1} max={4094} placeholder="no VLAN" value={x.vlan} onChange={(e) => chg(cards, setCards, i, { vlan: e.target.value })} />
          {lxc && (
            <>
              <Input
                aria-label="IPv4 address"
                placeholder="DHCP (or 10.0.0.5/24)"
                pattern="[0-9]{1,3}(\.[0-9]{1,3}){3}/[0-9]{1,2}"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                value={x.ip}
                onChange={(e) => chg(cards, setCards, i, { ip: e.target.value })}
              />
              <Input
                aria-label="Gateway"
                placeholder="Gateway (with static IP)"
                pattern="[0-9]{1,3}(\.[0-9]{1,3}){3}"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                value={x.gateway}
                onChange={(e) => chg(cards, setCards, i, { gateway: e.target.value })}
              />
            </>
          )}
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={x.firewall} onChange={(e) => chg(cards, setCards, i, { firewall: e.target.checked })} /> Proxmox firewall
          </label>
          <Button type="button" size="sm" variant="ghost" className="justify-self-end" onClick={() => setCards(cards.filter((_, j) => j !== i))}>
            Remove this new card
          </Button>
        </div>
      ))}
      <div className="flex flex-wrap gap-2">
        {!lxc ? (
          <Button type="button" variant="outline" size="sm" disabled={!stores.length || disks.length >= 8} onClick={() => setDisks([...disks, { storage: stores[0].name, size: 32, bus: "scsi", cache: "", format: "", discard: false, noBackup: false }])}>
            Add a disk
          </Button>
        ) : (
          <Button type="button" variant="outline" size="sm" disabled={!stores.length || mps.length >= 8} onClick={() => setMPs([...mps, { storage: stores[0].name, size: 8, path: "", noBackup: false }])}>
            Add a mount point
          </Button>
        )}
        <Button type="button" variant="outline" size="sm" disabled={!here.length || cards.length >= 8} onClick={() => setCards([...cards, { bridge: (here.find((b) => b.name === "vmbr0") ?? here[0]).name, model: "virtio", vlan: "", firewall: true, ip: "", gateway: "" }])}>
          Add a network card
        </Button>
      </div>
      {!lxc && (
        <JsonField
          name="extra_disks"
          initial={[]}
          value={disks.map((d) => ({
            storage: d.storage,
            size_gb: d.size,
            bus: d.bus,
            cache: d.cache || undefined,
            format: d.format || undefined,
            discard: d.discard || undefined,
            no_backup: d.noBackup || undefined,
            slot: d.slot || undefined,
          }))}
        />
      )}
      {lxc && (
        <JsonField
          name="mount_points"
          initial={[]}
          value={mps.map((m) => ({
            storage: m.storage,
            size_gb: m.size,
            path: m.path.trim(),
            no_backup: m.noBackup || undefined,
            slot: m.slot || undefined,
          }))}
        />
      )}
      <JsonField
        name="extra_nics"
        initial={[]}
        value={cards.map((c) =>
          lxc
            ? {
                bridge: c.bridge,
                vlan: c.vlan ? Number(c.vlan) : undefined,
                firewall: c.firewall || undefined,
                ip: c.ip.trim() || undefined,
                gateway: c.gateway.trim() || undefined,
              }
            : {
                bridge: c.bridge,
                nic_model: c.model,
                vlan: c.vlan ? Number(c.vlan) : undefined,
                firewall: c.firewall || undefined,
              },
        )}
      />
    </div>
  );
}
