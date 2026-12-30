"use client";

import { useCallback, useEffect, useState } from "react";
import { Download, History, RefreshCw } from "lucide-react";
import { EmptyState, PageHeader } from "@/components/ui/page";
import { ClearFilters, SearchBox, usePagination } from "@/components/ui/inventory";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, type AuditEntry } from "@/lib/api";

const OUTCOME = { ok: "default", denied: "destructive", error: "destructive", pending: "secondary" } as const;

export default function AuditPage() {
  const [entries, setEntries] = useState<AuditEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const [query, setQuery] = useState("");
  const [outcome, setOutcome] = useState("");
  const [action, setAction] = useState("");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");

  const buildParams = useCallback(
    (extra?: Record<string, string>) => {
      const p = new URLSearchParams({ limit: "500" });
      if (query.trim()) p.set("q", query.trim());
      if (action) p.set("action", action);
      if (outcome) p.set("outcome", outcome);
      if (from) p.set("from", from);
      if (to) p.set("to", `${to}T23:59:59Z`);
      if (extra) {
        for (const [k, v] of Object.entries(extra)) p.set(k, v);
      }
      return p.toString();
    },
    [query, action, outcome, from, to],
  );

  const shown = entries.filter(
    (item) =>
      (!outcome || item.outcome === outcome) &&
      (!action || item.action === action) &&
      [item.actor, item.target, item.ip, item.action].join(" ").toLowerCase().includes(query.trim().toLowerCase()),
  );
  const page = usePagination("audit", shown, [query, outcome, action, from, to]);
  const load = useCallback(() => {
    setLoading(true);
    setError("");
    api<AuditEntry[]>(`/audit?${buildParams()}`)
      .then(setEntries)
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false));
  }, [buildParams]);
  useEffect(() => {
    const t = window.setTimeout(load, 150);
    return () => window.clearTimeout(t);
  }, [load]);

  const hasFilters = Boolean(query || action || outcome || from || to);
  const actions = [...new Set([...entries.map((e) => e.action), action])].filter(Boolean).sort();

  return (
    <section className="space-y-6">
      <PageHeader title="Audit log" description="Sign-ins, commands, approvals and changes">
        <Button variant="outline" size="sm" asChild>
          <a href={`/api/audit?${buildParams({ format: "csv", limit: "1000" })}`} download="opsgate-audit.csv">
            <Download /> CSV
          </a>
        </Button>
        <Button variant="outline" size="sm" asChild>
          <a href={`/api/audit?${buildParams({ format: "json", limit: "1000" })}`} download="opsgate-audit.json">
            <Download /> JSON
          </a>
        </Button>
        <Button variant="outline" size="sm" onClick={load} disabled={loading}>
          <RefreshCw />
          Refresh
        </Button>
      </PageHeader>
      {loading && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading audit…
        </p>
      )}
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <div className="inventory-tools audit-filters scroll-mt-20" ref={page.top}>
        <SearchBox
          label="Search actor, target, IP or action"
          placeholder="Search audit log"
          value={query}
          onChange={setQuery}
        />
        <select aria-label="Filter by action" value={action} onChange={(e) => setAction(e.target.value)}>
          <option value="">All actions</option>
          {actions.map((name) => (
            <option key={name}>{name}</option>
          ))}
        </select>
        <select aria-label="Filter by outcome" value={outcome} onChange={(e) => setOutcome(e.target.value)}>
          <option value="">All outcomes</option>
          {Object.keys(OUTCOME).map((name) => (
            <option key={name}>{name}</option>
          ))}
        </select>
        <Input
          type="date"
          aria-label="From date"
          value={from}
          onChange={(e) => setFrom(e.target.value)}
          className="w-auto max-sm:flex-1"
        />
        <Input
          type="date"
          aria-label="To date"
          value={to}
          onChange={(e) => setTo(e.target.value)}
          className="w-auto max-sm:flex-1"
        />
        {hasFilters && (
          <ClearFilters
            onClick={() => {
              setAction("");
              setOutcome("");
              setQuery("");
              setFrom("");
              setTo("");
            }}
          />
        )}
      </div>
      {!loading && hasFilters && shown.length === 0 && <EmptyState title="No matching events" icon={History} />}
      {shown.length > 0 && (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>When</TableHead>
              <TableHead>Actor</TableHead>
              <TableHead>Action</TableHead>
              <TableHead>Target</TableHead>
              <TableHead>IP</TableHead>
              <TableHead>Outcome</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {page.items.map((e) => (
              <TableRow key={e.id}>
                <TableCell data-label="When" className="whitespace-nowrap">
                  {new Date(e.at).toLocaleString()}
                </TableCell>
                <TableCell data-label="Actor">{e.actor}</TableCell>
                <TableCell data-label="Action" className="font-mono text-[13px] text-primary">
                  {e.action}
                </TableCell>
                <TableCell data-label="Target">{e.target}</TableCell>
                <TableCell data-label="IP" className="font-mono text-xs">
                  {e.ip}
                </TableCell>
                <TableCell data-label="Outcome">
                  <Badge variant={OUTCOME[e.outcome]}>{e.outcome}</Badge>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {page.pager}
      {!loading && !hasFilters && entries.length === 0 && !error && (
        <EmptyState title="No entries yet" icon={History} />
      )}
    </section>
  );
}
