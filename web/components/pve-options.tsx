"use client";

import { useEffect, useState } from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  api,
  type PveBridge,
  type PveGuestConfig,
  type PveNIC,
} from "@/lib/api";
import { MACHINE_VERSIONS, NIC_MODELS, VGA_TYPES, VIOMMUS } from "@/components/pve-draft";
import { CpuOptions } from "@/components/pve-cpu";
import { CpuFlagsEdit, MoreSettings } from "@/components/pve-edit-more";

// The fields of the edit dialog beyond name, cores and memory. Each one is a plain form field with a name
// that is the API's: the dialog reads the changed ones back with changedFields. (A new guest has its own wizard.)

const NUMBERS = [
  "cores",
  "memory_mb",
  "sockets",
  "swap_mb",
  "vlan",
  "cpu_limit",
  "cpu_units",
  "balloon_mb",
  "vcpus",
  "startup_order",
  "startup_up",
  "startup_down",
  "tty",
];

// A field emptied on purpose clears the setting (the API's "remove" list); the others stay as they are when left empty.
const CLEARABLE = ["tags", "description", "vga", "nameserver", "searchdomain", "vcpus", "timezone", "cpu_limit", "cpu_units", "balloon_mb", "hotplug", "startup_order", "machine", "viommu", "hv_vendor_id"];
const CLEARS: Record<string, string> = { startup_order: "startup" };

// The networks of the cluster, read from Proxmox. If they cannot be read the bridge is typed instead.
export function useBridges(serverId: number): PveBridge[] {
  const [list, setList] = useState<PveBridge[]>([]);
  useEffect(() => {
    api<{ networks: PveBridge[] }>(`/pve/servers/${serverId}/networks`)
      .then((r) => setList(r.networks))
      .catch(() => setList([]));
  }, [serverId]);
  return list;
}

// The current configuration of a guest: undefined while loading, null if it could not be read.
export function useGuestConfig(serverId: number, vmid: number) {
  const [cfg, setCfg] = useState<PveGuestConfig | null>();
  useEffect(() => {
    api<PveGuestConfig>(`/pve/servers/${serverId}/guests/${vmid}/config`)
      .then(setCfg)
      .catch(() => setCfg(null));
  }, [serverId, vmid]);
  return cfg;
}

// What an edit form changed: a field still at the value it was shown with is left out, so the request says only what changes.
export function changedFields(form: HTMLFormElement): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  const remove: string[] = [];
  for (const el of Array.from(form.elements)) {
    if (
      !(
        el instanceof HTMLInputElement ||
        el instanceof HTMLSelectElement ||
        el instanceof HTMLTextAreaElement
      ) ||
      !el.name
    )
      continue;
    if (el.name.startsWith("json:")) {
      // a list held in a hidden field (disks and cards to add, CPU flags): sent when it differs from what the guest has
      if (el.value === el.dataset.initial) continue;
      const list = JSON.parse(el.value);
      if (Array.isArray(list) && !list.length) remove.push(el.name.slice(5));
      else body[el.name.slice(5)] = list;
      continue;
    }
    if (el instanceof HTMLInputElement && el.type === "checkbox") {
      if (el.name.startsWith("remove:")) {
        if (el.checked) remove.push(el.name.slice(7)); // a disk or card to take away
      } else if (el.checked !== el.defaultChecked) body[el.name] = el.checked;
      continue;
    }
    const was =
      el.dataset.initial ??
      (el instanceof HTMLSelectElement
        ? (
            Array.from(el.options).find((o) => o.defaultSelected) ??
            el.options[0]
          )?.value
        : el.defaultValue);
    if (el.value === was) continue;
    if (el.name === "vlan")
      body.vlan = Number(el.value || 0); // emptied = remove the tag
    else if (el.value !== "")
      body[el.name] = NUMBERS.includes(el.name) ? Number(el.value) : el.value;
    else if (CLEARABLE.includes(el.name)) remove.push(CLEARS[el.name] ?? el.name);
  }
  if (remove.includes("startup")) {
    delete body.startup_up; // without an order there is nothing to wait for
    delete body.startup_down;
  }
  if (remove.includes("machine")) {
    delete body.viommu;
  }
  const cleanRemove = remove.includes("machine") ? remove.filter((k) => k !== "viommu") : remove;
  if (cleanRemove.length) body.remove = [...new Set(cleanRemove)];
  // choosing another card without changing it is not a change
  if (Object.keys(body).length === 1 && "net" in body) return {};
  return body;
}

export function bridgeLabel(b: PveBridge) {
  const parts = [
    b.name,
    b.type === "vnet"
      ? "SDN"
      : b.type === "OVSBridge"
        ? "Open vSwitch"
        : "bridge",
  ];
  if (b.vlan_aware) parts.push("VLAN aware");
  if (b.cidr) parts.push(b.cidr);
  if (b.comment) parts.push(b.comment);
  if (!b.active) parts.push("down");
  return parts.join(" · ");
}

function BridgeField({
  bridges,
  node,
  current,
}: {
  bridges: PveBridge[];
  node: string;
  current?: string; // edit: the card's bridge now
}) {
  const here = bridges.filter((b) => b.node === node || b.node === "");
  if (!here.length)
    return (
      <Input
        id="pg-bridge"
        name="bridge"
        defaultValue={current ?? "vmbr0"}
        pattern="[A-Za-z][A-Za-z0-9_.\-]{0,14}"
      />
    );
  const pick =
    current ?? here.find((b) => b.name === "vmbr0")?.name ?? here[0].name;
  return (
    <select id="pg-bridge" name="bridge" defaultValue={pick} key={node + pick}>
      {!here.some((b) => b.name === pick) && <option>{pick}</option>}
      {here.map((b) => (
        <option key={b.node + b.name} value={b.name}>
          {bridgeLabel(b)}
        </option>
      ))}
    </select>
  );
}

// One network card: where it is plugged, its model, VLAN and firewall; for a new container also its address.
function NicFields({
  lxc,
  bridges,
  node,
  nic,
}: {
  lxc: boolean;
  bridges: PveBridge[];
  node: string;
  nic?: PveNIC; // edit: the card as it is now; absent when creating
}) {
  const models =
    nic?.model && !NIC_MODELS.includes(nic.model)
      ? [nic.model, ...NIC_MODELS]
      : NIC_MODELS;
  return (
    <div className="grid grid-cols-2 gap-3">
      <div className="col-span-2 space-y-2">
        <Label htmlFor="pg-bridge">Connected to</Label>
        <BridgeField bridges={bridges} node={node} current={nic?.bridge} />
      </div>
      {!lxc && (
        <div className="space-y-2">
          <Label htmlFor="pg-nic">Card model</Label>
          <select
            id="pg-nic"
            name="nic_model"
            defaultValue={nic?.model ?? "virtio"}
          >
            {models.map((m) => (
              <option key={m}>{m}</option>
            ))}
          </select>
        </div>
      )}
      <div className="space-y-2">
        <Label htmlFor="pg-vlan">VLAN tag</Label>
        <Input
          id="pg-vlan"
          name="vlan"
          type="number"
          min={1}
          max={4094}
          placeholder="none"
          defaultValue={nic?.vlan || ""}
        />
      </div>
      {lxc && !nic && (
        <>
          <div className="space-y-2">
            <Label htmlFor="pg-ip">IPv4 address</Label>
            <Input
              id="pg-ip"
              name="ip"
              placeholder="DHCP"
              pattern="[0-9]{1,3}(\.[0-9]{1,3}){3}/[0-9]{1,2}"
              title="An address with prefix, such as 10.0.0.5/24; empty for DHCP"
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="pg-gw">Gateway</Label>
            <Input
              id="pg-gw"
              name="gateway"
              placeholder="with a static address"
              pattern="[0-9]{1,3}(\.[0-9]{1,3}){3}"
            />
          </div>
        </>
      )}
      <label className="col-span-2 flex items-center gap-2 text-sm">
        <input type="checkbox" name="firewall" defaultChecked={nic?.firewall} />
        Proxmox firewall on this card
      </label>
    </div>
  );
}

// Edit: the card to change (when there are several) and its fields.
export function NetworkEdit({
  nics,
  bridges,
  node,
  lxc,
}: {
  nics: PveNIC[];
  bridges: PveBridge[];
  node: string;
  lxc: boolean;
}) {
  const [key, setKey] = useState(nics[0]?.key);
  const nic = nics.find((n) => n.key === key);
  if (!nic) return null;
  return (
    <div className="space-y-3">
      {nics.length > 1 && (
        <div className="space-y-2">
          <Label htmlFor="pg-net">Network card</Label>
          <select
            id="pg-net"
            name="net"
            value={key}
            onChange={(e) => setKey(e.target.value)}
          >
            {nics.map((n) => (
              <option key={n.key} value={n.key}>
                {n.key} · {n.bridge}
                {n.vlan ? ` · VLAN ${n.vlan}` : ""} · {n.mac}
              </option>
            ))}
          </select>
        </div>
      )}
      <NicFields
        key={nic.key}
        lxc={lxc}
        bridges={bridges}
        node={node}
        nic={nic}
      />
    </div>
  );
}

export { NicFields };

// CPU, memory options and the switches of the edit form. cfg is the guest as it is now.
export function GuestOptions({
  lxc,
  cfg,
}: {
  lxc: boolean;
  cfg?: PveGuestConfig;
}) {
  const cpu = cfg?.cpu_type ?? "";
  return (
    <div className="grid grid-cols-2 gap-3">
      {!lxc && (
        <>
          <div className="space-y-2">
            <Label htmlFor="pg-cpu">CPU type</Label>
            <select id="pg-cpu" name="cpu_type" defaultValue={cpu}>
              <option value="">Default (kvm64)</option>
              <CpuOptions current={cpu} />
            </select>
          </div>
          <div className="space-y-2">
            <Label htmlFor="pg-sockets">Sockets</Label>
            <Input
              id="pg-sockets"
              name="sockets"
              type="number"
              min={1}
              max={16}
              defaultValue={cfg?.sockets ?? ""}
              placeholder="1"
            />
          </div>
        </>
      )}
      {lxc && (
        <div className="space-y-2">
          <Label htmlFor="pg-swap">Swap (MB)</Label>
          <Input
            id="pg-swap"
            name="swap_mb"
            type="number"
            min={0}
            defaultValue={cfg?.swap_mb ?? ""}
            placeholder="512"
          />
        </div>
      )}
      <details className="col-span-2 text-sm" open={!!(cfg?.cpu_limit || cfg?.cpu_units || cfg?.balloon_mb || cfg?.vga || cfg?.cpu_flags?.length || cfg?.cpu_hidden || cfg?.hv_vendor_id || cfg?.machine || cfg?.viommu)}>
        <summary>Advanced CPU, memory, machine and display</summary>
        <div className="mt-2 grid grid-cols-2 gap-3">
          <div className="space-y-2">
            <Label htmlFor="pg-climit">CPU limit</Label>
            <Input
              id="pg-climit"
              name="cpu_limit"
              type="number"
              min={0}
              max={128}
              defaultValue={cfg?.cpu_limit ?? ""}
              placeholder="unlimited"
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="pg-cunits">CPU weight</Label>
            <Input
              id="pg-cunits"
              name="cpu_units"
              type="number"
              min={1}
              max={10000}
              defaultValue={cfg?.cpu_units ?? ""}
              placeholder="100"
            />
          </div>
          {!lxc && (
            <>
              <div className="space-y-2">
                <Label htmlFor="pg-balloon">Minimum memory (MB)</Label>
                <Input
                  id="pg-balloon"
                  name="balloon_mb"
                  type="number"
                  min={0}
                  defaultValue={cfg?.balloon_mb ?? ""}
                  placeholder="same as memory"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="pg-vga">Graphic card</Label>
                <select id="pg-vga" name="vga" defaultValue={cfg?.vga ?? ""}>
                  {cfg?.vga && !VGA_TYPES.some(([v]) => v === cfg.vga) && (
                    <option>{cfg.vga}</option>
                  )}
                  {VGA_TYPES.map(([v, l]) => (
                    <option key={v} value={v}>
                      {l}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-2">
                <Label htmlFor="pg-machine">Machine</Label>
                <Input
                  id="pg-machine"
                  name="machine"
                  list="pg-machine-list"
                  defaultValue={cfg?.machine ?? ""}
                  placeholder="default (i440fx)"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
                <datalist id="pg-machine-list">
                  <option value="pc" />
                  <option value="q35" />
                  {MACHINE_VERSIONS.map((v) => (
                    <option key={"q35-" + v} value={`pc-q35-${v}`} />
                  ))}
                  {MACHINE_VERSIONS.map((v) => (
                    <option key={"i440fx-" + v} value={`pc-i440fx-${v}`} />
                  ))}
                </datalist>
              </div>
              <div className="space-y-2">
                <Label htmlFor="pg-viommu">vIOMMU</Label>
                <select id="pg-viommu" name="viommu" defaultValue={cfg?.viommu ?? ""}>
                  {VIOMMUS.map(([v, l]) => (
                    <option key={v} value={v}>
                      {l}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-2">
                <Label htmlFor="pg-hvid">Hyper-V vendor ID</Label>
                <Input
                  id="pg-hvid"
                  name="hv_vendor_id"
                  maxLength={12}
                  pattern="[A-Za-z0-9._\-]{1,12}"
                  defaultValue={cfg?.hv_vendor_id ?? ""}
                  placeholder="none"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <label className="flex items-center gap-2 self-end pb-2">
                <input type="checkbox" name="cpu_hidden" defaultChecked={cfg?.cpu_hidden} />{" "}
                Hide KVM (hidden=1)
              </label>
              <label className="col-span-2 flex items-center gap-2">
                <input type="checkbox" name="numa" defaultChecked={cfg?.numa} />{" "}
                Enable NUMA
              </label>
              <CpuFlagsEdit initial={cfg?.cpu_flags ?? []} />
            </>
          )}
        </div>
      </details>
      <div className="col-span-2 space-y-2">
        <Label htmlFor="pg-tags">Tags</Label>
        <Input
          id="pg-tags"
          name="tags"
          defaultValue={cfg?.tags ?? ""}
          placeholder="web, prod"
          pattern="[A-Za-z0-9_.+\-;, ]*"
          title="Letters, digits and _ . + -, separated by commas"
        />
      </div>
      <div className="col-span-2 space-y-2">
        <Label htmlFor="pg-desc">Note</Label>
        <textarea
          id="pg-desc"
          name="description"
          rows={2}
          maxLength={1000}
          defaultValue={cfg?.description ?? ""}
        />
      </div>
      <div className="col-span-2 flex flex-wrap gap-x-5 gap-y-2">
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" name="onboot" defaultChecked={cfg?.onboot} />{" "}
          Start at boot
        </label>
        {!lxc && (
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" name="agent" defaultChecked={cfg?.agent} />{" "}
            QEMU guest agent
          </label>
        )}
      </div>
      <div className="col-span-2">
        <MoreSettings lxc={lxc} cfg={cfg} />
      </div>
      <p className="col-span-2 text-xs text-muted-foreground">
        Emptying a field such as tags, note or DNS servers clears that setting.
      </p>
    </div>
  );
}
