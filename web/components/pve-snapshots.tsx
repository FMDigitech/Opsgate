"use client";

import { useCallback, useEffect, useState } from "react";
import { Camera, RefreshCw, RotateCcw, Trash2 } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, type PveGuest } from "@/lib/api";

export type PveSnapshot = {
  name: string;
  description?: string;
  snaptime?: number;
  vmstate?: number;
  parent?: string;
};

export type PveTaskStatus = {
  upid: string;
  node: string;
  type: string;
  id?: string;
  status: string;
  exitstatus?: string;
  user?: string;
  starttime?: number;
  log?: string[];
};

export function SnapshotsDialog({
  serverId,
  guest,
  canOperate,
  onQueued,
  onDone,
  close,
}: {
  serverId: number;
  guest: PveGuest;
  canOperate: boolean;
  onQueued: (approvalId: number) => void;
  onDone?: (res: { message?: string; upid?: string }) => void;
  close: () => void;
}) {
  const [items, setItems] = useState<PveSnapshot[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [snapName, setSnapName] = useState("");
  const [description, setDescription] = useState("");
  const [busy, setBusy] = useState("");

  const load = useCallback(() => {
    setLoading(true);
    setError("");
    api<PveSnapshot[]>(`/pve/servers/${serverId}/guests/${guest.vmid}/snapshots`)
      .then(setItems)
      .catch((e) => setError(e instanceof Error ? e.message : "Could not load snapshots"))
      .finally(() => setLoading(false));
  }, [serverId, guest.vmid]);

  useEffect(load, [load]);

  async function queueAction(action: "snapshot" | "rollback_snapshot" | "delete_snapshot", body?: Record<string, string>) {
    setBusy(action + (body?.snap_name ?? ""));
    setError("");
    try {
      const res = await api<{ status?: string; approval_id?: number; message?: string; upid?: string }>(
        `/pve/servers/${serverId}/guests/${guest.vmid}/${action}`,
        {
          method: "POST",
          body,
        },
      );
      if (res.status === "pending_approval" && res.approval_id) onQueued(res.approval_id);
      else onDone?.(res);
      close();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Request failed");
    } finally {
      setBusy("");
    }
  }

  return (
    <Dialog title={`Snapshots · ${guest.name} (${guest.vmid})`} onDismiss={close}>
      <div className="space-y-4">
        <div className="flex items-center justify-between gap-2">
          <p className="text-sm text-muted-foreground">Create, rollback or delete snapshots for this guest.</p>
          <Button type="button" size="sm" variant="outline" onClick={load} disabled={loading}>
            <RefreshCw className="size-3.5" /> Refresh
          </Button>
        </div>

        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}

        {canOperate && (
          <form
            className="grid gap-3 rounded-lg border bg-muted/30 p-3 sm:grid-cols-3"
            onSubmit={(e) => {
              e.preventDefault();
              const body: Record<string, string> = {};
              if (snapName.trim()) body.snap_name = snapName.trim();
              if (description.trim()) body.description = description.trim();
              queueAction("snapshot", body);
            }}
          >
            <div className="space-y-1">
              <Label htmlFor="snap-name">Name (optional)</Label>
              <Input
                id="snap-name"
                placeholder="before-upgrade"
                value={snapName}
                onChange={(e) => setSnapName(e.target.value)}
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="snap-desc">Note (optional)</Label>
              <Input
                id="snap-desc"
                placeholder="Before package update"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </div>
            <div className="flex items-end">
              <Button type="submit" size="sm" className="w-full" disabled={Boolean(busy)}>
                <Camera className="size-3.5" /> Create snapshot
              </Button>
            </div>
          </form>
        )}

        {loading ? (
          <p className="text-sm text-muted-foreground">Loading snapshots…</p>
        ) : items.length === 0 ? (
          <p className="text-sm text-muted-foreground">No snapshots found for this guest.</p>
        ) : (
          <div className="divide-y rounded-lg border">
            {items.map((s) => (
              <div key={s.name} className="flex flex-wrap items-center justify-between gap-2 p-3 text-sm">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="font-mono font-medium">{s.name}</span>
                    {s.vmstate ? <Badge variant="secondary">RAM</Badge> : null}
                    {s.snaptime ? (
                      <span className="text-xs text-muted-foreground">
                        {new Date(s.snaptime * 1000).toLocaleString()}
                      </span>
                    ) : null}
                  </div>
                  {s.description && <p className="mt-0.5 text-xs text-muted-foreground">{s.description}</p>}
                </div>
                {canOperate && (
                  <div className="flex items-center gap-1">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={Boolean(busy)}
                      onClick={() => queueAction("rollback_snapshot", { snap_name: s.name })}
                    >
                      <RotateCcw className="size-3.5" /> Rollback
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="text-destructive hover:text-destructive"
                      disabled={Boolean(busy)}
                      onClick={() => queueAction("delete_snapshot", { snap_name: s.name })}
                    >
                      <Trash2 className="size-3.5" /> Delete
                    </Button>
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </div>
    </Dialog>
  );
}

export function extractUPID(stdout?: string): string | null {
  if (!stdout) return null;
  const m = stdout.match(/UPID:[^\s]+/);
  return m ? m[0] : null;
}

export function TaskStatusDialog({
  serverId,
  upid,
  close,
}: {
  serverId: number;
  upid: string;
  close: () => void;
}) {
  const [task, setTask] = useState<PveTaskStatus | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  const load = useCallback(() => {
    api<PveTaskStatus>(`/pve/servers/${serverId}/tasks/${encodeURIComponent(upid)}`)
      .then((t) => {
        setTask(t);
        setError("");
      })
      .catch((e) => setError(e instanceof Error ? e.message : "Could not load task status"))
      .finally(() => setLoading(false));
  }, [serverId, upid]);

  useEffect(() => {
    load();
  }, [load]);

  useEffect(() => {
    if (!task || task.status !== "running") return;
    const t = window.setInterval(load, 2000);
    return () => window.clearInterval(t);
  }, [task, load]);

  return (
    <Dialog title="Proxmox task status" onDismiss={close}>
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <code className="break-all font-mono text-xs text-muted-foreground">{upid}</code>
          <Button type="button" size="sm" variant="outline" onClick={load}>
            <RefreshCw className="size-3.5" /> Refresh
          </Button>
        </div>
        {loading && !task && <p className="text-sm text-muted-foreground">Loading task status…</p>}
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        {task && (
          <>
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <Badge variant={task.status === "running" ? "secondary" : task.exitstatus === "OK" ? "default" : "destructive"}>
                {task.status === "running" ? "running" : task.exitstatus || task.status}
              </Badge>
              <span className="text-muted-foreground">
                Node <strong className="text-foreground">{task.node}</strong> · Type{" "}
                <strong className="text-foreground">{task.type || "task"}</strong>
                {task.starttime ? ` · Started ${new Date(task.starttime * 1000).toLocaleString()}` : ""}
              </span>
            </div>
            <pre className="max-h-72 overflow-auto rounded-lg border bg-sidebar p-3 font-mono text-xs whitespace-pre-wrap">
              {task.log && task.log.length > 0 ? task.log.join("\n") : "(no log lines yet)"}
            </pre>
          </>
        )}
      </div>
    </Dialog>
  );
}
