"use client";

import { useState } from "react";
import Link from "next/link";
import {
  Activity,
  Archive,
  Box,
  Camera,
  Copy,
  HardDrive,
  Monitor,
  Pencil,
  Play,
  Power,
  RotateCcw,
  MonitorCog,
  Square,
  Trash2,
} from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Actions, Status } from "@/components/ui/inventory";
import { api, type PveGuest, type PveOverview, type PveServer } from "@/lib/api";
import { useUser } from "@/lib/user-context";
import { gib, StatsDialog } from "@/components/pve-data";
import { CloneBackupFields, MoveDiskFields } from "@/components/pve-provision";
import { changedFields } from "@/components/pve-options";
import { ConfigFields, ConsoleDialog, DeleteFields } from "@/components/pve-manage";
import { SnapshotsDialog, TaskStatusDialog } from "@/components/pve-snapshots";
export function Meter({ value }: { value: number }) {
  return (
    <span aria-hidden className="block h-1.5 min-w-8 flex-1 overflow-hidden rounded-sm bg-secondary">
      <span
        className="block h-full rounded-sm bg-current"
        style={{ width: Math.max(0, Math.min(100, value * 100)) + "%" }}
      />
    </span>
  );
}

function Usage({ label, value, capacity }: { label: string; value: number | null; capacity: string }) {
  return (
    <div className="guest-usage text-xs">
      <div className="flex items-center justify-between gap-1">
        <span className="text-muted-foreground">{label}</span>
        <span className="font-medium">{value == null ? "—" : Math.round(value * 100) + "%"}</span>
      </div>
      <div className={label === "CPU" ? "text-primary" : "text-secondary-foreground"}>
        <Meter value={value ?? 0} />
      </div>
      <span className="text-muted-foreground">{capacity}</span>
    </div>
  );
}

type GuestAction = "start" | "shutdown" | "reboot" | "stop" | "snapshot" | "clone" | "backup" | "config" | "move_disk" | "delete";
// what the dialog calls the action (config is shown as "edit")
const WORD: Partial<Record<GuestAction, string>> = { config: "edit", move_disk: "move disk" };
const ICONS = {
  config: Pencil,
  move_disk: HardDrive,
  delete: Trash2,
  start: Play,
  shutdown: Power,
  reboot: RotateCcw,
  stop: Square,
  snapshot: Camera,
  clone: Copy,
  backup: Archive,
};
const CONFIRM: Record<GuestAction, string> = {
  start: "Start this guest.",
  shutdown: "Ask the guest to shut down cleanly.",
  reboot: "Reboot this guest.",
  stop: "Force stop: the guest is powered off immediately, like pulling the plug. Unsaved data can be lost.",
  snapshot: "Take a snapshot of this guest.",
  clone: "Make a new guest from this one.",
  backup: "Save a compressed backup of this guest.",
  config: "Change this guest's CPU, memory, name, disks, network cards or startup options.",
  move_disk: "Move a disk or container volume to another storage on this node.",
  delete:
    "Permanently delete this guest and its disks. Backups already taken are kept. The guest must be stopped when the request is approved.",
};

// Both views share the same action checks and approval flow.
export function Guest({
  server,
  guest: g,
  canAct,
  ov,
  showServer,
  cards,
}: {
  server: PveServer;
  guest: PveGuest;
  canAct: boolean;
  ov: PveOverview;
  cards: boolean;
  showServer?: boolean; // the all-clusters view says which cluster a guest belongs to
}) {
  const root = useUser().role === "admin"; // stop, snapshot, clone, edit, delete and the console are privileged
  const [panel, setPanel] = useState<GuestAction | null>(null);
  const [stats, setStats] = useState(false);
  const [snapshots, setSnapshots] = useState(false);
  const [console_, setConsole] = useState(false);
  const [approval, setApproval] = useState<number>();
  const [notice, setNotice] = useState<{ message: string; upid?: string } | null>(null);
  const [inspectTask, setInspectTask] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const running = g.status === "running";
  const close = () => {
    if (!busy) {
      setPanel(null);
      setError("");
    }
  };
  async function request(action: GuestAction, body?: Record<string, unknown>) {
    setBusy(true);
    setError("");
    try {
      const r = await api<{ status?: string; approval_id?: number; message?: string; upid?: string }>(
        `/pve/servers/${server.id}/guests/${g.vmid}/${action}`,
        {
          method: "POST",
          body,
        },
      );
      if (r.status === "pending_approval" && r.approval_id) {
        setApproval(r.approval_id);
        setNotice(null);
      } else {
        setApproval(undefined);
        setNotice({ message: r.message || "Applied by Proxmox.", upid: r.upid });
      }
      setPanel(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Request failed");
    } finally {
      setBusy(false);
    }
  }
  const btn = (action: GuestAction, label: string) => {
    const Icon = ICONS[action];
    return (
      <Button
        key={action}
        size="sm"
        variant="ghost"
        className={action === "delete" || action === "stop" ? "text-destructive hover:text-destructive" : ""}
        title={label}
        aria-label={`${label} ${g.name}`}
        onClick={() => setPanel(action)}
      >
        <Icon className="size-4" />
        <span>{label}</span>
      </Button>
    );
  };
  const host = (showServer ? server.name + " / " : "") + g.node;
  return (
    <article aria-label={g.name} className={cards ? "resource-card guest-card" : "guest-row"}>
      <div className="guest-name flex min-w-0 items-center gap-3">
        <span className="resource-icon">{g.kind === "qemu" ? <MonitorCog /> : <Box />}</span>
        <div className="min-w-0">
          <h2 className="truncate text-[15px]" title={g.name}>
            {g.name}
          </h2>
          <div className="mt-1 flex items-center gap-2 text-xs text-muted-foreground">
            <span className="font-mono">
              {g.kind === "qemu" ? "VM" : "LXC"} {g.vmid}
            </span>
            {g.template && <span>Template</span>}
          </div>
        </div>
      </div>
      <Status value={g.status} />
      <div className="guest-location flex min-w-0 items-center justify-between gap-2 text-xs text-muted-foreground">
        <span className="truncate" title={host}>
          {host}
        </span>
        {cards && <span className="shrink-0">{gib(g.maxdisk)} disk</span>}
        <span className="shrink-0">{running ? "Up " + uptime(g.uptime) : "—"}</span>
      </div>
      <div className="guest-metrics">
        <Usage label="CPU" value={running ? g.cpu : null} capacity={g.maxcpu + " vCPU"} />
        <Usage label="RAM" value={running && g.maxmem ? g.mem / g.maxmem : null} capacity={gib(g.maxmem)} />
        {!cards && <span className="guest-disk text-xs text-muted-foreground">Disk {gib(g.maxdisk)}</span>}
      </div>
      <div className={cards ? "resource-actions" : "guest-actions flex items-center justify-end gap-1"}>
        {!g.template && (
          <>
            <Button
              size="sm"
              variant="ghost"
              title="Stats"
              aria-label={`Stats for ${g.name}`}
              onClick={() => setStats(true)}
            >
              <Activity className="size-4" />
              <span>Stats</span>
            </Button>
            <Button
              size="sm"
              variant="ghost"
              title="Snapshots"
              aria-label={`Snapshots for ${g.name}`}
              onClick={() => setSnapshots(true)}
            >
              <Camera className="size-4" />
              <span>Snapshots</span>
            </Button>
          </>
        )}
        {canAct && (
          <>
            {root && !g.template && running && (
              <Button
                size="sm"
                variant="ghost"
                title="Console"
                aria-label={`Console for ${g.name}`}
                onClick={() => setConsole(true)}
              >
                <Monitor className="size-4" />
                <span>Console</span>
              </Button>
            )}
            {!g.template && !running && btn("start", "Start")}
            <div className={cards ? "ml-auto" : ""}>
              <Actions name={g.name}>
                {root && !g.template && btn("config", "Edit")}
                {root && !g.template && btn("move_disk", "Move disk")}
                {root && !g.template && btn("snapshot", "Snapshot")}
                {btn("backup", "Backup")}
                {root && btn("clone", "Clone")}
                {!g.template && running && btn("reboot", "Reboot")}
                {!g.template && running && btn("shutdown", "Shutdown")}
                {root && !g.template && running && btn("stop", "Force stop")}
                {root && !g.template && !running && btn("delete", "Delete")}
              </Actions>
            </div>
          </>
        )}
      </div>
      {approval && (
        <Link className="col-span-full px-4 pb-2 text-xs text-primary underline" href="/approvals/">
          Request #{approval} · Open approvals
        </Link>
      )}
      {notice && (
        <div className="col-span-full flex flex-wrap items-center gap-2 px-4 pb-2 text-xs text-muted-foreground">
          <span>{notice.message}</span>
          {notice.upid && (
            <button type="button" className="text-primary underline" onClick={() => setInspectTask(notice.upid!)}>
              Inspect task
            </button>
          )}
        </div>
      )}
      {stats && (
        <StatsDialog serverId={server.id} vmid={g.vmid} title={`Stats · ${g.name}`} close={() => setStats(false)} />
      )}
      {snapshots && (
        <SnapshotsDialog
          serverId={server.id}
          guest={g}
          canOperate={canAct && root}
          onQueued={(id) => {
            setApproval(id);
            setNotice(null);
          }}
          onDone={(res) => {
            setApproval(undefined);
            setNotice({ message: res.message || "Applied by Proxmox.", upid: res.upid });
          }}
          close={() => setSnapshots(false)}
        />
      )}
      {inspectTask && <TaskStatusDialog serverId={server.id} upid={inspectTask} close={() => setInspectTask(null)} />}
      {console_ && <ConsoleDialog serverId={server.id} guest={g} close={() => setConsole(false)} />}
      {panel && (
        <Dialog
          title={`${(WORD[panel] ?? panel)[0].toUpperCase() + (WORD[panel] ?? panel).slice(1)} · ${g.name}`}
          onDismiss={close}
        >
          <p className="mb-4 text-sm text-muted-foreground">
            {server.name} · {g.node} · {g.kind === "qemu" ? "VM" : "LXC"} {g.vmid}
          </p>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              const body: Record<string, unknown> = {};
              if (panel === "config") Object.assign(body, changedFields(e.currentTarget));
              else
                new FormData(e.currentTarget).forEach((v, k) => {
                  if (v !== "") body[k] = k === "delete_source" ? true : ["new_id", "cores", "memory_mb"].includes(k) ? Number(v) : v;
                });
              if (panel === "config" && !Object.keys(body).length) {
                setError("Nothing was changed.");
                return;
              }
              request(panel, ["clone", "backup", "config", "move_disk", "delete"].includes(panel) ? body : undefined);
            }}
          >
            <p className="text-sm">
              {CONFIRM[panel]}
              {!root && " The request waits for approval before anything reaches Proxmox."}
            </p>
            {(panel === "clone" || panel === "backup") && (
              <CloneBackupFields action={panel} ov={ov} nodeOfGuest={g.node} kind={g.kind} />
            )}
            {panel === "config" && <ConfigFields server={server} guest={g} />}
            {panel === "move_disk" && <MoveDiskFields serverId={server.id} guest={g} ov={ov} />}
            {panel === "delete" && <DeleteFields guest={g} />}
            {error && <p role="alert">{error}</p>}
            <div className="flex flex-wrap justify-end gap-2">
              <Button type="button" variant="outline" disabled={busy} onClick={close}>
                Cancel
              </Button>
              <Button type="submit" variant={panel === "delete" ? "destructive" : "default"} disabled={busy}>
                {busy
                  ? root
                    ? "Running…"
                    : "Sending…"
                  : root
                    ? `${(WORD[panel] ?? panel)[0].toUpperCase() + (WORD[panel] ?? panel).slice(1)}`
                    : `Request ${WORD[panel] ?? panel}`}
              </Button>
            </div>
          </form>
        </Dialog>
      )}
    </article>
  );
}

export function uptime(sec: number) {
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  return d ? `${d}d ${h}h` : h ? `${h}h ${Math.floor((sec % 3600) / 60)}m` : `${Math.floor(sec / 60)}m`;
}
