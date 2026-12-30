"use client";

import { CheckCircle2, Play, Trash2, Wrench, XCircle } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { AlertEvent, ServiceCheck } from "@/lib/api";

export function StatusPill({ status }: { status: string }) {
  if (!status) return <Badge variant="secondary">pending</Badge>;
  const ok = status === "ok" || status === "up" || status === "resolved";
  const bad = status === "error" || status === "down" || status === "firing";
  return (
    <Badge variant={ok ? "default" : bad ? "destructive" : "secondary"} className="gap-1 capitalize">
      {ok && <CheckCircle2 className="size-3" />}
      {bad && <XCircle className="size-3" />}
      {status}
    </Badge>
  );
}

export function ChecksTable({
  checks,
  isAdmin,
  canOperate,
  busyKey,
  onRun,
  onEdit,
  remove,
}: {
  checks: ServiceCheck[];
  isAdmin: boolean;
  canOperate: boolean;
  busyKey: string;
  onRun: (c: ServiceCheck) => void;
  onEdit: (c: ServiceCheck) => void;
  remove: (path: string, label: string) => void;
}) {
  return (
      <Table aria-label="Service checks">
        <TableHeader>
          <TableRow>
            <TableHead>Check</TableHead>
            <TableHead>Type</TableHead>
            <TableHead>Target / Endpoint</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Latency</TableHead>
            <TableHead>Message</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {checks.map((c) => {
            const cfg = c.config ?? {};
            const endpoint =
              c.kind === "http"
                ? String(cfg.url ?? "")
                : `${cfg.address ?? ""}:${cfg.port ?? ""}`;
            return (
              <TableRow key={c.id}>
                <TableCell data-label="Check" className="font-medium">{c.name}</TableCell>
                <TableCell data-label="Type">
                  <Badge variant="secondary" className="uppercase">
                    {c.kind}
                  </Badge>
                </TableCell>
                <TableCell data-label="Target / Endpoint" className="max-w-xs truncate font-mono text-xs">{endpoint}</TableCell>
                <TableCell data-label="Status">
                  <StatusPill status={c.last_status} />
                </TableCell>
                <TableCell data-label="Latency" className="font-mono text-xs">{c.last_checked_at ? `${c.last_latency_ms} ms` : "—"}</TableCell>
                <TableCell data-label="Message" className="max-w-xs truncate text-xs text-muted-foreground" title={c.last_message}>
                  {c.last_message || "—"}
                </TableCell>
                <TableCell className="text-right">
                  <div className="inline-flex items-center gap-1">
                    {canOperate && (
                      <Button
                        type="button"
                        size="icon-sm"
                        variant="ghost"
                        title="Run check now"
                        aria-label={`Run ${c.name}`}
                        disabled={busyKey === `check-${c.id}`}
                        onClick={() => onRun(c)}
                      >
                        <Play className="size-3.5" />
                      </Button>
                    )}
                    {isAdmin && (
                      <>
                        <Button
                          type="button"
                          size="icon-sm"
                          variant="ghost"
                          title="Edit check"
                          aria-label={`Edit ${c.name}`}
                          onClick={() => onEdit(c)}
                        >
                          <Wrench className="size-3.5" />
                        </Button>
                        <Button
                          type="button"
                          size="icon-sm"
                          variant="ghost"
                          title="Delete check"
                          aria-label={`Delete ${c.name}`}
                          onClick={() => remove(`/monitoring/checks/${c.id}`, `check "${c.name}"`)}
                        >
                          <Trash2 className="size-3.5" />
                        </Button>
                      </>
                    )}
                  </div>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
  );
}

export function EventsTable({ events }: { events: AlertEvent[] }) {
  return (
      <Table aria-label="Alert events">
        <TableHeader>
          <TableRow>
            <TableHead>Time</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Alert</TableHead>
            <TableHead>Message</TableHead>
            <TableHead>Deliveries</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {events.map((ev) => (
            <TableRow key={ev.id}>
              <TableCell data-label="Time" className="whitespace-nowrap text-xs text-muted-foreground">
                {new Date(ev.created_at).toLocaleString()}
              </TableCell>
              <TableCell data-label="Status">
                <StatusPill status={ev.status} />
              </TableCell>
              <TableCell data-label="Alert" className="font-medium text-xs">{ev.rule_name}</TableCell>
              <TableCell data-label="Message" className="text-xs">{ev.message}</TableCell>
              <TableCell data-label="Deliveries" className="text-xs">
                {ev.deliveries.length === 0 ? (
                  <span className="text-muted-foreground">none</span>
                ) : (
                  <div className="flex flex-wrap gap-1">
                    {ev.deliveries.map((d, i) => (
                      <Badge key={i} variant={d.ok ? "secondary" : "destructive"} title={d.error || "Delivered"}>
                        {d.channel_name}: {d.ok ? "ok" : "err"}
                      </Badge>
                    ))}
                  </div>
                )}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
  );
}
