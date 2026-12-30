"use client";

import { useCallback, useEffect, useState } from "react";
import { EyeOff, LineChart, SlidersHorizontal } from "lucide-react";
import { MetricChart } from "@/components/monitoring-charts";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, type MonitorService, type MonitorTarget } from "@/lib/api";

type Kind = { label: string; unit?: string }; // unit: only where a value is measured, so levels make sense

// In the order in which they are shown.
export const SERVICE_KINDS: Record<string, Kind> = {
  host: { label: "Host" },
  cpu: { label: "CPU", unit: "%" },
  load: { label: "Load per core", unit: "" },
  mem: { label: "Memory", unit: "%" },
  swap: { label: "Swap", unit: "%" },
  disk: { label: "Disks", unit: "%" },
  inode: { label: "Inodes", unit: "%" },
  io: { label: "Disk I/O", unit: "% busy" },
  net: { label: "Network", unit: "Mbit/s" },
  units: { label: "Systemd services", unit: "failed" },
  unit: { label: "Systemd units" },
  port: { label: "TCP ports" },
  container: { label: "Containers" },
  raid: { label: "RAID and ZFS" },
  smart: { label: "Disk health" },
  temp: { label: "Disk temperature", unit: "°C" },
  db: { label: "Databases" },
  dbconn: { label: "Database connections", unit: "%" },
  dblag: { label: "Database replication", unit: "s" },
};

// The table is cut into few sections: one per kind would be mostly headings.
const SECTIONS: [string, string[]][] = [
  ["System", ["host", "cpu", "load", "mem", "swap", "units"]],
  ["Disks", ["disk", "inode", "io", "raid", "smart", "temp"]],
  ["Network", ["net"]],
  ["Databases", ["db", "dbconn", "dblag"]],
  ["Containers", ["container"]],
  ["Systemd units", ["unit"]],
  ["TCP ports", ["port"]],
];

const STATES = {
  ok: ["OK", "default"],
  warn: ["Warning", "warning"],
  crit: ["Critical", "destructive"],
  unknown: ["Unknown", "outline"],
  pending: ["Pending", "secondary"],
} as const;

export function StateBadge({ state }: { state: keyof typeof STATES }) {
  const [label, variant] = STATES[state];
  return <Badge variant={variant}>{label}</Badge>;
}

type Phase = MonitorService["phase"];

const isDisabled = (s: MonitorService) => s.phase === "disabled" || s.disabled_rule != null;
const isNew = (s: MonitorService) => s.phase === "new" && !isDisabled(s);
const isGone = (s: MonitorService) => s.monitored && s.vanished;
const isProblem = (s: MonitorService) => s.monitored && ["warn", "crit", "unknown"].includes(s.state);

/** Text of a level field to what the API takes: null for blank, undefined when it is not a number. */
export function parseLevel(text: string) {
  if (!text.trim()) return null;
  const n = Number(text.replace(",", "."));
  return Number.isFinite(n) && n >= 0 ? n : undefined;
}

function fmtLevels({ kind, warn, crit }: MonitorService) {
  const unit = SERVICE_KINDS[kind]?.unit;
  if (unit === undefined || (warn == null && crit == null)) return "—";
  return `${warn ?? "off"} / ${crit ?? "off"} ${unit}`.trim();
}

function ServiceHistory({ service, onDismiss }: { service: MonitorService; onDismiss: () => void }) {
  const [timeframe, setTimeframe] = useState("6h");
  const [points, setPoints] = useState<{ at: string; value: number | null }[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    setError("");
    api<{ at: string; value: number | null }[]>(
      `/monitoring/targets/${service.target_id}/services/history?key=${encodeURIComponent(service.key)}&timeframe=${timeframe}`,
    )
      .then((p) => current && setPoints(p))
      .catch((e) => current && setError(e instanceof Error ? e.message : "Could not load the history"));
    return () => {
      current = false;
    };
  }, [service.target_id, service.key, timeframe]);

  const unit = SERVICE_KINDS[service.kind]?.unit ?? "";
  const hasValues = points?.some((p) => p.value != null);
  const level = (label: string, color: string, value: number | null) =>
    value == null || !points ? [] : [{ label, color, values: points.map(() => value) }];
  return (
    <Dialog title={`${service.name} · ${service.target_name}`} className="max-w-3xl" onDismiss={onDismiss}>
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <span className="flex items-center gap-2 text-sm">
            <StateBadge state={service.state} /> {service.summary}
          </span>
          <select
            aria-label="Time range"
            className="h-9 rounded-md border bg-background pr-8 pl-2.5 text-sm"
            value={timeframe}
            onChange={(e) => setTimeframe(e.target.value)}
          >
            <option value="1h">Last hour</option>
            <option value="6h">Last 6 hours</option>
            <option value="24h">Last 24 hours</option>
            <option value="7d">Last 7 days</option>
            <option value="30d">Last 30 days</option>
          </select>
        </div>
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        {!points && !error && <p className="text-sm text-muted-foreground">Loading history…</p>}
        {points && !hasValues && <p className="text-sm text-muted-foreground">No values recorded in this period yet.</p>}
        {points && hasValues && (
          <MetricChart
            title={SERVICE_KINDS[service.kind]?.label ?? service.name}
            times={points.map((p) => p.at)}
            max={unit.startsWith("%") ? 100 : undefined}
            format={(n) => `${Number(n.toFixed(2))} ${unit}`.trim()}
            series={[
              { label: "Value", color: "var(--color-primary)", values: points.map((p) => p.value) },
              ...level("Warning", "#fcd34d", service.warn),
              ...level("Critical", "var(--color-destructive)", service.crit),
            ]}
          />
        )}
      </div>
    </Dialog>
  );
}

type Draft = { phase: Phase; warn: string; crit: string };
type View = "monitored" | "problems" | "review" | "disabled" | "all";

const draftOf = (s: MonitorService): Draft => ({
  phase: s.phase,
  warn: s.override ? String(s.warn ?? "") : "",
  crit: s.override ? String(s.crit ?? "") : "",
});

export function ServicesPanel({
  target,
  isAdmin,
  onChanged,
}: {
  target: MonitorTarget;
  isAdmin: boolean;
  onChanged: () => void;
}) {
  const [services, setServices] = useState<MonitorService[] | null>(null);
  const [view, setView] = useState<View>("monitored");
  const [query, setQuery] = useState("");
  const [drafts, setDrafts] = useState<Record<string, Draft> | null>(null); // null = not editing
  const [history, setHistory] = useState<MonitorService | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const path = `/monitoring/targets/${target.id}/services`;

  const load = useCallback(() => {
    api<MonitorService[]>(path)
      .then((list) => {
        setServices(list);
        setError("");
      })
      .catch((e) => setError(e instanceof Error ? e.message : "Could not load the services"));
  }, [path]);
  useEffect(load, [load, target.last_collected_at]);

  if (!services)
    return error ? (
      <p role="alert" className="text-sm text-destructive">{error}</p>
    ) : (
      <p className="text-sm text-muted-foreground">Loading services…</p>
    );

  const editing = drafts !== null;
  const edit = (s: MonitorService, change: Partial<Draft>) =>
    setDrafts((d) => ({ ...d, [s.key]: { ...(d?.[s.key] ?? draftOf(s)), ...change } }));

  async function save() {
    const body: unknown[] = [];
    for (const s of services!) {
      const d = drafts?.[s.key];
      if (!d) continue;
      const warn = parseLevel(d.warn);
      const crit = parseLevel(d.crit);
      if (warn === undefined || crit === undefined) return setError(`${s.name}: levels must be numbers, or blank`);
      body.push({ key: s.key, phase: d.phase, override: warn != null || crit != null, warn, crit });
    }
    await send(async () => {
      if (body.length) setServices(await api<MonitorService[]>(path, { method: "PUT", body }));
      setDrafts(null);
      setView("monitored");
    });
  }

  async function send(change: () => Promise<void>) {
    setSaving(true);
    setError("");
    try {
      await change();
      onChanged();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not save the services");
    } finally {
      setSaving(false);
    }
  }

  const setPhase = (s: MonitorService, phase: Phase) =>
    send(async () => {
      const own = { override: s.override, warn: s.override ? s.warn : null, crit: s.override ? s.crit : null };
      setServices(await api<MonitorService[]>(path, { method: "PUT", body: [{ key: s.key, phase, ...own }] }));
    });

  const acceptAll = () =>
    send(async () => {
      await api("/monitoring/services/accept", { method: "POST", body: { target_ids: [target.id], forget_vanished: true } });
      setServices(await api<MonitorService[]>(path));
      setView("monitored");
    });

  const q = query.trim().toLowerCase();
  const fresh = services.filter(isNew).length;
  const gone = services.filter(isGone).length;
  const views: [View, string, MonitorService[]][] = [
    ["monitored", "Monitored", services.filter((s) => s.monitored)],
    ["problems", "Problems", services.filter(isProblem)],
    ["review", "To review", services.filter((s) => isNew(s) || isGone(s))],
    ["disabled", "Disabled", services.filter(isDisabled)],
    ["all", "All", services],
  ];
  const shown = views
    .find(([key]) => key === view)![2]
    .filter((s) => !q || `${s.name} ${s.summary}`.toLowerCase().includes(q));

  /** The decision still open on a service, one click away. */
  function action(s: MonitorService) {
    const button = (label: string, phase: Phase) => (
      <Button type="button" size="sm" variant="outline" disabled={saving} aria-label={`${label} ${s.name}`} onClick={() => setPhase(s, phase)}>
        {label}
      </Button>
    );
    if (s.disabled_rule != null) return null;
    if (isGone(s)) return button("Remove", "new");
    return s.phase === "monitored" ? null : button("Monitor", "monitored");
  }

  return (
    <div className="space-y-4">
      {!editing && fresh + gone > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-card px-4 py-3 text-sm">
          <p className="max-w-2xl">
            {fresh > 0 && (
              <>
                <strong className="font-semibold">{fresh} new</strong>, not monitored until accepted.{" "}
              </>
            )}
            {gone > 0 && (
              <>
                <strong className="font-semibold">{gone} vanished</strong>, still alerting until removed.
              </>
            )}
          </p>
          <div className="flex flex-wrap gap-2">
            {view !== "review" && (
              <Button type="button" size="sm" variant="outline" onClick={() => setView("review")}>
                Review
              </Button>
            )}
            {isAdmin && (
              <Button type="button" size="sm" disabled={saving} onClick={acceptAll}>
                {gone === 0 ? "Monitor all" : fresh === 0 ? "Remove vanished" : `Monitor ${fresh}, remove ${gone}`}
              </Button>
            )}
          </div>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <div className="tab-list mr-auto" role="group" aria-label="Services shown">
          {views.map(([key, label, list]) => (
            <button key={key} type="button" className="tab" aria-pressed={view === key} onClick={() => setView(key)}>
              {label} <span className="tab-count">{list.length}</span>
            </button>
          ))}
        </div>
        <Input
          type="search"
          aria-label="Search services"
          placeholder="Search disk, unit, port…"
          className="sm:w-56"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        {isAdmin && !editing && services.length > 0 && (
          <Button
            type="button"
            variant="outline"
            onClick={() => {
              setDrafts({});
              setView("all");
            }}
          >
            <SlidersHorizontal /> Choose services
          </Button>
        )}
        {editing && (
          <>
            <Button
              type="button"
              variant="outline"
              onClick={() => {
                setDrafts(null);
                setView("monitored");
                setError("");
              }}
            >
              Cancel
            </Button>
            <Button type="button" disabled={saving} onClick={save}>
              {saving ? "Saving…" : "Save services"}
            </Button>
          </>
        )}
      </div>
      {editing && (
        <p className="text-sm text-muted-foreground">
          Tick what to watch; what you untick is disabled. Leave both levels blank to use the defaults, shown in grey. With only one filled in, the
          other is off.
        </p>
      )}
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      {shown.length === 0 && (
        <p className="py-6 text-center text-sm text-muted-foreground">
          {services.length === 0
            ? "Services appear here after the first report."
            : view === "problems" && !q
              ? "No problems on this host."
              : view === "review" && !q
                ? "Nothing to review: every service found has been decided on."
              : "No service matches."}
        </p>
      )}
      {SECTIONS.map(([title, kinds]) => {
        const rows = shown
          .filter((s) => kinds.includes(s.kind))
          .sort(
            (a, b) =>
              kinds.indexOf(a.kind) - kinds.indexOf(b.kind) || a.name.localeCompare(b.name, undefined, { numeric: true }),
          );
        if (!rows.length) return null;
        return (
          <section key={title} className="space-y-2">
            <h3 className="text-sm font-semibold">{title}</h3>
            <Table aria-label={`${title} services`} className="table-fixed">
              <TableHeader>
                <TableRow>
                  {editing && (
                    <TableHead className="w-12">
                      <span className="sr-only">Monitored</span>
                    </TableHead>
                  )}
                  <TableHead className="w-32">State</TableHead>
                  <TableHead>Service</TableHead>
                  <TableHead className="w-[36%]">Now</TableHead>
                  <TableHead className={editing ? "w-52" : "w-40"}>Warning / critical</TableHead>
                  {!editing && (
                    <TableHead className="w-36">
                      <span className="sr-only">Actions</span>
                    </TableHead>
                  )}
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((s) => {
                  const d = drafts?.[s.key] ?? draftOf(s);
                  const measured = SERVICE_KINDS[s.kind]?.unit !== undefined;
                  return (
                    <TableRow key={s.key}>
                      {editing && (
                        <TableCell>
                          <input
                            type="checkbox"
                            aria-label={`Monitor ${s.name}`}
                            checked={d.phase === "monitored" && s.disabled_rule == null}
                            disabled={s.disabled_rule != null}
                            onChange={(e) =>
                              edit(s, { phase: e.target.checked ? "monitored" : s.phase === "new" ? "new" : "disabled" })
                            }
                          />
                        </TableCell>
                      )}
                      <TableCell data-label="State">
                        {isDisabled(s) ? (
                          <span className="text-xs text-muted-foreground">
                            {s.disabled_rule != null ? "Disabled by a rule" : "Disabled"}
                          </span>
                        ) : (
                          <span className="inline-flex flex-wrap items-center gap-1.5">
                            <StateBadge state={s.state} />
                            {isNew(s) && <span className="text-xs text-primary">new</span>}
                            {isGone(s) && <span className="text-xs text-muted-foreground">vanished</span>}
                          </span>
                        )}
                      </TableCell>
                      <TableCell data-label="Service" className="font-medium break-words whitespace-normal">
                        {s.name}
                      </TableCell>
                      <TableCell data-label="Now" className="break-words whitespace-normal text-secondary-foreground">
                        {s.summary || "—"}
                        {isProblem(s) && (
                          <span className="block text-xs text-muted-foreground">
                            since {new Date(s.changed_at).toLocaleString()}
                          </span>
                        )}
                      </TableCell>
                      <TableCell data-label="Levels" className="font-mono text-xs">
                        {editing && measured ? (
                          <span className="flex items-center gap-1.5">
                            {(["warn", "crit"] as const).map((level) => (
                              <Input
                                key={level}
                                inputMode="decimal"
                                className="w-20"
                                aria-label={`${level === "warn" ? "Warning" : "Critical"} level of ${s.name}`}
                                placeholder={d.warn.trim() || d.crit.trim() ? "off" : s.override ? "default" : String(s[level] ?? "off")}
                                value={d[level]}
                                onChange={(e) => edit(s, { [level]: e.target.value })}
                              />
                            ))}
                          </span>
                        ) : (
                          <span>
                            {fmtLevels(s)}
                            {s.override && <span className="block font-sans text-muted-foreground">own levels</span>}
                            {s.level_rule != null && <span className="block font-sans text-muted-foreground">from a rule</span>}
                          </span>
                        )}
                      </TableCell>
                      {!editing && (
                        <TableCell className="text-right whitespace-nowrap">
                          {isAdmin && action(s)}
                          {measured && s.monitored && !s.vanished && (
                            <Button
                              type="button"
                              size="icon-sm"
                              variant="ghost"
                              title="History"
                              aria-label={`History of ${s.name}`}
                              onClick={() => setHistory(s)}
                            >
                              <LineChart />
                            </Button>
                          )}
                          {isAdmin && !isDisabled(s) && (
                            <Button
                              type="button"
                              size="icon-sm"
                              variant="ghost"
                              title="Disable and hide"
                              aria-label={`Disable ${s.name}`}
                              disabled={saving}
                              onClick={() => setPhase(s, "disabled")}
                            >
                              <EyeOff />
                            </Button>
                          )}
                        </TableCell>
                      )}
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </section>
        );
      })}
      {history && <ServiceHistory service={history} onDismiss={() => setHistory(null)} />}
    </div>
  );
}
