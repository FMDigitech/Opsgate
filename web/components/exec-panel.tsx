"use client";

import { useState } from "react";
import Link from "next/link";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api, type ExecResult, type Host } from "@/lib/api";
import { useUser } from "@/lib/user-context";

const STATUS = {
  ok: "default",
  failed: "destructive",
  denied: "destructive",
  error: "destructive",
  pending_approval: "secondary",
} as const;

export function ResultBlock({ r }: { r: ExecResult }) {
  return (
    <div className="rounded-lg border bg-card p-4 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium [overflow-wrap:anywhere]">{r.host_name}</span>
        <Badge variant={STATUS[r.status]}>{r.status}</Badge>
        {r.exit_code !== null && <span className="text-xs text-muted-foreground">exit {r.exit_code}</span>}
        <span className="text-xs text-muted-foreground">{r.duration_ms} ms</span>
      </div>
      {r.error && <p className="mt-2 text-destructive">{r.error}</p>}
      {r.stdout && (
        <pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap rounded bg-muted p-2 font-mono text-xs">
          {r.stdout}
        </pre>
      )}
      {r.stderr && (
        <pre className="mt-2 max-h-40 overflow-auto whitespace-pre-wrap rounded bg-muted p-2 font-mono text-xs text-destructive">
          {r.stderr}
        </pre>
      )}
      {r.truncated && <p className="mt-1 text-xs text-muted-foreground">Output truncated.</p>}
    </div>
  );
}

export function ExecPanel({ selected, onDone }: { selected: Host[]; onDone?: () => void }) {
  const isAdmin = useUser().role === "admin";
  const [command, setCommand] = useState("");
  const [results, setResults] = useState<ExecResult[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function run(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const res = await api<{ results: ExecResult[] }>("/exec", {
        method: "POST",
        body: { host_ids: selected.map((h) => h.id), command },
      });
      setResults(res.results);
      onDone?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-3">
      <form onSubmit={run} className="flex flex-col gap-2 sm:flex-row">
        <Input
          data-initial-focus
          aria-label="Command"
          value={command}
          onChange={(e) => setCommand(e.target.value)}
          placeholder="uptime"
          className="font-mono"
          required
          maxLength={4096}
        />
        <Button type="submit" disabled={busy || selected.length === 0}>
          {busy ? "Running…" : `Run on ${selected.length} host${selected.length === 1 ? "" : "s"}`}
        </Button>
      </form>
      <p className="text-xs text-muted-foreground">
        {isAdmin ? (
          "Admin manual commands run immediately and are recorded in the audit log."
        ) : (
          <>
            Read-only commands run everywhere. Changes on restricted hosts wait in{" "}
            <Link href="/approvals/" className="underline">
              Approvals
            </Link>
            .
          </>
        )}
      </p>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="space-y-2">
        {results.map((r) => (
          <ResultBlock key={r.host_id} r={r} />
        ))}
      </div>
    </div>
  );
}
