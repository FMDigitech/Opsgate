"use client";

import { useState, type ReactNode } from "react";
import { Mail, Plus, Send, Trash2, Webhook, Wrench } from "lucide-react";
import { parseLevel, SERVICE_KINDS } from "@/components/monitoring-services";
import { StatusPill } from "@/components/monitoring-tables";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, type AlertChannel, type AlertRule, type MonitorThreshold } from "@/lib/api";

const OP_LABEL: Record<string, string> = { gt: ">", gte: "≥", lt: "<", lte: "≤", eq: "=" };

export function Section({ title, description, action, children }: { title: string; description: ReactNode; action?: ReactNode; children: ReactNode }) {
  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h2 className="text-base font-semibold">{title}</h2>
          <p className="max-w-2xl text-sm leading-6 text-muted-foreground">{description}</p>
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}

type Draft = { warn: string; crit: string; attempts: string };

/** Levels for every service of a kind, on all hosts, unless the service has its own. */
export function DefaultLevels({ thresholds, isAdmin, onSaved }: { thresholds: MonitorThreshold[]; isAdmin: boolean; onSaved: () => void }) {
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const order = Object.keys(SERVICE_KINDS);
  const rows = [...thresholds].sort((a, b) => order.indexOf(a.kind) - order.indexOf(b.kind));
  const draftOf = (t: MonitorThreshold): Draft =>
    drafts[t.kind] ?? { warn: String(t.warn ?? ""), crit: String(t.crit ?? ""), attempts: String(t.attempts) };

  async function save() {
    const changed = [];
    for (const t of rows) {
      if (!drafts[t.kind]) continue;
      const d = draftOf(t);
      const [warn, crit, attempts] = [parseLevel(d.warn), parseLevel(d.crit), Number(d.attempts)];
      const label = SERVICE_KINDS[t.kind]?.label ?? t.kind;
      if (warn === undefined || crit === undefined) return setError(`${label}: levels must be numbers, or blank`);
      if (!Number.isInteger(attempts) || attempts < 1 || attempts > 20) return setError(`${label}: reports in a row must be 1 to 20`);
      changed.push({ kind: t.kind, warn, crit, attempts });
    }
    setSaving(true);
    setError("");
    try {
      for (const body of changed) await api("/monitoring/thresholds", { method: "PUT", body });
      setDrafts({});
      onSaved();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not save the levels");
    } finally {
      setSaving(false);
    }
  }

  return (
    <Section
      title="Default levels"
      description="Used by every host. A rule below, or the host page, can set others for a single disk or service. A blank level is off."
      action={
        isAdmin && (
          <Button type="button" disabled={saving || Object.keys(drafts).length === 0} onClick={save}>
            {saving ? "Saving…" : "Save levels"}
          </Button>
        )
      }
    >
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      <Table aria-label="Default levels">
        <TableHeader>
          <TableRow>
            <TableHead>Service</TableHead>
            <TableHead>Warning from</TableHead>
            <TableHead>Critical from</TableHead>
            <TableHead>Alert after</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((t) => {
            const { label, unit } = SERVICE_KINDS[t.kind] ?? { label: t.kind };
            const d = draftOf(t);
            const field = (key: keyof Draft, name: string, suffix: string) => (
              <span className="inline-flex items-center gap-2">
                <Input
                  inputMode="decimal"
                  className="w-20"
                  aria-label={`${name}, ${label}`}
                  placeholder="off"
                  disabled={!isAdmin}
                  value={d[key]}
                  onChange={(e) => setDrafts({ ...drafts, [t.kind]: { ...d, [key]: e.target.value } })}
                />
                <span className="text-xs text-muted-foreground">{suffix}</span>
              </span>
            );
            const none = <span className="text-xs text-muted-foreground">up or down only</span>;
            return (
              <TableRow key={t.kind}>
                <TableCell data-label="Service" className="font-medium">{label}</TableCell>
                <TableCell data-label="Warning">{unit === undefined ? none : field("warn", "Warning level", unit)}</TableCell>
                <TableCell data-label="Critical">{unit === undefined ? none : field("crit", "Critical level", unit)}</TableCell>
                <TableCell data-label="Alert after">{field("attempts", "Reports in a row", d.attempts === "1" ? "report" : "reports in a row")}</TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
    </Section>
  );
}

type ListProps<T> = {
  items: T[];
  isAdmin: boolean;
  busyKey: string;
  onEdit: (item: T | null) => void;
  remove: (path: string, label: string) => void;
};

export function ChannelsSection({ items: channels, isAdmin, busyKey, onEdit, remove, onTest }: ListProps<AlertChannel> & { onTest: (ch: AlertChannel) => void }) {
  return (
    <Section
      title="Notification channels"
      description={
        channels.some((c) => c.enabled)
          ? "A service that changes state is notified to every enabled channel that takes alerts."
          : "No channel is enabled: problems show up here, but nobody is notified."
      }
      action={
        isAdmin && (
          <Button type="button" variant="outline" onClick={() => onEdit(null)}>
            <Plus /> Add channel
          </Button>
        )
      }
    >
      {channels.length > 0 && (
        <Table aria-label="Notification channels">
          <TableHeader>
            <TableRow>
              <TableHead>Channel</TableHead>
              <TableHead>Type</TableHead>
              <TableHead>Destination</TableHead>
              <TableHead>Events</TableHead>
              <TableHead>State</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {channels.map((ch) => {
              const cfg = ch.config ?? {};
              const dest =
                ch.kind === "email"
                  ? `${cfg.host ?? ""}:${cfg.port ?? 587} → ${Array.isArray(cfg.to) ? (cfg.to as string[]).join(", ") : ""}`
                  : ch.kind === "telegram"
                    ? `chat ${cfg.chat_id ?? ""}`
                    : String(cfg.url ?? "");
              const evList = ch.events && ch.events.length > 0 ? ch.events : ["alert"];
              return (
                <TableRow key={ch.id}>
                  <TableCell data-label="Channel" className="font-medium">{ch.name}</TableCell>
                  <TableCell data-label="Type">
                    <Badge variant="secondary" className="gap-1 capitalize">
                      {ch.kind === "email" ? <Mail className="size-3" /> : <Webhook className="size-3" />}
                      {ch.kind}
                    </Badge>
                  </TableCell>
                  <TableCell data-label="Destination" className="max-w-sm truncate font-mono text-xs">{dest}</TableCell>
                  <TableCell data-label="Events">
                    <div className="flex flex-wrap gap-1">
                      {evList.map((ev) => (
                        <Badge key={ev} variant="outline" className="text-[10px]">
                          {ev === "backup_failed" ? "backups" : ev === "approval_pending" ? "approvals" : "alerts"}
                        </Badge>
                      ))}
                    </div>
                  </TableCell>
                  <TableCell data-label="State">
                    <Badge variant={ch.enabled ? "default" : "secondary"}>
                      {ch.enabled ? "enabled" : "disabled"}
                    </Badge>
                  </TableCell>
                  <TableCell className="text-right">
                    {isAdmin && (
                      <div className="inline-flex items-center gap-1">
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={busyKey === `test-${ch.id}`}
                          onClick={() => onTest(ch)}
                        >
                          <Send className="size-3.5" /> Test
                        </Button>
                        <Button
                          type="button"
                          size="icon-sm"
                          variant="ghost"
                          title="Edit channel"
                          aria-label={`Edit ${ch.name}`}
                          onClick={() => onEdit(ch)}
                        >
                          <Wrench className="size-3.5" />
                        </Button>
                        <Button
                          type="button"
                          size="icon-sm"
                          variant="ghost"
                          title="Delete channel"
                          aria-label={`Delete ${ch.name}`}
                          onClick={() => remove(`/monitoring/channels/${ch.id}`, `channel "${ch.name}"`)}
                        >
                          <Trash2 className="size-3.5" />
                        </Button>
                      </div>
                    )}
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      )}
    </Section>
  );
}

export function RulesSection({ items: rules, isAdmin, onEdit, remove }: Omit<ListProps<AlertRule>, "busyKey">) {
  return (
    <Section
      title="Custom rules"
      description="Optional. The levels above already alert by themselves; add a rule for a special case, such as another severity or a chosen channel."
      action={
        isAdmin && (
          <Button type="button" variant="outline" onClick={() => onEdit(null)}>
            <Plus /> Add rule
          </Button>
        )
      }
    >
      {rules.length > 0 && (
        <Table aria-label="Alert rules">
          <TableHeader>
            <TableRow>
              <TableHead>Rule</TableHead>
              <TableHead>Scope</TableHead>
              <TableHead>Condition</TableHead>
              <TableHead>Severity</TableHead>
              <TableHead>State</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rules.map((r) => (
              <TableRow key={r.id}>
                <TableCell data-label="Rule" className="font-medium">
                  {r.name}
                  {!r.enabled && <span className="ml-2 text-xs text-muted-foreground">(disabled)</span>}
                </TableCell>
                <TableCell data-label="Scope" className="text-xs">
                  {r.metric === "service_down"
                    ? r.check_name || "All service checks"
                    : r.target_name || "All targets"}
                </TableCell>
                <TableCell data-label="Condition" className="font-mono text-xs">
                  {r.metric === "target_down" || r.metric === "service_down"
                    ? r.metric
                    : `${r.metric} ${OP_LABEL[r.operator] ?? r.operator} ${r.threshold}`}
                  {r.consecutive > 1 ? ` (${r.consecutive}x)` : ""}
                </TableCell>
                <TableCell data-label="Severity">
                  <Badge
                    variant={r.severity === "critical" ? "destructive" : "secondary"}
                    className="capitalize"
                  >
                    {r.severity}
                  </Badge>
                </TableCell>
                <TableCell data-label="State">
                  <StatusPill status={r.state} />
                </TableCell>
                <TableCell className="text-right">
                  {isAdmin && (
                    <div className="inline-flex items-center gap-1">
                      <Button
                        type="button"
                        size="icon-sm"
                        variant="ghost"
                        title="Edit rule"
                        aria-label={`Edit ${r.name}`}
                        onClick={() => onEdit(r)}
                      >
                        <Wrench className="size-3.5" />
                      </Button>
                      <Button
                        type="button"
                        size="icon-sm"
                        variant="ghost"
                        title="Delete rule"
                        aria-label={`Delete ${r.name}`}
                        onClick={() => remove(`/monitoring/rules/${r.id}`, `rule "${r.name}"`)}
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    </div>
                  )}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Section>
  );
}
