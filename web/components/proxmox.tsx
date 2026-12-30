"use client";

import { useCallback, useEffect, useState, type ReactNode } from "react";
import Link from "next/link";
import { Activity, ChevronRight, ChartNoAxesColumn, Plus, RefreshCw, Server, Settings2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { EmptyState, QuickSearchButton } from "@/components/ui/page";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  ActiveFilters,
  ClearFilters,
  FilterToggle,
  SearchBox,
  Status,
  useChoice,
  usePagination,
  useView,
  ViewSwitch,
} from "@/components/ui/inventory";
import { api, type PveCluster, type PveOverview, type PveServer } from "@/lib/api";
import { useUser } from "@/lib/user-context";
import { gib, MediaPanel, pct, StatsDialog, StorageTable } from "./pve-data";
import { CreateDialog } from "./pve-create";
import { Guest, Meter, uptime } from "./pve-guest";
import { ServerDialog } from "./pve-server-dialog";

type Node = PveOverview["nodes"][number];
type Section = "guests" | "clusters" | "nodes" | "storage" | "media" | "backups";

function capacity(nodes: Node[]) {
  const online = nodes.filter((n) => n.status === "online");
  return {
    online: online.length,
    cores: online.reduce((sum, n) => sum + n.maxcpu, 0),
    cpu: online.reduce((sum, n) => sum + n.cpu * n.maxcpu, 0),
    mem: online.reduce((sum, n) => sum + n.mem, 0),
    ram: online.reduce((sum, n) => sum + n.maxmem, 0),
  };
}

function Summary({ data, change }: { data: PveCluster[]; change: (section: "guests" | "nodes") => void }) {
  const nodes = data.flatMap((c) => c.overview?.nodes ?? []);
  const guests = data.flatMap((c) => c.overview?.guests ?? []).filter((g) => !g.template);
  const c = capacity(nodes);
  const running = guests.filter((g) => g.status === "running").length;
  return (
    <div className="pve-summary grid grid-cols-2 border-y py-3 text-sm sm:grid-cols-4 [&>*]:min-w-0 [&>*]:p-3 sm:[&>*]:px-5">
      <button
        className="group border-r border-b text-left transition-colors hover:bg-muted sm:border-b-0"
        onClick={() => change("nodes")}
      >
        <span className="flex items-center justify-between text-muted-foreground">
          Nodes online <ChevronRight className="size-4 group-hover:text-primary" />
        </span>
        <span className="mt-2 flex items-baseline gap-2">
          <span className="text-[clamp(1.25rem,1rem+0.9vw,1.75rem)] font-bold tracking-tight">{c.online}</span>
          <span className="text-muted-foreground">/ {nodes.length}</span>
        </span>
      </button>
      <button
        className="group border-b text-left transition-colors hover:bg-muted sm:border-r sm:border-b-0"
        title="Filter by running guests"
        onClick={() => change("guests")}
      >
        <span className="flex items-center justify-between text-muted-foreground">
          Running guests <ChevronRight className="size-4 group-hover:text-primary" />
        </span>
        <span className="mt-2 flex items-baseline gap-2">
          <span className="text-[clamp(1.25rem,1rem+0.9vw,1.75rem)] font-bold tracking-tight">{running}</span>
          <span className="text-muted-foreground">/ {guests.length}</span>
        </span>
      </button>
      <div className="border-r">
        <div className="flex flex-wrap justify-between gap-1 text-muted-foreground">
          CPU <span className="text-xs">{c.cores} cores</span>
        </div>
        <div className="mt-2 flex items-center gap-3 text-primary">
          <span className="text-[clamp(1.25rem,1rem+0.9vw,1.75rem)] font-bold tracking-tight text-foreground">{pct(c.cpu, c.cores)}</span>
          <Meter value={c.cores ? c.cpu / c.cores : 0} />
        </div>
      </div>
      <div>
        <div className="flex flex-wrap justify-between gap-1 text-muted-foreground">
          Memory <span className="text-xs">{gib(c.ram)}</span>
        </div>
        <div className="mt-2 flex items-center gap-3 text-secondary-foreground">
          <span className="text-[clamp(1.25rem,1rem+0.9vw,1.75rem)] font-bold tracking-tight text-foreground">{pct(c.mem, c.ram)}</span>
          <Meter value={c.ram ? c.mem / c.ram : 0} />
        </div>
      </div>
    </div>
  );
}

function Clusters({ data, open }: { data: PveCluster[]; open: (id: number) => void }) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          {["Cluster", "Nodes", "Guests", "CPU", "Memory"].map((label) => (
            <TableHead key={label}>{label}</TableHead>
          ))}
        </TableRow>
      </TableHeader>
      <TableBody>
        {data.map((cluster) => {
          const nodes = cluster.overview?.nodes ?? [];
          const c = capacity(nodes);
          const guests = (cluster.overview?.guests ?? []).filter((g) => !g.template);
          return (
            <TableRow key={cluster.id}>
              <TableCell data-label="Cluster">
                <button
                  className="flex items-center gap-1 font-medium hover:text-primary"
                  onClick={() => open(cluster.id)}
                >
                  {cluster.name}
                  <ChevronRight className="size-4" />
                </button>
              </TableCell>
              {cluster.error ? (
                <TableCell data-label="Status" colSpan={4} className="whitespace-normal text-destructive">
                  {cluster.error}
                </TableCell>
              ) : (
                <>
                  <TableCell data-label="Nodes">
                    {c.online} of {nodes.length} online
                  </TableCell>
                  <TableCell data-label="Guests">
                    {guests.filter((g) => g.status === "running").length} of {guests.length} running
                  </TableCell>
                  <TableCell data-label="CPU">
                    {pct(c.cpu, c.cores)} of {c.cores}
                  </TableCell>
                  <TableCell data-label="Memory">
                    {pct(c.mem, c.ram)} of {gib(c.ram)}
                  </TableCell>
                </>
              )}
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}

function Resources({ data, multiple, storage }: { data: PveCluster[]; multiple: boolean; storage: boolean }) {
  const [query, setQuery] = useState("");
  const [stats, setStats] = useState<{ id: number; name: string }>();
  const match = (...values: string[]) => values.join(" ").toLowerCase().includes(query.trim().toLowerCase());
  const stores = storage
    ? data
        .flatMap((c) =>
          (c.overview?.storage ?? []).map((s) => ({ ...s, cluster: multiple ? c.name : undefined, serverId: c.id })),
        )
        .filter((s) => match(s.name, s.node, s.type, s.status, s.cluster ?? "", ...s.content))
    : [];
  const nodes = storage
    ? []
    : data
        .flatMap((c) => (c.overview?.nodes ?? []).map((n) => ({ ...n, cluster: c.name, serverId: c.id })))
        .filter((n) => match(n.name, n.status, n.cluster));
  const list = usePagination("pve.nodes", nodes, [query]);
  const disks = usePagination("pve.storage", stores, [query]);
  const page = storage ? disks : list;
  const label = storage ? "storage" : "nodes";
  return (
    <>
      <div className="inventory-tools scroll-mt-20" ref={page.top}>
        <SearchBox label={`Search ${label}`} value={query} onChange={setQuery} />
        {query && <ClearFilters onClick={() => setQuery("")} />}
      </div>
      {!page.items.length ? (
        <EmptyState title={query ? "No matching results" : `No ${label} found`} icon={Server} />
      ) : storage ? (
        <StorageTable storage={disks.items} />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              {["Node", "Status", "CPU", "Memory", "Uptime", "History"].map((label) => (
                <TableHead key={label}>{label}</TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {list.items.map((n) => (
              <TableRow key={n.serverId + "-" + n.name}>
                <TableCell data-label="Node" className="font-medium">
                  {n.name}
                  {multiple && <span className="block text-xs text-muted-foreground">{n.cluster}</span>}
                </TableCell>
                <TableCell data-label="Status">
                  <Status value={n.status} />
                </TableCell>
                <TableCell data-label="CPU">
                  {pct(n.cpu, 1)} of {n.maxcpu}
                </TableCell>
                <TableCell data-label="Memory">
                  {pct(n.mem, n.maxmem)} of {gib(n.maxmem)}
                </TableCell>
                <TableCell data-label="Uptime">{uptime(n.uptime)}</TableCell>
                <TableCell data-label="History">
                  <Button size="sm" variant="ghost" onClick={() => setStats({ id: n.serverId, name: n.name })}>
                    <Activity className="size-4" />
                    Stats
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {page.pager}
      {stats && (
        <StatsDialog
          serverId={stats.id}
          node={stats.name}
          title={`Stats · ${stats.name}`}
          close={() => setStats(undefined)}
        />
      )}
    </>
  );
}

function Guests({
  data,
  servers,
  multiple,
  state,
  setState,
}: {
  state: string;
  setState: (value: string) => void;
  data: PveCluster[];
  servers: PveServer[];
  multiple: boolean;
}) {
  const role = useUser().role;
  const [view, setView] = useView("pve");
  const [sort, setSort] = useChoice("pve.sort", ["id", "name", "cpu", "memory", "uptime"] as const, "id");
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [scope, setScope] = useState("");
  const [kind, setKind] = useState("");

  const [templates, setTemplates] = useChoice("pve.templates", ["hide", "show", "only"] as const, "hide");
  const all = data.flatMap((c) => {
    const server = servers.find((s) => s.id === c.id);
    const ov = c.overview;
    return server && ov
      ? ov.guests.map((g) => ({ g, ov, server, canAct: role !== "readonly" && server.can_operate && c.can_operate }))
      : [];
  });
  const shown = all
    .filter(
      ({ g, server }) =>
        (!scope || scope === (multiple ? String(server.id) : g.node)) &&
        (!kind || g.kind === kind) &&
        (!state || g.status === state) &&
        (templates === "show" || !!g.template === (templates === "only")) &&
        [server.name, g.name, g.node, g.vmid, g.status, g.kind === "qemu" ? "VM" : "LXC"]
          .join(" ")
          .toLowerCase()
          .includes(query.trim().toLowerCase()),
    )
    .sort(({ g: a }, { g: b }) => {
      if (sort === "name") return a.name.localeCompare(b.name, undefined, { numeric: true });
      if (sort === "cpu") return b.cpu - a.cpu;
      if (sort === "memory") return b.mem - a.mem;
      if (sort === "uptime") return b.uptime - a.uptime;
      return a.vmid - b.vmid;
    });
  const page = usePagination("pve.guests", shown, [scope, kind, state, query, templates, sort]);
  const templateFilter = templates === "only" || (templates === "hide" && all.some(({ g }) => g.template));
  const count = [scope, kind, state, templateFilter].filter(Boolean).length;
  function reset() {
    setScope("");
    setQuery("");
    setState("");
    setKind("");
    setTemplates("show");
  }
  const cards = view === "cards";
  return (
    <>
      <div className="inventory-tools scroll-mt-20" ref={page.top}>
        <SearchBox label="Search name, ID or node" value={query} onChange={setQuery} />
        <FilterToggle open={open} count={count} toggle={() => setOpen(!open)} />
        <select aria-label="Sort guests" value={sort} onChange={(e) => setSort(e.target.value)} className="sm:ml-auto">
          <option value="id">Guest ID</option>
          <option value="name">Name A–Z</option>
          <option value="cpu">Highest CPU</option>
          <option value="memory">Most RAM used</option>
          <option value="uptime">Longest uptime</option>
        </select>
        <ViewSwitch view={view} onChange={setView} />
      </div>
      {open && (
        <div className="filter-row">
          <select
            aria-label={multiple ? "Filter by cluster" : "Filter by node"}
            value={scope}
            onChange={(e) => setScope(e.target.value)}
          >
            <option value="">{multiple ? "All clusters" : "All nodes"}</option>
            {multiple
              ? data.map((c) => (
                  <option value={c.id} key={c.id}>
                    {c.name}
                  </option>
                ))
              : data[0]?.overview?.nodes.map((n) => <option key={n.name}>{n.name}</option>)}
          </select>
          <select aria-label="Guest type" value={kind} onChange={(e) => setKind(e.target.value)}>
            <option value="">All types</option>
            <option value="qemu">Virtual machines</option>
            <option value="lxc">LXC containers</option>
          </select>
          <select aria-label="Guest status" value={state} onChange={(e) => setState(e.target.value)}>
            <option value="">All states</option>
            {[...new Set([...all.map(({ g }) => g.status), state])].filter(Boolean).map((s) => (
              <option key={s} value={s}>
                {s[0].toUpperCase() + s.slice(1)}
              </option>
            ))}
          </select>
          <select aria-label="Templates" value={templates} onChange={(e) => setTemplates(e.target.value)}>
            <option value="hide">Hide templates</option>
            <option value="show">Include templates</option>
            <option value="only">Only templates</option>
          </select>
        </div>
      )}
      {(count > 0 || query) && shown.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          <span role="status">
            {shown.length} of {all.length} guests
          </span>
          {!open && (
            <ActiveFilters
              items={[
                [multiple ? data.find((c) => String(c.id) === scope)?.name : scope, () => setScope("")],
                [kind === "qemu" ? "VM" : kind.toUpperCase(), () => setKind("")],
                [state, () => setState("")],
                [
                  templateFilter ? (templates === "only" ? "Only templates" : "Templates hidden") : "",
                  () => setTemplates("show"),
                ],
              ]}
            />
          )}
          <ClearFilters onClick={reset} />
        </div>
      )}
      {!shown.length ? (
        <EmptyState icon={Server} title={all.length ? "No matching guests" : "No VMs or containers found"}>
          {!!all.length && <ClearFilters onClick={reset} />}
        </EmptyState>
      ) : (
        <div className={cards ? "card-grid" : "guest-list overflow-hidden rounded-xl border bg-card"}>
          {page.items.map(({ g, ov, server, canAct }) => (
            <Guest
              key={server.id + "-" + g.vmid}
              cards={cards}
              server={server}
              guest={g}
              canAct={canAct}
              ov={ov}
              showServer={multiple}
            />
          ))}
        </div>
      )}
      {page.pager}
    </>
  );
}

function locationState() {
  const params = new URLSearchParams(location.search);
  return { server: Number(params.get("server")), section: params.get("section") ?? "guests" };
}

export function ProxmoxView() {
  const admin = useUser().role === "admin";
  const [route, setRoute] = useState(locationState);
  const [servers, setServers] = useState<PveServer[]>();
  const [error, setError] = useState("");
  const [dialog, setDialog] = useState<"new" | "settings">();
  const load = useCallback(() => {
    setError("");
    api<PveServer[]>("/pve/servers")
      .then(setServers)
      .catch((e) => setError(e.message));
  }, []);
  useEffect(load, [load]);
  useEffect(() => {
    const back = () => setRoute(locationState());
    window.addEventListener("popstate", back);
    return () => window.removeEventListener("popstate", back);
  }, []);
  const current = servers?.find((s) => s.id === route.server) ?? (servers?.length === 1 ? servers[0] : undefined);
  function navigate(server: number, section: Section) {
    const url = new URL(location.href);
    if (server) url.searchParams.set("server", String(server));
    else url.searchParams.delete("server");
    url.searchParams.set("section", section);
    if (url.href !== location.href) window.history.pushState(null, "", url);
    setRoute({ server, section });
  }

  const header = (
    <>
      <h1>Proxmox</h1>
      {!!servers?.length && (
        <>
          <select
            aria-label="Proxmox server"
            className="min-w-24 max-w-48 flex-1 sm:flex-none"
            value={current?.id ?? 0}
            onChange={(e) => {
              const next = Number(e.target.value);
              const section = route.section;
              if (
                section === "nodes" ||
                section === "storage" ||
                (next && (section === "media" || section === "backups"))
              ) {
                navigate(next, section);
              } else {
                navigate(next, "guests");
              }
            }}
          >
            {servers.length > 1 && <option value="0">All clusters</option>}
            {servers.map((s) => (
              <option key={s.id} value={s.id}>
                {s.name}
              </option>
            ))}
          </select>
          {admin && current && (
            <Button
              size="icon"
              variant="ghost"
              aria-label="Server settings"
              title="Server settings"
              onClick={() => setDialog("settings")}
            >
              <Settings2 />
            </Button>
          )}
        </>
      )}
    </>
  );
  const add = admin && (
    <Button variant={servers?.length ? "outline" : "default"} onClick={() => setDialog("new")}>
      <Plus />
      Add server
    </Button>
  );
  return (
    <section className="space-y-4">
      {!servers?.length && (
        <header className="page-heading">
          {header}
          <QuickSearchButton />
          {add && <div className="page-actions">{add}</div>}
        </header>
      )}
      {error && (
        <p role="alert">
          {error}{" "}
          <button className="underline" onClick={load}>
            Try again
          </button>
        </p>
      )}
      {!servers && !error && <p role="status">Loading servers…</p>}
      {servers &&
        (servers.length ? (
          <Workspace
            key={current?.id ?? "all"}
            server={current}
            servers={servers}
            header={header}
            add={add}
            requested={route.section}
            navigate={navigate}
          />
        ) : (
          <EmptyState
            icon={Server}
            title="No Proxmox servers connected"
            description={
              admin ? "Add an API token to see VMs and containers." : "An administrator can connect a server."
            }
          />
        ))}
      {dialog && (
        <ServerDialog
          server={dialog === "settings" ? current : undefined}
          close={() => setDialog(undefined)}
          saved={() => {
            setDialog(undefined);
            load();
          }}
        />
      )}
    </section>
  );
}

function Workspace({
  server,
  servers,
  requested,
  navigate,
  header,
  add,
}: {
  header: ReactNode;
  add: ReactNode;
  server?: PveServer;
  servers: PveServer[];
  requested: string;
  navigate: (server: number, section: Section) => void;
}) {
  const admin = useUser().role === "admin";
  const [data, setData] = useState<PveCluster[]>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(true);
  const [revision, setRevision] = useState(0);
  const [summary, setSummary] = useChoice("pve.summary", ["visible", "hidden"] as const, "visible");
  const showSummary = summary === "visible";
  const [interval, setIntervalChoice] = useChoice("pve.refresh", ["off", "30", "60", "300"] as const, "off");
  const [updated, setUpdated] = useState<Date>();
  const [creating, setCreating] = useState(false);
  const [state, setState] = useState("");
  const [created, setCreated] = useState<{ approvalId?: number; message?: string } | null>(null);
  useEffect(() => {
    let active = true;
    setBusy(true);
    setError("");
    const response = server
      ? api<PveOverview>(`/pve/servers/${server.id}/overview`).then((overview) => [{ ...server, overview }])
      : api<PveCluster[]>("/pve/overview");
    response
      .then((result) => {
        if (!active || document.querySelector(".session-window[open]")) return;
        setData(result);
        setUpdated(new Date());
      })
      .catch((e) => {
        if (active) setError(e.message);
      })
      .finally(() => {
        if (active) setBusy(false);
      });
    return () => {
      active = false;
    };
  }, [revision, server, servers]);
  const ov = server ? data?.[0]?.overview : undefined;
  const tabs: [Section, string, number?][] = [
    ["guests", "Guests", data?.reduce((sum, c) => sum + (c.overview?.guests.length ?? 0), 0)],
    ["nodes", "Nodes", data?.reduce((sum, c) => sum + (c.overview?.nodes.length ?? 0), 0)],
    ["storage", "Storage", data?.reduce((sum, c) => sum + (c.overview?.storage.length ?? 0), 0)],
  ];
  if (server) tabs.push(["media", "ISO & templates"], ["backups", "Backups"]);
  else tabs.push(["clusters", "Clusters", servers.length]);
  const section = tabs.find(([id]) => id === requested)?.[0] ?? "guests";
  const change = (id: Section) => navigate(server?.id ?? 0, id);
  const broken = data?.filter((c) => c.error);
  const accessible = data?.some((c) => c.overview);
  const files = section === "media" || section === "backups";
  useEffect(() => {
    // Never replace an active console, action menu or form in the background.
    if (interval === "off" || files || busy || error) return;
    const timer = window.setInterval(
      () => {
        if (!document.hidden && !document.querySelector("dialog[open], [popover]:popover-open"))
          setRevision((x) => x + 1);
      },
      Number(interval) * 1000,
    );
    return () => window.clearInterval(timer);
  }, [interval, files, busy, error]);
  const summaryLabel = showSummary ? "Hide overview" : "Show overview";
  return (
    <div className="space-y-4">
      <header className="page-heading">
        <div className="flex flex-wrap items-center gap-2">{header}</div>
        <QuickSearchButton />
        <div className="page-actions">
          {add}
          {admin && server?.can_operate && ov && (
            <Button onClick={() => setCreating(true)}>
              <Plus />
              <span className="sm:hidden">New guest</span>
              <span className="max-sm:hidden">New VM or container</span>
            </Button>
          )}
        </div>
      </header>
      <div className="flex flex-wrap items-center justify-end gap-2">
        <span className="mr-auto text-xs text-muted-foreground max-[380px]:basis-full" role="status">
          {busy
            ? "Updating…"
            : updated
              ? `Updated ${updated.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false })}`
              : "Update failed"}
        </span>
        <Button
          size="icon-sm"
          variant="ghost"
          aria-pressed={showSummary}
          aria-label={summaryLabel}
          title={summaryLabel}
          onClick={() => setSummary(showSummary ? "hidden" : "visible")}
        >
          <ChartNoAxesColumn />
        </Button>
        {!files && (
          <select
            aria-label="Automatic refresh"
            title="Automatic refresh"
            className="h-9 text-sm sm:h-8"
            value={interval}
            onChange={(event) => setIntervalChoice(event.target.value)}
          >
            <option value="off">Manual</option>
            <option value="30">Every 30s</option>
            <option value="60">Every 1m</option>
            <option value="300">Every 5m</option>
          </select>
        )}
        <Button
          size="sm"
          className="max-sm:size-10 max-sm:px-0"
          variant="outline"
          aria-label="Refresh resources"
          title="Refresh resources"
          disabled={busy}
          onClick={() => setRevision(revision + 1)}
        >
          <RefreshCw className={busy ? "size-4 motion-safe:animate-spin" : "size-4"} />
          <span className="max-sm:sr-only">Refresh</span>
        </Button>
      </div>
      {error && (
        <p role="alert">
          {error}
          {data && " Showing the last available data."}
        </p>
      )}
      {created?.approvalId && (
        <Link className="text-sm text-primary underline" href="/approvals/">
          Request #{created.approvalId} · Open approvals
        </Link>
      )}
      {created && !created.approvalId && created.message && (
        <p className="text-sm text-muted-foreground">{created.message}</p>
      )}
      {admin && server && !server.can_operate && (
        <p className="text-sm text-muted-foreground">
          Read only. Add an operations token in server settings to manage guests.
        </p>
      )}
      {!!broken?.length && section !== "clusters" && (
        <p role="alert">
          Unavailable clusters excluded from totals — {broken.map((c) => c.name).join(", ")}.{" "}
          <button className="underline" onClick={() => change("clusters")}>
            View details
          </button>
        </p>
      )}
      {data?.some((c) => c.overview?.truncated) && (
        <p className="text-sm text-primary">
          Guest totals and results are limited to the first 2,000 guests per cluster.
        </p>
      )}
      {showSummary && data && accessible && (
        <Summary
          data={data}
          change={(id) => {
            if (id === "guests") setState("running");
            change(id);
          }}
        />
      )}
      <div className="tab-list pve-tabs" role="group" aria-label="Proxmox sections">
        {tabs.map(([id, label, count]) => (
          <button key={id} className="tab" aria-pressed={section === id} onClick={() => change(id)}>
            {id === "media" ? (
              <>
                <span className="sm:hidden">Media</span>
                <span className="max-sm:hidden">{label}</span>
              </>
            ) : (
              label
            )}{" "}
            {count != null && <span className="tab-count">{count}</span>}
          </button>
        ))}
      </div>
      {data && accessible && (
        <div hidden={section !== "guests"} className="space-y-4">
          <Guests state={state} setState={setState} data={data} servers={servers} multiple={!server} />
        </div>
      )}
      {data && section === "clusters" && <Clusters data={data} open={(id) => navigate(id, "guests")} />}
      {data && accessible && (section === "nodes" || section === "storage") && (
        <Resources key={section} data={data} multiple={!server} storage={section === "storage"} />
      )}
      {server && (section === "media" || section === "backups") && (
        <MediaPanel key={section + revision} serverId={server.id} backups={section === "backups"} />
      )}
      {server && ov && creating && (
        <CreateDialog
          server={server}
          ov={ov}
          close={() => setCreating(false)}
          queued={(res) => {
            if (res.status === "pending_approval" && res.approval_id) {
              setCreated({ approvalId: res.approval_id });
            } else {
              setCreated({ message: res.message || "Guest creation started in Proxmox." });
              setRevision((x) => x + 1);
            }
            setCreating(false);
          }}
        />
      )}
    </div>
  );
}
