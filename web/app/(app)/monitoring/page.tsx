"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import {
  Activity,
  AlertTriangle,
  ArrowLeft,
  CheckCircle2,
  Plus,
  Radio,
  RefreshCw,
  Server,
  Trash2,
  Wrench,
  XCircle,
} from "lucide-react";
import { MeterBar } from "@/components/monitoring-charts";
import { ChannelDialog, CheckDialog, RuleDialog, TargetDialog } from "@/components/monitoring-dialogs";
import { AgentUpdates } from "@/components/monitoring-agent";
import { SOURCE_LABEL, TargetDetailPanel } from "@/components/monitoring-host";
import { StateBadge } from "@/components/monitoring-services";
import { ServiceRules } from "@/components/monitoring-service-rules";
import { ChannelsSection, DefaultLevels, RulesSection } from "@/components/monitoring-settings";
import { ChecksTable, EventsTable } from "@/components/monitoring-tables";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState, MetricStrip, PageHeader } from "@/components/ui/page";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  api,
  can,
  type AlertChannel,
  type AlertEvent,
  type AlertRule,
  type Host,
  type MonitorService,
  type MonitorServiceRule,
  type MonitorTarget,
  type MonitorThreshold,
  type ServiceCheck,
} from "@/lib/api";
import { useUser } from "@/lib/user-context";

type Tab = "hosts" | "checks" | "history" | "settings";

const TABS: [Tab, string][] = [
  ["hosts", "Hosts"],
  ["checks", "Checks"],
  ["history", "History"],
  ["settings", "Settings"],
];

type Problem = {
  key: string;
  state: "warn" | "crit" | "unknown";
  where: string;
  what: string;
  detail: string;
  since: string | null;
  target: number | null;
};

const WORST = ["crit", "warn", "unknown"];

/** Everything that is not well, whatever found it, the worst first. */
function problemList(services: MonitorService[], checks: ServiceCheck[], rules: AlertRule[]): Problem[] {
  const list: Problem[] = [
    ...services.map((s) => ({
      key: `${s.target_id} ${s.key}`,
      state: s.state as Problem["state"],
      where: s.target_name,
      what: s.name,
      detail: s.summary,
      since: s.changed_at,
      target: s.target_id,
    })),
    ...checks
      .filter((c) => c.enabled && c.last_status === "down")
      .map((c) => ({
        key: `check ${c.id}`,
        state: "crit" as const,
        where: c.target_name || c.host_name || "Check",
        what: c.name,
        detail: c.last_message || "down",
        since: null,
        target: null,
      })),
    ...rules
      .filter((r) => r.enabled)
      .flatMap((r) =>
        r.firing.map((f) => ({
          key: `rule ${r.id} ${f.target_id} ${f.check_id}`,
          state: r.severity === "critical" ? ("crit" as const) : ("warn" as const),
          where: f.name,
          what: r.name,
          detail: "custom rule",
          since: f.since,
          target: f.target_id,
        })),
      ),
  ];
  return list.sort((a, b) => WORST.indexOf(a.state) - WORST.indexOf(b.state));
}

function TargetState({ target: t }: { target: MonitorTarget }) {
  if (!t.enabled) return <Badge variant="secondary">Paused</Badge>;
  if (!t.last_status) return <Badge variant="secondary">Waiting</Badge>;
  if (t.last_status === "error") return <Badge variant="destructive">Down</Badge>;
  const worst = WORST.find((s) => t.services?.[s as Problem["state"]]) as Problem["state"] | undefined;
  return <StateBadge state={worst ?? "ok"} />;
}

function serviceCounts(t: MonitorTarget) {
  const n = t.services ?? {};
  const bad = (
    [
      ["crit", "critical", "text-destructive"],
      ["warn", "warning", "text-amber-300"],
      ["unknown", "unknown", "text-secondary-foreground"],
    ] as const
  ).filter(([state]) => n[state]);
  return (
    <span className="flex flex-wrap gap-x-2 text-xs">
      {bad.map(([state, label, color]) => (
        <span key={state} className={color}>
          {n[state]} {label}
        </span>
      ))}
      <span className="text-muted-foreground">{n.ok ?? 0} OK</span>
      {!!t.discovery?.new && <span className="text-primary">{t.discovery.new} new</span>}
      {!!t.discovery?.vanished && <span className="text-secondary-foreground">{t.discovery.vanished} vanished</span>}
    </span>
  );
}

export default function MonitoringPage() {
  const user = useUser();
  const router = useRouter();
  const isAdmin = user.role === "admin";
  const canOperate = user.role === "admin" || user.role === "operator";

  const params = useSearchParams();
  const requested = params.get("tab");
  const selectedId = Number(params.get("target")) || null;
  const [tab, setTab] = useState<Tab>(TABS.find(([key]) => key === requested)?.[0] ?? "hosts");
  const [hosts, setHosts] = useState<Host[]>([]);
  const [targets, setTargets] = useState<MonitorTarget[]>([]);
  const [problems, setProblems] = useState<MonitorService[]>([]);
  const [checks, setChecks] = useState<ServiceCheck[]>([]);
  const [rules, setRules] = useState<AlertRule[]>([]);
  const [events, setEvents] = useState<AlertEvent[]>([]);
  const [channels, setChannels] = useState<AlertChannel[]>([]);
  const [thresholds, setThresholds] = useState<MonitorThreshold[]>([]);
  const [serviceRules, setServiceRules] = useState<MonitorServiceRule[]>([]);
  const [loading, setLoading] = useState(true);
  const [busyKey, setBusyKey] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [editingTarget, setEditingTarget] = useState<MonitorTarget | null | undefined>(undefined);
  const [editingCheck, setEditingCheck] = useState<ServiceCheck | null | undefined>(undefined);
  const [editingRule, setEditingRule] = useState<AlertRule | null | undefined>(undefined);
  const [editingChannel, setEditingChannel] = useState<AlertChannel | null | undefined>(undefined);

  const load = useCallback(async () => {
    try {
      const [h, t, p, c, r, ev, ch, th, sr] = await Promise.all([
        can(user, "hosts") ? api<Host[]>("/hosts") : [],
        api<MonitorTarget[]>("/monitoring/targets"),
        api<MonitorService[]>("/monitoring/problems"),
        api<ServiceCheck[]>("/monitoring/checks"),
        api<AlertRule[]>("/monitoring/rules"),
        api<AlertEvent[]>("/monitoring/events?limit=50"),
        api<AlertChannel[]>("/monitoring/channels"),
        api<MonitorThreshold[]>("/monitoring/thresholds"),
        api<MonitorServiceRule[]>("/monitoring/service-rules"),
      ]);
      setHosts(h);
      setTargets(t);
      setProblems(p);
      setChecks(c);
      setRules(r);
      setEvents(ev);
      setChannels(ch);
      setThresholds(th);
      setServiceRules(sr);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not load monitoring data");
    } finally {
      setLoading(false);
    }
  }, [user]);

  useEffect(() => {
    load();
    const id = window.setInterval(() => document.hidden || load(), 30000);
    return () => window.clearInterval(id);
  }, [load]);

  /** Runs one action of a row, with its outcome shown above the page. */
  async function act(key: string, action: () => Promise<string>) {
    setBusyKey(key);
    setError("");
    setNotice("");
    try {
      const message = await action();
      await load();
      setNotice(message);
    } catch (err) {
      setError(err instanceof Error ? err.message : "The action failed");
    } finally {
      setBusyKey("");
    }
  }

  const pollTarget = (t: MonitorTarget) =>
    act(`poll-${t.id}`, async () => {
      const res = await api<MonitorTarget>(`/monitoring/targets/${t.id}/poll`, { method: "POST" });
      if (res.last_status !== "ok") throw new Error(`"${t.name}" did not answer: ${res.last_error || "unreachable"}`);
      return `"${t.name}" is up to date.`;
    });

  const acceptAll = () =>
    act("accept", async () => {
      await api("/monitoring/services/accept", { method: "POST", body: { target_ids: toReview.map((t) => t.id) } });
      return "Every service found is now monitored.";
    });

  const runCheck = (c: ServiceCheck) =>
    act(`check-${c.id}`, async () => {
      const res = await api<ServiceCheck>(`/monitoring/checks/${c.id}/run`, { method: "POST" });
      return `Check "${c.name}": ${res.last_status.toUpperCase()} (${res.last_latency_ms} ms) — ${res.last_message}`;
    });

  const testChannel = (ch: AlertChannel) =>
    act(`test-${ch.id}`, async () => {
      const res = await api<{ ok: boolean; error?: string }>(`/monitoring/channels/${ch.id}/test`, { method: "POST" });
      if (!res.ok) throw new Error(`Channel "${ch.name}" test failed: ${res.error ?? "error"}`);
      return `Test alert delivered to "${ch.name}".`;
    });

  async function remove(path: string, label: string) {
    if (!window.confirm(`Delete ${label}?`)) return false;
    setError("");
    try {
      await api(path, { method: "DELETE" });
      await load();
      return true;
    } catch (err) {
      setError(err instanceof Error ? err.message : `Could not delete ${label}`);
      return false;
    }
  }

  const selected = selectedId ? targets.find((t) => t.id === selectedId) : undefined;
  // An agent that never reported monitors nothing: it is kept apart, or it reads as one more monitored host.
  const missing = targets.filter((t) => t.kind === "agent" && !t.last_collected_at);
  const monitored = targets.filter((t) => !missing.includes(t));
  const toReview = monitored.filter((t) => t.enabled && t.discovery?.new);
  const newServices = toReview.reduce((n, t) => n + t.discovery!.new, 0);
  const wrong = problemList(problems, checks, rules);
  const critical = wrong.filter((p) => p.state === "crit").length;
  const warnings = wrong.filter((p) => p.state === "warn").length;
  const down = targets.filter((t) => t.enabled && t.last_status === "error").length;
  const checksDown = checks.filter((c) => c.enabled && c.last_status === "down").length;
  const notified = channels.some((c) => c.enabled);

  const messages = (
    <>
      {error && (
        <p role="alert" className="rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-sm text-destructive">
          {error}
        </p>
      )}
      {notice && (
        <p role="status" className="rounded-lg border bg-card px-3 py-2 text-sm text-foreground">
          {notice}
        </p>
      )}
      {loading && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading monitoring…
        </p>
      )}
    </>
  );

  const dialogs = (
    <>
      {editingTarget !== undefined && (
        <TargetDialog
          initial={editingTarget}
          hosts={hosts}
          onDismiss={() => setEditingTarget(undefined)}
          onSaved={() => {
            setEditingTarget(undefined);
            load();
          }}
        />
      )}
      {editingCheck !== undefined && (
        <CheckDialog
          initial={editingCheck}
          targets={targets}
          onDismiss={() => setEditingCheck(undefined)}
          onSaved={() => {
            setEditingCheck(undefined);
            load();
          }}
        />
      )}
      {editingRule !== undefined && (
        <RuleDialog
          initial={editingRule}
          targets={targets}
          checks={checks}
          channels={channels}
          onDismiss={() => setEditingRule(undefined)}
          onSaved={() => {
            setEditingRule(undefined);
            load();
          }}
        />
      )}
      {editingChannel !== undefined && (
        <ChannelDialog
          initial={editingChannel}
          onDismiss={() => setEditingChannel(undefined)}
          onSaved={() => {
            setEditingChannel(undefined);
            load();
          }}
        />
      )}
    </>
  );

  if (selectedId)
    return (
      <section className="space-y-6">
        <PageHeader title={selected?.name ?? "Monitored host"} description={selected && <TargetState target={selected} />}>
          <Button variant="outline" size="sm" asChild>
            <Link href="/monitoring/">
              <ArrowLeft /> Monitoring
            </Link>
          </Button>
          {selected && isAdmin && (
            <>
              <Button type="button" variant="outline" size="sm" onClick={() => setEditingTarget(selected)}>
                <Wrench /> Edit
              </Button>
              <Button
                type="button"
                variant="destructive"
                size="sm"
                onClick={async () => {
                  if (await remove(`/monitoring/targets/${selected.id}`, `"${selected.name}" and its history`))
                    router.replace("/monitoring/");
                }}
              >
                <Trash2 /> Delete
              </Button>
            </>
          )}
        </PageHeader>
        {messages}
        {!loading && !selected && !error && <p className="text-muted-foreground">This host is not monitored any more.</p>}
        {selected && (
          <TargetDetailPanel
            target={selected}
            isAdmin={isAdmin}
            canOperate={canOperate}
            polling={busyKey === `poll-${selected.id}`}
            onPoll={() => pollTarget(selected)}
            onChanged={load}
          />
        )}
        {dialogs}
      </section>
    );

  return (
    <section className="space-y-6">
      <PageHeader title="Monitoring" description="What is wrong now, and the state of every host">
        <Button type="button" variant="outline" size="sm" className="mobile-icon" title="Refresh" onClick={load}>
          <RefreshCw /> <span className="max-sm:sr-only">Refresh</span>
        </Button>
        {isAdmin && tab === "hosts" && (
          <Button type="button" size="sm" onClick={() => setEditingTarget(null)}>
            <Plus /> Add host
          </Button>
        )}
        {isAdmin && tab === "checks" && (
          <Button type="button" size="sm" onClick={() => setEditingCheck(null)}>
            <Plus /> Add check
          </Button>
        )}
      </PageHeader>
      {messages}

      <MetricStrip
        metrics={[
          { icon: XCircle, label: "Critical", value: critical, alert: critical > 0 },
          { icon: AlertTriangle, label: "Warnings", value: warnings },
          { icon: Server, label: "Hosts", value: monitored.length, detail: down ? `${down} down` : monitored.length ? "all answering" : "none reporting", alert: down > 0 },
          { icon: Radio, label: "Checks", value: checks.length, detail: checksDown ? `${checksDown} down` : "none down", alert: checksDown > 0 },
        ]}
      />

      <div className="tab-list section-tabs" role="tablist" aria-label="Monitoring sections">
        {TABS.map(([key, label]) => (
          <button key={key} type="button" role="tab" aria-selected={tab === key} onClick={() => setTab(key)} className="tab shrink-0">
            {label}
          </button>
        ))}
      </div>

      {!loading && tab === "hosts" && (
        <div role="tabpanel" aria-label="Hosts" className="space-y-8">
          {newServices > 0 && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-card px-4 py-3 text-sm">
              <p>
                <strong className="font-semibold">
                  {newServices} new {newServices === 1 ? "service" : "services"}
                </strong>{" "}
                on {toReview.length} {toReview.length === 1 ? "host" : "hosts"}, not monitored until accepted. Open a host to
                review them one by one.
              </p>
              {isAdmin && (
                <Button type="button" size="sm" disabled={busyKey === "accept"} onClick={acceptAll}>
                  Monitor all
                </Button>
              )}
            </div>
          )}
          <AgentUpdates targets={targets} isAdmin={isAdmin} onChanged={load} />
          {targets.length + checks.length > 0 && (
            <div className="space-y-3">
              <h2 className="text-base font-semibold">Problems</h2>
              {wrong.length === 0 ? (
                <p className="flex items-center gap-3 border-y py-4 text-sm text-secondary-foreground">
                  <CheckCircle2 className="size-5 text-success" /> Everything monitored is fine.
                </p>
              ) : (
                <Table aria-label="Problems">
                  <TableHeader>
                    <TableRow>
                      <TableHead>State</TableHead>
                      <TableHead>Host</TableHead>
                      <TableHead>Service</TableHead>
                      <TableHead>Detail</TableHead>
                      <TableHead>Since</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {wrong.map((p) => (
                      <TableRow key={p.key}>
                        <TableCell data-label="State">
                          <StateBadge state={p.state} />
                        </TableCell>
                        <TableCell data-label="Host" className="font-medium">
                          {p.target ? (
                            <Link className="hover:text-primary hover:underline" href={`/monitoring/?target=${p.target}`}>
                              {p.where}
                            </Link>
                          ) : (
                            p.where
                          )}
                        </TableCell>
                        <TableCell data-label="Service">{p.what}</TableCell>
                        <TableCell data-label="Detail" className="max-w-md break-words whitespace-normal text-secondary-foreground">
                          {p.detail}
                        </TableCell>
                        <TableCell data-label="Since" className="text-xs text-muted-foreground">
                          {p.since ? new Date(p.since).toLocaleString() : "—"}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              )}
              {!notified && (
                <p className="text-sm text-muted-foreground">
                  Nobody is notified: no channel is enabled.{" "}
                  <button type="button" className="text-primary hover:underline" onClick={() => setTab("settings")}>
                    Open Settings
                  </button>
                </p>
              )}
            </div>
          )}

          {targets.length === 0 ? (
            <EmptyState
              title="No monitored hosts yet"
              icon={Activity}
              description="Install the agent on a Linux host, or follow a device over SNMP or an existing Prometheus node_exporter."
            >
              {isAdmin && (
                <Button type="button" onClick={() => setEditingTarget(null)}>
                  <Plus /> Add host
                </Button>
              )}
            </EmptyState>
          ) : monitored.length > 0 && (
            <div className="space-y-3">
              <h2 className="text-base font-semibold">Hosts</h2>
              <Table aria-label="Monitored hosts">
                <TableHeader>
                  <TableRow>
                    <TableHead>Host</TableHead>
                    <TableHead>State</TableHead>
                    <TableHead>Services</TableHead>
                    <TableHead>CPU</TableHead>
                    <TableHead>RAM</TableHead>
                    <TableHead>Disk</TableHead>
                    <TableHead>Last report</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {monitored.map((t) => (
                    <TableRow key={t.id}>
                      <TableCell>
                        <Link className="font-medium hover:text-primary hover:underline" href={`/monitoring/?target=${t.id}`}>
                          {t.name}
                        </Link>
                        <span className="block text-xs font-normal text-muted-foreground">
                          {SOURCE_LABEL[t.kind]}
                          {t.address && ` · ${t.address}`}
                        </span>
                      </TableCell>
                      <TableCell data-label="State">
                        <TargetState target={t} />
                      </TableCell>
                      <TableCell data-label="Services">{serviceCounts(t)}</TableCell>
                      <TableCell data-label="CPU">
                        <MeterBar value={t.last_snapshot?.cpu_pct} />
                      </TableCell>
                      <TableCell data-label="RAM">
                        <MeterBar value={t.last_snapshot?.mem_pct} />
                      </TableCell>
                      <TableCell data-label="Disk">
                        <MeterBar value={t.last_snapshot?.disk_pct} />
                      </TableCell>
                      <TableCell data-label="Last report" className="text-xs text-muted-foreground">
                        {t.last_collected_at ? new Date(t.last_collected_at).toLocaleString() : "—"}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
          {missing.length > 0 && (
            <section className="space-y-3" aria-label="Agent not installed">
              <div>
                <h2 className="text-base font-semibold">Agent not installed</h2>
                <p className="text-sm text-muted-foreground">
                  These hosts have never sent a report, so they are not monitored. Removing one here does not touch its SSH
                  connection in Hosts.
                </p>
              </div>
              <ul className="divide-y border-y">
                {missing.map((t) => {
                  const twin = monitored.find((m) => m.kind === "agent" && t.host_id !== null && m.host_id === t.host_id);
                  return (
                    <li key={t.id} className="flex flex-wrap items-center justify-between gap-3 py-3 text-sm">
                      <div className="min-w-0">
                        <span className="font-medium">{t.name}</span>
                        <span className="block text-xs text-muted-foreground">
                          {[t.address, twin && `duplicate: already monitored as "${twin.name}"`].filter(Boolean).join(" · ")}
                        </span>
                      </div>
                      {isAdmin && (
                        <div className="flex gap-2">
                          {!twin && (
                            <Button variant="outline" size="sm" asChild>
                              <Link href={`/monitoring/?target=${t.id}`} aria-label={`Install the agent on ${t.name}`}>
                                Install agent
                              </Link>
                            </Button>
                          )}
                          <Button
                            type="button"
                            variant="outline"
                            size="sm"
                            aria-label={`Remove ${t.name} from monitoring`}
                            onClick={() => remove(`/monitoring/targets/${t.id}`, `"${t.name}" from monitoring, with its old history`)}
                          >
                            <Trash2 /> Remove
                          </Button>
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            </section>
          )}
        </div>
      )}

      {!loading && tab === "checks" && (
        <div role="tabpanel" aria-label="Checks" className="space-y-4">
          <p className="text-sm text-muted-foreground">
            What OpsGate tries from its own side: a web page or a TCP port. You are alerted when one goes down.
          </p>
          {checks.length === 0 ? (
            <EmptyState title="No checks yet" icon={Radio}>
              {isAdmin && (
                <Button type="button" onClick={() => setEditingCheck(null)}>
                  <Plus /> Add check
                </Button>
              )}
            </EmptyState>
          ) : (
            <ChecksTable
              checks={checks}
              isAdmin={isAdmin}
              canOperate={canOperate}
              busyKey={busyKey}
              onRun={runCheck}
              onEdit={setEditingCheck}
              remove={remove}
            />
          )}
        </div>
      )}

      {!loading && tab === "history" && (
        <div role="tabpanel" aria-label="History">
          {events.length === 0 ? (
            <p className="text-sm text-muted-foreground">No alerts recorded yet.</p>
          ) : (
            <EventsTable events={events} />
          )}
        </div>
      )}

      {!loading && tab === "settings" && (
        <div role="tabpanel" aria-label="Settings" className="space-y-10">
          <DefaultLevels thresholds={thresholds} isAdmin={isAdmin} onSaved={load} />
          <ServiceRules items={serviceRules} isAdmin={isAdmin} onSaved={load} remove={remove} />
          <ChannelsSection
            items={channels}
            isAdmin={isAdmin}
            busyKey={busyKey}
            onEdit={setEditingChannel}
            onTest={testChannel}
            remove={remove}
          />
          <RulesSection items={rules} isAdmin={isAdmin} onEdit={setEditingRule} remove={remove} />
        </div>
      )}
      {dialogs}
    </section>
  );
}
