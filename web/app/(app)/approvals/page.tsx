"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { ListChecks } from "lucide-react";
import { EmptyState, PageHeader } from "@/components/ui/page";
import { ClearFilters, SearchBox, usePagination } from "@/components/ui/inventory";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { ResultBlock } from "@/components/exec-panel";
import { extractUPID, TaskStatusDialog } from "@/components/pve-snapshots";
import { api, type Approval } from "@/lib/api";
import { useUser } from "@/lib/user-context";

const STATUS = {
  pending: "secondary",
  running: "secondary",
  executed: "default",
  denied: "destructive",
  expired: "outline",
} as const;

function PendingCard({ a, onDone, onError }: { a: Approval; onDone: () => void; onError: (m: string) => void }) {
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const canPassword = a.command.trimStart().startsWith("sudo ");

  async function decide(approve: boolean) {
    setBusy(true);
    onError("");
    try {
      await api(`/approvals/${a.id}/${approve ? "approve" : "deny"}`, {
        method: "POST",
        body: approve ? { password } : undefined,
      });
      setPassword(""); // la password non resta nella pagina
    } catch (err) {
      onError(err instanceof Error ? err.message : "Failed");
    } finally {
      setBusy(false);
      onDone();
    }
  }

  return (
    <Card className="border-l-2 border-l-primary">
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2">
          <span>{a.host_name}</span>
          <Badge variant="outline">{a.class}</Badge>
          <span className="text-xs font-normal text-muted-foreground">
            requested by {a.user_email} via {a.via} · {new Date(a.created_at).toLocaleString()}
          </span>
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-3">
        <pre className="overflow-auto rounded-lg border bg-background p-4 font-mono text-sm leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">
          {a.command}
        </pre>
        <div className="flex flex-wrap items-center gap-2">
          {canPassword && (
            <Input
              type="password"
              autoComplete="off"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              aria-label="Sudo password"
              placeholder="Sudo password (unless NOPASSWD)"
              className="max-w-xs"
            />
          )}
          <Button disabled={busy} onClick={() => decide(true)}>
            {busy ? "Running…" : "Approve and run"}
          </Button>
          <Button variant="outline" disabled={busy} onClick={() => decide(false)}>
            Deny
          </Button>
        </div>
        {canPassword && (
          <p className="text-xs text-muted-foreground">The password is used for this run only and is never stored.</p>
        )}
      </CardContent>
    </Card>
  );
}

export default function ApprovalsPage() {
  const router = useRouter();
  const role = useUser().role;
  const isAdmin = role === "admin";
  const canView = isAdmin || role === "operator"; // an operator sees their own requests, an administrator decides
  const [items, setItems] = useState<Approval[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const load = useCallback(() => {
    api<Approval[]>("/approvals")
      .then(setItems)
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false));
  }, []);
  useEffect(() => {
    if (!canView) {
      router.replace("/hosts/");
      return;
    }
    load();
    const t = setInterval(load, 5000); // nuove richieste dall'AI compaiono da sole
    return () => clearInterval(t);
  }, [canView, load, router]);

  const [query, setQuery] = useState("");
  const [status, setStatus] = useState("");
  const [inspectTask, setInspectTask] = useState<{ serverId: number; upid: string } | null>(null);
  const pending = items.filter((a) => a.status === "pending");
  const history = items.filter((a) => a.status !== "pending");
  const shown = history.filter(
    (a) =>
      (!status || a.status === status) &&
      [a.host_name, a.user_email, a.decided_by, a.command, a.id, a.via]
        .join(" ")
        .toLowerCase()
        .includes(query.trim().toLowerCase()),
  );
  const page = usePagination("approvals", shown, [query, status]);
  if (!canView) return null;
  return (
    <section className="space-y-6">
      <PageHeader
        title="Approvals"
        description="Review sensitive/destructive AI/MCP actions and operator requests. Requests expire after one hour."
      />
      {loading && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading approvals…
        </p>
      )}
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="space-y-3">
        <h2 className="text-xl">Pending ({pending.length})</h2>
        {!loading && !error && pending.length === 0 && <EmptyState icon={ListChecks} title="No pending requests" />}
        {pending.map((a) =>
          isAdmin ? (
            <PendingCard key={a.id} a={a} onDone={load} onError={setError} />
          ) : (
            <div key={a.id} className="flex flex-wrap items-center gap-2 rounded-xl border bg-card p-4 text-sm">
              <Badge variant="secondary">waiting for an administrator</Badge>
              <span className="font-mono text-xs text-muted-foreground">#{a.id}</span>
              <span className="font-medium">{a.host_name}</span>
              <code className="font-mono text-xs">{a.command}</code>
            </div>
          ),
        )}
      </div>
      {history.length > 0 && (
        <div className="space-y-3">
          <h2 className="text-xl">Recent</h2>
          <div className="inventory-tools scroll-mt-20" ref={page.top}>
            <SearchBox label="Search requests, hosts or users" value={query} onChange={setQuery} />
            <select
              aria-label="Filter recent requests by status"
              value={status}
              onChange={(e) => setStatus(e.target.value)}
            >
              <option value="">All states</option>
              {Object.keys(STATUS)
                .filter((s) => s !== "pending")
                .map((s) => (
                  <option key={s}>{s}</option>
                ))}
            </select>
            {(query || status) && (
              <ClearFilters
                onClick={() => {
                  setQuery("");
                  setStatus("");
                }}
              />
            )}
          </div>
          {!shown.length && <EmptyState icon={ListChecks} title="No matching requests" />}
          {page.items.map((a) => {
            const upid = a.pve_id ? extractUPID(a.result?.stdout) : null;
            return (
              <div key={a.id} className="space-y-2 rounded-xl border bg-card p-4 text-sm">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant={STATUS[a.status]}>{a.status}</Badge>
                  <span className="font-mono text-xs text-muted-foreground">#{a.id}</span>
                  <span className="font-medium">{a.host_name}</span>
                  <code className="font-mono text-xs">{a.command}</code>
                  <span className="text-xs text-muted-foreground">
                    {a.user_email} via {a.via}
                    {a.decided_by ? ` · decided by ${a.decided_by}` : ""}
                  </span>
                  {upid && a.pve_id && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="ml-auto"
                      onClick={() => setInspectTask({ serverId: a.pve_id!, upid })}
                    >
                      Inspect Proxmox task
                    </Button>
                  )}
                </div>
                {a.result && <ResultBlock r={a.result} />}
              </div>
            );
          })}
          {page.pager}
        </div>
      )}
      {inspectTask && (
        <TaskStatusDialog serverId={inspectTask.serverId} upid={inspectTask.upid} close={() => setInspectTask(null)} />
      )}
    </section>
  );
}
