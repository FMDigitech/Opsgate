"use client";

import { useEffect, useState } from "react";
import { Activity, RefreshCw, Terminal } from "lucide-react";
import { AgentCommandDialog, agentModules, AgentUpdates } from "@/components/monitoring-agent";
import { fmtBytes, fmtUptime, MetricChart } from "@/components/monitoring-charts";
import { DatabasesPanel } from "@/components/monitoring-databases";
import { ServicesPanel } from "@/components/monitoring-services";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/page";
import { api, type MetricSample, type MonitorTarget } from "@/lib/api";

const PRIMARY = "var(--color-primary, #f97316)";
const SUCCESS = "var(--color-success, #34d399)";
const INFO = "var(--color-secondary-foreground, #d3d5db)";

export const SOURCE_LABEL = { agent: "Agent", snmp: "SNMP", node_exporter: "Prometheus" };

/** The trends of the whole host, loaded only when opened. */
function Trends({ target }: { target: MonitorTarget }) {
  const [timeframe, setTimeframe] = useState("6h");
  const [samples, setSamples] = useState<MetricSample[] | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let current = true;
    setError("");
    api<MetricSample[]>(`/monitoring/targets/${target.id}/metrics?timeframe=${timeframe}`)
      .then((s) => current && setSamples(s))
      .catch((e) => current && setError(e instanceof Error ? e.message : "Could not load metrics"));
    return () => {
      current = false;
    };
  }, [target.id, target.last_collected_at, timeframe]);

  const times = samples?.map((s) => s.collected_at) ?? [];
  return (
    <div className="space-y-4">
      <select
        aria-label="Metric time range"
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
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      {!samples && !error && <p className="text-sm text-muted-foreground">Loading metric history…</p>}
      {samples?.length === 0 && <p className="text-sm text-muted-foreground">No metrics recorded in this period yet.</p>}
      {samples && samples.length > 0 && (
        <div className="grid gap-4 sm:grid-cols-2">
          <MetricChart
            title="CPU usage"
            times={times}
            max={100}
            format={(n) => `${n.toFixed(1)}%`}
            series={[{ label: "CPU", color: PRIMARY, values: samples.map((s) => s.cpu_pct) }]}
          />
          <MetricChart
            title="Memory usage"
            times={times}
            max={100}
            format={(n) => `${n.toFixed(1)}%`}
            series={[{ label: "RAM", color: INFO, values: samples.map((s) => s.mem_pct) }]}
          />
          <MetricChart
            title="Disk usage"
            times={times}
            max={100}
            format={(n) => `${n.toFixed(1)}%`}
            series={[{ label: "Disk", color: PRIMARY, values: samples.map((s) => s.disk_pct) }]}
          />
          <MetricChart
            title="Network throughput"
            times={times}
            format={(n) => fmtBytes(n, true)}
            series={[
              { label: "RX", color: SUCCESS, values: samples.map((s) => s.net_rx_bps) },
              { label: "TX", color: PRIMARY, values: samples.map((s) => s.net_tx_bps) },
            ]}
          />
          {samples.some((s) => typeof s.load1 === "number") && (
            <MetricChart
              title="Load average (1m)"
              times={times}
              format={(n) => n.toFixed(2)}
              series={[{ label: "load1", color: INFO, values: samples.map((s) => s.load1) }]}
            />
          )}
        </div>
      )}
    </div>
  );
}

export function TargetDetailPanel({
  target,
  onPoll,
  onChanged,
  polling,
  isAdmin,
  canOperate,
}: {
  target: MonitorTarget;
  onPoll: () => void;
  onChanged: () => void;
  polling: boolean;
  isAdmin: boolean;
  canOperate: boolean;
}) {
  const [installing, setInstalling] = useState(false);
  const [trends, setTrends] = useState(false);
  const snap = target.last_snapshot;
  const agent = target.kind === "agent";
  const changing = agent && snap?.modules && [...snap.modules].sort().join() !== [...agentModules(target)].sort().join();

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 space-y-1 text-sm text-secondary-foreground">
          <p className="flex flex-wrap gap-x-4 gap-y-1">
            <span>{SOURCE_LABEL[target.kind]}</span>
            {target.address && (
              <span className="font-mono">
                {target.address}
                {target.port ? `:${target.port}` : ""}
              </span>
            )}
            {snap?.uptime_sec != null && <span>Up {fmtUptime(snap.uptime_sec)}</span>}
            <span>
              {target.last_collected_at
                ? `Last report ${new Date(target.last_collected_at).toLocaleString()}`
                : "No report yet"}
            </span>
          </p>
          {changing && <p role="status">The new choice of modules takes effect with the next report.</p>}
          {snap?.sys_descr && <p className="max-w-2xl text-xs text-muted-foreground">{snap.sys_descr}</p>}
          {target.last_error && (
            <p role="alert" className="text-destructive">
              {target.last_error}
            </p>
          )}
        </div>
        <div className="flex flex-wrap gap-2">
          {agent && isAdmin && (
            <Button type="button" size="sm" variant="outline" onClick={() => setInstalling(true)}>
              <Terminal /> Install command
            </Button>
          )}
          {!agent && canOperate && (
            <Button type="button" size="sm" variant="outline" disabled={polling} onClick={onPoll}>
              <RefreshCw className={polling ? "animate-spin" : ""} />
              Poll now
            </Button>
          )}
        </div>
      </div>

      {agent && <AgentUpdates targets={[target]} isAdmin={isAdmin} onChanged={onChanged} />}

      {agent && !target.last_collected_at ? (
        <EmptyState
          title="Waiting for the first report"
          icon={Activity}
          description="Run the install command on the host. Its services appear here by themselves, for you to accept."
        />
      ) : (
        <>
          <ServicesPanel key={target.id} target={target} isAdmin={isAdmin} onChanged={onChanged} />
          <details className="border-t pt-4" onToggle={(e) => setTrends(e.currentTarget.open)}>
            <summary className="mb-4 cursor-pointer text-sm font-semibold">Host trends</summary>
            {trends && <Trends target={target} />}
          </details>
        </>
      )}
      {agent && isAdmin && (
        <DatabasesPanel
          key={`db-${target.id}`}
          targetId={target.id}
          oldAgent={!!snap?.agent_version && Number(snap.agent_version) < 3}
          onChanged={onChanged}
        />
      )}
      {installing && <AgentCommandDialog target={target} onDismiss={() => setInstalling(false)} />}
    </div>
  );
}
