"use client";

import { useState } from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { isFileStorage, storagesFor } from "@/components/pve-draft";
import { useGuestConfig } from "@/components/pve-options";
import type { PveGuest, PveOverview } from "@/lib/api";

// The extra fields of a clone or a backup, inside the guest dialog. They are read back with FormData by the caller.
// (A new guest has its own wizard: pve-create.tsx.)
export function CloneBackupFields({
  action,
  ov,
  nodeOfGuest,
  kind,
}: {
  action: "clone" | "backup";
  ov: PveOverview;
  nodeOfGuest: string;
  kind: "qemu" | "lxc";
}) {
  const [node, setNode] = useState(nodeOfGuest);
  if (action === "backup") {
    const targets = storagesFor(ov, nodeOfGuest, "backup");
    return (
      <div className="grid grid-cols-2 gap-3">
        <div className="space-y-2">
          <Label htmlFor="pg-bstorage">Storage</Label>
          <select id="pg-bstorage" name="storage" required>
            {targets.map((s) => (
              <option key={s.name}>{s.name}</option>
            ))}
          </select>
        </div>
        <div className="space-y-2">
          <Label htmlFor="pg-bmode">Mode</Label>
          <select id="pg-bmode" name="mode" defaultValue="snapshot">
            <option value="snapshot">Snapshot (no downtime)</option>
            <option value="suspend">Suspend</option>
            <option value="stop">Stop, then start</option>
          </select>
        </div>
        {!targets.length && (
          <p className="col-span-2 text-xs text-primary">
            No storage on this node accepts backups.
          </p>
        )}
      </div>
    );
  }
  return (
    <div className="grid grid-cols-2 gap-3">
      <div className="col-span-2 space-y-2">
        <Label htmlFor="pg-cname">Name of the copy</Label>
        <Input
          id="pg-cname"
          name="new_name"
          maxLength={63}
          placeholder="optional"
        />
      </div>
      <div className="space-y-2">
        <Label htmlFor="pg-cnode">Node</Label>
        <select
          id="pg-cnode"
          name="node"
          value={node}
          onChange={(e) => setNode(e.target.value)}
        >
          {ov.nodes
            .filter((n) => n.status === "online")
            .map((n) => (
              <option key={n.name}>{n.name}</option>
            ))}
        </select>
      </div>
      <div className="space-y-2">
        <Label htmlFor="pg-cid">New ID</Label>
        <Input
          id="pg-cid"
          name="new_id"
          type="number"
          min={100}
          placeholder="next free"
        />
      </div>
      <div className="col-span-2 space-y-2">
        <Label htmlFor="pg-cstorage">Disk storage</Label>
        <select id="pg-cstorage" name="storage" key={node}>
          <option value="">Same as the original</option>
          {storagesFor(ov, node, kind === "lxc" ? "rootdir" : "images").map(
            (s) => (
              <option key={s.name}>{s.name}</option>
            ),
          )}
        </select>
      </div>
      <p className="col-span-2 text-xs text-muted-foreground">
        A full, independent copy of the disks.
      </p>
    </div>
  );
}

// Move a VM disk or container volume to another storage (Proxmox move_disk / move_volume).
export function MoveDiskFields({
  serverId,
  guest,
  ov,
}: {
  serverId: number;
  guest: PveGuest;
  ov: PveOverview;
}) {
  const lxc = guest.kind === "lxc";
  const cfg = useGuestConfig(serverId, guest.vmid);
  const targets = storagesFor(ov, guest.node, lxc ? "rootdir" : "images");
  const [storage, setStorage] = useState(targets[0]?.name ?? "");
  if (cfg === undefined) return <p className="text-sm text-muted-foreground">Reading the disks…</p>;
  const movable = (cfg?.disks ?? []).filter((d) => !d.cdrom);
  return (
    <div className="grid grid-cols-2 gap-3">
      <div className="col-span-2 space-y-2">
        <Label htmlFor="pg-mdisk">{lxc ? "Volume" : "Disk"}</Label>
        {movable.length ? (
          <select id="pg-mdisk" name="disk" required>
            {movable.map((d) => (
              <option key={d.key} value={d.key}>
                {d.key}
                {d.path ? ` (${d.path})` : ""} · {d.volume}
                {d.size ? ` · ${d.size}` : ""}
              </option>
            ))}
          </select>
        ) : (
          <p className="text-xs text-primary">No movable {lxc ? "volume" : "disk"} found on this guest.</p>
        )}
      </div>
      <div className={(!lxc && isFileStorage(ov, storage) ? "" : "col-span-2 ") + "space-y-2"}>
        <Label htmlFor="pg-mstorage">Target storage</Label>
        <select id="pg-mstorage" name="storage" required value={storage} onChange={(e) => setStorage(e.target.value)}>
          {targets.map((s) => (
            <option key={s.name} value={s.name}>
              {s.name} ({s.type})
            </option>
          ))}
        </select>
      </div>
      {!lxc && isFileStorage(ov, storage) && (
        <div className="space-y-2">
          <Label htmlFor="pg-mfmt">Format</Label>
          <select id="pg-mfmt" name="disk_format" defaultValue="">
            <option value="">Default</option>
            <option>raw</option>
            <option>qcow2</option>
            <option>vmdk</option>
          </select>
        </div>
      )}
      <label className="col-span-2 flex items-start gap-2 text-sm">
        <input type="checkbox" name="delete_source" className="mt-0.5" />
        <span>
          Delete original {lxc ? "volume" : "disk"} after moving
          <span className="block text-xs text-muted-foreground">
            Unticked: Proxmox keeps the original as an unused disk so nothing is lost.
          </span>
        </span>
      </label>
      {!targets.length && (
        <p className="col-span-2 text-xs text-primary">
          No storage on this node can hold {lxc ? "container volumes" : "VM disks"}.
        </p>
      )}
    </div>
  );
}
