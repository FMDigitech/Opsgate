"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import Link from "next/link";
import { Activity, Box, FileText, OctagonX, Play, RefreshCw, RotateCcw, Square, SquareTerminal } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  ActiveFilters,
  ClearFilters,
  FilterToggle,
  SearchBox,
  Status,
  useChoice,
  useView,
  ViewSwitch,
} from "./ui/inventory";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Terminal } from "@/components/terminal";
import { api, type DockerContainer, type ExecResult } from "@/lib/api";

// The values one workload can be filtered by, e.g. { host: "web1", stack: "shop", state: "running" }.
export type Facets = Record<string, string>;

export function useWorkloadFilter(key: string) {
  const [query, setQuery] = useState("");
  const [picks, setPicks] = useState<Facets>({});
  const [view, setView] = useView(key);
  const [visibility, setVisibility] = useChoice(key + ".visibility", ["show", "hide"] as const, "hide");
  const hide = visibility === "hide";
  const setHidden = (hide: boolean) => setVisibility(hide ? "hide" : "show");
  const [sort, setSort] = useChoice(key + ".sort", ["default", "name", "state"] as const, "default");
  const reset = () => {
    setQuery("");
    setPicks({});
    setHidden(false);
  };
  const pick = (facet: string, value: string) => setPicks((p) => ({ ...p, [facet]: value }));
  const picked = (row: Facets, except?: string) =>
    Object.entries(picks).every(([facet, value]) => !value || facet === except || row[facet] === value);
  function compare(a: string, b: string, first: string, second: string) {
    if (sort === "default") return 0;
    return (sort === "state" ? first.localeCompare(second) : 0) || a.localeCompare(b, undefined, { numeric: true });
  }
  const matches = (...fields: string[]) => fields.some((f) => f?.toLowerCase().includes(query.trim().toLowerCase()));
  return {
    query,
    setQuery,
    picks,
    pick,
    picked,
    hide,
    setHidden,
    matches,
    view,
    setView,
    reset,
    sort,
    setSort,
    compare,
  };
}

export function WorkloadToolbar({
  filter: f,
  rows,
  facets,
  hideLabel,
  refresh,
  busy,
  summary,
}: {
  filter: ReturnType<typeof useWorkloadFilter>;
  rows: Facets[];
  facets: [facet: string, label: string][]; // the first one (where it runs) is always on screen
  hideLabel: string;
  refresh: () => void;
  busy: boolean;
  summary: string;
}) {
  const [open, setOpen] = useState(false);
  const count = [...Object.values(f.picks), f.hide].filter(Boolean).length;
  const [source, ...others] = facets.map(([facet, label]) => {
    // Only offer values that still match the other filters.
    const values = new Set(rows.filter((r) => f.picked(r, facet)).map((r) => r[facet]));
    const options = [...values.add(f.picks[facet])].filter(Boolean).sort((a, b) => a.localeCompare(b));
    return (
      <select
        key={facet}
        aria-label={label}
        value={f.picks[facet] ?? ""}
        onChange={(e) => {
          f.pick(facet, e.target.value);
          if (facet === "state" && e.target.value) f.setHidden(false);
        }}
      >
        <option value="">{label}</option>
        {options.map((name) => (
          <option key={name}>{name}</option>
        ))}
      </select>
    );
  });
  return (
    <>
      <div className="inventory-tools max-sm:[&>div:first-child]:order-first max-sm:[&>div:first-child]:basis-[70%]">
        <SearchBox label="Search workloads" value={f.query} onChange={f.setQuery} />
        {source}
        <FilterToggle open={open} count={count} toggle={() => setOpen(!open)} />
        <select
          aria-label="Sort workloads"
          value={f.sort}
          className="sm:ml-auto"
          onChange={(e) => f.setSort(e.target.value)}
        >
          <option value="default">Default order</option>
          <option value="name">Name A–Z</option>
          <option value="state">Status</option>
        </select>
        <ViewSwitch view={f.view} onChange={f.setView} />
        <Button
          className="max-sm:order-first"
          variant="outline"
          size="icon"
          title="Refresh"
          aria-label="Refresh"
          disabled={busy}
          onClick={refresh}
        >
          <RefreshCw className={busy ? "motion-safe:animate-spin" : ""} />
        </Button>
      </div>
      {open && (
        <div className="filter-row">
          {others}
          <label className="flex min-h-10 items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={f.hide}
              onChange={(e) => {
                f.setHidden(e.target.checked);
                if (e.target.checked) f.pick("state", "");
              }}
            />
            {hideLabel}
          </label>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span role="status">{summary}</span>
        {!open && (
          <ActiveFilters
            items={[
              ...facets.map(([facet]): [string, () => void] => [f.picks[facet], () => f.pick(facet, "")]),
              [f.hide ? hideLabel : "", () => f.setHidden(false)],
            ]}
          />
        )}
        {(!!count || f.query) && <ClearFilters onClick={f.reset} />}
      </div>
    </>
  );
}

export function WorkloadGrid({ children, view }: { children: ReactNode; view: string }) {
  return <div className={view === "cards" ? "card-grid" : "workload-list"}>{children}</div>;
}

type PodMetrics = {
  timestamp: string;
  window: string;
  containers: { name: string; usage: { cpu: string; memory: string } }[];
};

function formatCPU(raw: string) {
  const match = /^([\d.]+)([num]?)$/.exec(raw);
  if (!match) return raw;
  const milli = Number(match[1]) * ({ n: 1e-6, u: 1e-3, m: 1, "": 1000 }[match[2]] ?? 1);
  return milli > 0 && milli < 0.1
    ? "<0.1 mCPU"
    : milli.toLocaleString(undefined, { maximumFractionDigits: 1 }) + " mCPU";
}
function formatMemory(raw: string) {
  const match = /^([\d.]+)(Ki|Mi|Gi)?$/.exec(raw);
  if (!match) return raw;
  const mib = Number(match[1]) * ({ Ki: 1 / 1024, Mi: 1, Gi: 1024 }[match[2]] ?? 1 / 1048576);
  return mib.toLocaleString(undefined, { maximumFractionDigits: 1 }) + " MiB";
}

function Facts({ items }: { items: [string, string][] }) {
  return (
    <dl className="divide-y text-sm">
      {items.map(([label, value]) => (
        <div key={label} className="flex min-w-0 justify-between gap-4 py-2.5">
          <dt className="max-w-[50%] shrink-0 text-muted-foreground [overflow-wrap:anywhere]">{label}</dt>
          <dd className="min-w-0 text-right font-mono text-[13px] [overflow-wrap:anywhere]">{value || "—"}</dd>
        </div>
      ))}
    </dl>
  );
}

type Action = "start" | "restart" | "stop" | "kill";
type CardProps = {
  name: string;
  location: string;
  state: string;
  subtitle: string;
  summary: ReactNode;
  base: string;
  params?: Record<string, string>;
  pod?: boolean;
  facts: [string, string][];
  admin: boolean;
  canShell: boolean;
  canRestart: boolean;
  canKill: boolean;
  disabledReason?: string;
  refresh: () => void;
  children?: ReactNode;
};

function WorkloadStats({ url, pod, facts }: { url: string; pod: boolean; facts: [string, string][] }) {
  const [extra, setExtra] = useState<[string, string][]>([]);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [auto, setAuto] = useState(false);
  const [version, setVersion] = useState(0);
  useEffect(() => {
    let current = true;
    setLoading(true);
    setError("");
    async function load() {
      const data: [string, string][] = [];
      if (pod) {
        const m = await api<PodMetrics>(url);
        if (!m.containers?.length) throw new Error("No container metrics yet");
        for (const c of m.containers) {
          data.push([c.name + " CPU", formatCPU(c.usage.cpu)], [c.name + " memory", formatMemory(c.usage.memory)]);
        }
        data.push(["Sample time", new Date(m.timestamp).toLocaleString()], ["Window", m.window]);
      } else {
        const c = await api<DockerContainer>(url);
        data.push(
          ["CPU", c.cpu],
          ["Memory", c.memory],
          ["Network in / out", c.network],
          ["Disk read / write", c.disk],
          ["Processes", c.pids],
          ["Status", c.status],
        );
      }
      if (current) setExtra(data);
    }
    load()
      .catch((e) => {
        if (current) setError(e.message);
      })
      .finally(() => {
        if (current) setLoading(false);
      });
    return () => {
      current = false;
    };
  }, [pod, url, version]);
  useEffect(() => {
    if (!auto || loading || error) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) setVersion((v) => v + 1);
    }, 15000);
    return () => window.clearInterval(timer);
  }, [auto, loading, error]);
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <label className="flex min-h-10 items-center gap-2 text-sm">
          <input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} />
          Every 15 sec
        </label>
        <Button size="sm" variant="outline" disabled={loading} onClick={() => setVersion((v) => v + 1)}>
          <RefreshCw />
          {loading ? "Loading…" : "Refresh"}
        </Button>
      </div>
      {error && (
        <p role="alert">
          {error}
          {pod && " Check the cluster Metrics API and its read permissions."}
        </p>
      )}
      <Facts items={[...extra, ...facts]} />
    </div>
  );
}

function Logs({ url, pod }: { url: string; pod: boolean }) {
  const [tail, setTail] = useState("200");
  const [previous, setPrevious] = useState(false);
  const [version, setVersion] = useState(0);
  const [error, setError] = useState("");
  const [text, setText] = useState("");
  const [search, setSearch] = useState("");
  const [truncated, setTruncated] = useState(false);
  const [busy, setBusy] = useState(true);
  useEffect(() => {
    let current = true;
    setBusy(true);
    setError("");
    setTruncated(false);
    setText("");
    api<Pick<ExecResult, "stdout" | "stderr" | "error" | "truncated" | "status">>(
      url + "&tail=" + tail + "&previous=" + previous,
    )
      .then((r) => {
        if (!current) return;
        if (r.error) setError(r.error);
        else if (r.status && r.status !== "ok") setError("Could not retrieve logs. Check the output below.");
        setText(((r.stdout || "") + (r.stderr || "")).trimEnd());
        setTruncated(r.truncated);
      })
      .catch((e) => {
        if (current) setError(e.message);
      })
      .finally(() => {
        if (current) setBusy(false);
      });
    return () => {
      current = false;
    };
  }, [url, tail, previous, version]);
  const shown = search
    ? text
        .split("\n")
        .filter((l) => l.toLowerCase().includes(search.toLowerCase()))
        .join("\n")
    : text;
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <Input
          type="search"
          className="basis-full sm:flex-1"
          aria-label="Search logs"
          placeholder="Filter log lines"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <select value={tail} aria-label="Log lines" onChange={(e) => setTail(e.target.value)}>
          {[50, 200, 500, 1000].map((n) => (
            <option key={n} value={n}>
              {n} lines
            </option>
          ))}
        </select>
        {pod && (
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={previous} onChange={(e) => setPrevious(e.target.checked)} />
            Previous instance
          </label>
        )}
        <Button variant="outline" disabled={busy} onClick={() => setVersion((v) => v + 1)}>
          <RefreshCw />
          Refresh
        </Button>
      </div>
      {error && <p role="alert">{error}</p>}
      {truncated && <p className="text-xs text-primary">Log output truncated</p>}
      <pre className="max-h-[58dvh] min-h-32 overflow-auto rounded-lg border border-input bg-background p-4 font-mono text-[13px] leading-5 whitespace-pre-wrap [overflow-wrap:anywhere]">
        {busy ? "Loading logs…" : shown || (search ? "No matching lines" : "No output")}
      </pre>
    </div>
  );
}

function Shell({ url }: { url: string }) {
  const [shell, setShell] = useState("sh");
  const [session, setSession] = useState(0);
  return (
    <div className="space-y-3">
      <div className="flex items-center gap-2">
        <select aria-label="Shell" value={shell} onChange={(e) => setShell(e.target.value)}>
          <option value="sh">/bin/sh</option>
          <option value="bash">/bin/bash</option>
        </select>
        <Button variant="outline" onClick={() => setSession((s) => s + 1)}>
          <RefreshCw />
          Reconnect
        </Button>
      </div>
      <Terminal key={shell + session} endpoint={url + "&shell=" + shell} />
    </div>
  );
}

export function WorkloadCard({
  name,
  state,
  location,
  subtitle,
  summary,
  base,
  params = {},
  pod = false,
  facts,
  admin,
  canShell,
  canRestart,
  canKill,
  disabledReason,
  refresh,
  children,
}: CardProps) {
  const [panel, setPanel] = useState<"stats" | "logs" | "terminal" | Action | null>(null);
  const [approval, setApproval] = useState<number>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState<Action | null>(null);
  const latest = useRef(0);
  const running = state.toLowerCase() === "running";
  const stopped = ["exited", "created"].includes(state);
  const endpoint = (action: string) => base + "/" + action + "?" + new URLSearchParams(params);
  const open = (next: typeof panel) => {
    setError("");
    setPanel(next);
  };
  // Closing never waits: a slow action goes on and reports on the card.
  const close = () => open(null);
  const verb = (action: Action) => (action === "kill" && pod ? "Force delete" : action[0].toUpperCase() + action.slice(1));
  async function act(action: Action) {
    const run = ++latest.current; // a kill can overtake a stop that hangs: only the last action reports
    setBusy(action);
    setError("");
    try {
      const r = await api<ExecResult>(endpoint(action), { method: "POST" });
      if (run !== latest.current) return;
      if (r.status === "pending_approval") setApproval(r.approval_id);
      else if (r.status === "ok") {
        setApproval(undefined);
        refresh();
      } else throw new Error(r.error || r.stderr || r.status);
      setPanel((p) => (p === action ? null : p));
    } catch (e) {
      if (run !== latest.current) return;
      setError(e instanceof Error ? e.message : "Request failed");
      refresh(); // it may have worked anyway, e.g. after a timeout
    } finally {
      if (run === latest.current) setBusy(null);
    }
  }
  return (
    <article className="resource-card workload">
      <div className="workload-info flex flex-1 flex-col gap-2 p-4">
        <div className="flex items-center gap-2">
          <Box className="text-primary" />
          <h2 className="min-w-0 flex-1 truncate text-base font-semibold" title={name}>
            {name}
          </h2>
          <Status value={state} />
        </div>
        <p className="truncate text-[13px] text-secondary-foreground" title={location}>
          {location}
        </p>
        <p className="truncate font-mono text-xs text-muted-foreground" title={subtitle}>
          {subtitle || "—"}
        </p>
        {children}
        <div className="workload-usage mt-auto flex flex-wrap items-center gap-x-4 gap-y-1 pt-1 text-xs text-secondary-foreground">
          {summary}
        </div>
        {busy && !panel && (
          <p role="status" className="text-xs text-primary">
            {verb(busy)} in progress…
          </p>
        )}
        {error && !panel && (
          <p role="alert" className="text-xs [overflow-wrap:anywhere]">
            {error}
          </p>
        )}
        {approval && (
          <Link className="text-xs text-primary underline" href="/approvals/">
            Request #{approval} · Open approvals
          </Link>
        )}
      </div>
      <div className="resource-actions gap-0 max-[380px]:px-1 max-[380px]:[&_button]:px-1">
        <Button size="sm" variant="ghost" className="px-2 text-[13px]" onClick={() => open("logs")}>
          <FileText className="size-4" />
          Logs
        </Button>
        <Button size="sm" variant="ghost" className="px-2 text-[13px]" onClick={() => open("stats")}>
          <Activity className="size-4" />
          Stats
        </Button>
        {admin && (
          <>
            {running && (
              <Button
                size="sm"
                variant="ghost"
                className="px-2 text-[13px] disabled:pointer-events-auto disabled:cursor-not-allowed"
                disabled={!canShell}
                title={disabledReason}
                onClick={() => open("terminal")}
              >
                <SquareTerminal className="size-4" />
                Shell
              </Button>
            )}
            <div className="ml-auto flex items-center sm:[&_[data-slot=button]]:w-7">
              {canRestart && (
                <Button
                  size="icon-sm"
                  variant="ghost"
                  title="Restart"
                  aria-label={`Restart ${name}`}
                  onClick={() => open("restart")}
                >
                  <RotateCcw className="size-4" />
                </Button>
              )}
              {!pod && canRestart && (
                <Button
                  size="icon-sm"
                  variant="ghost"
                  title="Stop"
                  aria-label={`Stop ${name}`}
                  onClick={() => open("stop")}
                >
                  <Square className="size-4" />
                </Button>
              )}
              {canKill && (
                <Button
                  size="icon-sm"
                  variant="ghost"
                  title={verb("kill")}
                  aria-label={`${verb("kill")} ${name}`}
                  onClick={() => open("kill")}
                >
                  <OctagonX className="size-4" />
                </Button>
              )}
              {!pod && stopped && (
                <Button size="sm" variant="ghost" onClick={() => open("start")}>
                  <Play className="size-4" />
                  Start
                </Button>
              )}
            </div>
          </>
        )}
      </div>
      {panel && (
        <Dialog
          title={`${panel === "terminal" ? "Shell" : panel === "kill" ? verb(panel) : panel[0].toUpperCase() + panel.slice(1)} · ${name}`}
          resizable={panel === "terminal"}
          className={panel === "logs" ? "max-w-6xl" : "max-w-xl"}
          onDismiss={close}
        >
          <p className="mb-4 text-sm text-muted-foreground">
            {location}
            {!pod && ["start", "restart", "stop", "kill"].includes(panel) && " · " + base.split("/").at(-1)}
            {pod && panel !== "restart" && panel !== "kill" && params.container ? ` / ${params.container}` : ""}
          </p>
          {panel === "logs" ? (
            <Logs url={endpoint("logs")} pod={pod} />
          ) : panel === "stats" ? (
            <WorkloadStats url={endpoint("stats")} pod={pod} facts={facts} />
          ) : panel === "terminal" ? (
            <Shell url={endpoint("terminal")} />
          ) : (
            <div className="space-y-4">
              <p className="text-sm">
                {panel === "kill"
                  ? pod
                    ? "Delete this pod now, without a grace period or disruption budget. Its controller creates a new one. If the node is unreachable, the old containers may still be running there: take care with databases and other StatefulSets."
                    : "Send SIGKILL to this container. Unsaved data may be lost. It stays stopped until you start it."
                  : pod
                    ? "Evict the entire pod. The controller is responsible for replacing it. All containers in this pod are affected."
                    : panel === "start"
                      ? "Start this container."
                      : "This action interrupts the container."}
              </p>
              {busy === panel && (
                <p role="status" className="text-sm text-muted-foreground">
                  This can take up to a minute. You can close this window: the action goes on.
                </p>
              )}
              {error && (
                <p role="alert" className="[overflow-wrap:anywhere]">
                  {error}
                </p>
              )}
              <div className="flex flex-wrap justify-end gap-2">
                {canKill && (panel === "stop" || panel === "restart") && (error || busy === panel) && (
                  <Button variant="ghost" className="mr-auto" onClick={() => open("kill")}>
                    <OctagonX />
                    {verb("kill")}…
                  </Button>
                )}
                <Button variant="outline" onClick={close}>
                  {busy === panel ? "Close" : "Cancel"}
                </Button>
                <Button
                  variant={panel === "kill" ? "destructive" : "default"}
                  disabled={busy === panel}
                  onClick={() => act(panel)}
                >
                  {busy === panel ? "Running…" : `${verb(panel)} ${pod ? "pod" : "container"}`}
                </Button>
              </div>
            </div>
          )}
        </Dialog>
      )}
    </article>
  );
}
