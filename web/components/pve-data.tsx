"use client";

import { useEffect, useState } from "react";
import { SearchBox, Status, usePagination } from "@/components/ui/inventory";
import { Dialog } from "@/components/ui/dialog";
import { Badge } from "@/components/ui/badge";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, type PveMedia, type PvePoint, type PveStorage } from "@/lib/api";

export const gib = (n: number) => (n / 2 ** 30).toFixed(1) + " GiB";
export const pct = (a: number, b: number) => (b ? Math.round((a / b) * 100) + "%" : "–");

function bytes(n: number, perSecond = false) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return n.toFixed(n >= 100 || i === 0 ? 0 : 1) + " " + units[i] + (perSecond ? "/s" : "");
}

type Series = { label: string; color: string; values: number[] };

// A small dependency-free line chart. Several series share one scale; the axis shows the maximum.
function Chart({
  title,
  times,
  series,
  max,
  format,
}: {
  title: string;
  times: number[];
  series: Series[];
  max?: number;
  format: (n: number) => string;
}) {
  const W = 600;
  const H = 120;
  const top = max ?? Math.max(1, ...series.flatMap((s) => s.values)) * 1.1;
  const x = (i: number) => (times.length > 1 ? (i / (times.length - 1)) * W : W / 2);
  const y = (v: number) => H - Math.min(1, v / top) * H;
  const last = (s: Series) => s.values.at(-1) ?? 0;
  const t = (sec: number) =>
    new Date(sec * 1000).toLocaleString([], {
      dateStyle: "short",
      timeStyle: "short",
    });
  return (
    <figure className="min-w-0 space-y-1">
      <figcaption className="flex flex-wrap items-baseline justify-between gap-x-4 text-sm">
        <span className="font-medium">{title}</span>
        <span className="flex flex-wrap gap-x-3 text-xs text-secondary-foreground">
          {series.map((s) => (
            <span key={s.label} className="inline-flex items-center gap-1.5">
              <span className="size-2 rounded-full" style={{ background: s.color }} />
              {s.label} <strong>{format(last(s))}</strong>
            </span>
          ))}
        </span>
      </figcaption>
      <svg
        viewBox={`0 0 ${W} ${H}`}
        preserveAspectRatio="none"
        className="h-28 w-full rounded-lg border bg-sidebar"
        role="img"
        aria-label={`${title}, maximum ${format(top)}`}
      >
        {[0.25, 0.5, 0.75].map((f) => (
          <line key={f} x1={0} x2={W} y1={H * f} y2={H * f} stroke="currentColor" opacity={0.1} />
        ))}
        {series.map((s) => (
          <polyline
            key={s.label}
            fill="none"
            stroke={s.color}
            strokeWidth={2}
            vectorEffect="non-scaling-stroke"
            points={s.values.map((v, i) => `${x(i)},${y(v)}`).join(" ")}
          />
        ))}
      </svg>
      <div className="flex justify-between text-[11px] text-muted-foreground">
        <span>{times.length ? t(times[0]) : ""}</span>
        <span>max {format(top)}</span>
        <span>{times.length ? t(times.at(-1)!) : ""}</span>
      </div>
    </figure>
  );
}

const PRIMARY = "var(--color-primary, #f97316)";
const SUCCESS = "var(--color-success, #34d399)";

export function StatsDialog({
  serverId,
  vmid,
  node,
  title,
  close,
}: {
  serverId: number;
  vmid?: number;
  node?: string;
  title: string;
  close: () => void;
}) {
  const [timeframe, setTimeframe] = useState("hour");
  const [pts, setPts] = useState<PvePoint[]>();
  const [error, setError] = useState("");
  useEffect(() => {
    let active = true;
    setPts(undefined);
    setError("");
    const q = new URLSearchParams({ timeframe });
    if (vmid) q.set("vmid", String(vmid));
    else q.set("node", node || "");
    api<PvePoint[]>(`/pve/servers/${serverId}/stats?${q}`)
      .then((p) => active && setPts(p))
      .catch((e) => active && setError(e.message));
    return () => {
      active = false;
    };
  }, [serverId, vmid, node, timeframe]);
  const t = pts?.map((p) => p.t) ?? [];
  const col = (f: (p: PvePoint) => number) => pts?.map(f) ?? [];
  const maxMem = Math.max(0, ...col((p) => p.maxmem));
  return (
    <Dialog title={title} className="max-w-3xl" onDismiss={close}>
      <div className="space-y-4">
        <select aria-label="Time range" value={timeframe} onChange={(e) => setTimeframe(e.target.value)}>
          {[
            ["hour", "Last hour"],
            ["day", "Last day"],
            ["week", "Last week"],
            ["month", "Last month"],
            ["year", "Last year"],
          ].map(([v, l]) => (
            <option key={v} value={v}>
              {l}
            </option>
          ))}
        </select>
        {error && <p role="alert">{error}</p>}
        {!pts && !error && <p>Loading…</p>}
        {pts && !pts.length && <p className="text-sm text-muted-foreground">No samples yet for this period.</p>}
        {pts && pts.length > 0 && (
          <div className="grid gap-4 sm:grid-cols-2">
            <Chart
              title="CPU"
              times={t}
              max={1}
              format={(n) => Math.round(n * 100) + "%"}
              series={[{ label: "usage", color: PRIMARY, values: col((p) => p.cpu) }]}
            />
            <Chart
              title="Memory"
              times={t}
              max={maxMem || undefined}
              format={(n) => bytes(n)}
              series={[{ label: "used", color: PRIMARY, values: col((p) => p.mem) }]}
            />
            <Chart
              title="Network"
              times={t}
              format={(n) => bytes(n, true)}
              series={[
                { label: "in", color: SUCCESS, values: col((p) => p.netin) },
                { label: "out", color: PRIMARY, values: col((p) => p.netout) },
              ]}
            />
            <Chart
              title="Disk"
              times={t}
              format={(n) => bytes(n, true)}
              series={[
                {
                  label: "read",
                  color: SUCCESS,
                  values: col((p) => p.diskread),
                },
                {
                  label: "write",
                  color: PRIMARY,
                  values: col((p) => p.diskwrite),
                },
              ]}
            />
          </div>
        )}
      </div>
    </Dialog>
  );
}

export function StorageTable({ storage }: { storage: (PveStorage & { cluster?: string; serverId?: number })[] }) {
  if (!storage.length) return null;
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Storage</TableHead>
          <TableHead>Node</TableHead>
          <TableHead>Status</TableHead>
          <TableHead>Type</TableHead>
          <TableHead>Content</TableHead>
          <TableHead>Used</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {storage.map((s) => (
          <TableRow key={[s.serverId, s.name, s.node].join("@")}>
            <TableCell data-label="Storage" className="font-medium">
              {s.name}
              {s.cluster && <span className="block text-xs text-muted-foreground">{s.cluster}</span>}
            </TableCell>
            <TableCell data-label="Node">{s.shared ? "shared" : s.node}</TableCell>
            <TableCell data-label="Status">
              <Status value={s.status || "Unknown"} />
            </TableCell>
            <TableCell data-label="Type">{s.type || "–"}</TableCell>
            <TableCell data-label="Content">
              <span className="flex flex-wrap gap-1">
                {s.content.map((c) => (
                  <Badge key={c} variant="outline">
                    {c}
                  </Badge>
                ))}
              </span>
            </TableCell>
            <TableCell data-label="Used">
              <div className="flex items-center gap-2">
                <div className="h-1.5 w-24 overflow-hidden rounded-full bg-secondary" aria-hidden>
                  <div className="h-full bg-primary" style={{ width: pct(s.disk, s.maxdisk) }} />
                </div>
                <span>
                  {pct(s.disk, s.maxdisk)} of {gib(s.maxdisk)}
                </span>
              </div>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

// Loaded only when opened: it asks Proxmox for the content of every storage.
// ISO images and container templates, or (backups) the backup files saved by Proxmox.
export function MediaPanel({ serverId, backups }: { serverId: number; backups?: boolean }) {
  const [query, setQuery] = useState("");
  const [data, setData] = useState<PveMedia>();
  const [error, setError] = useState("");
  useEffect(() => {
    let active = true;
    api<PveMedia>(`/pve/servers/${serverId}/${backups ? "backups" : "media"}`)
      .then((result) => {
        if (active) setData(result);
      })
      .catch((e) => {
        if (active) setError(e.message);
      });
    return () => {
      active = false;
    };
  }, [serverId, backups]);
  const shown = (data?.media ?? []).filter((m) =>
    [m.name, m.storage, m.node, m.vmid, m.kind].join(" ").toLowerCase().includes(query.trim().toLowerCase()),
  );
  const page = usePagination("pve.media", shown, [query]);
  return (
    <div className="space-y-4 text-sm">
      {!data && !error && <p role="status">Loading…</p>}
      {data && data.media.length > 0 && (
        <div className="inventory-tools scroll-mt-20" ref={page.top}>
          <SearchBox
            label={backups ? "Search backups or guest ID" : "Search images and templates"}
            value={query}
            onChange={setQuery}
          />
          <span className="text-xs text-muted-foreground">
            {shown.length} of {data.media.length} files
          </span>
        </div>
      )}
      {query && !shown.length && (
        <p>
          No matching files.{" "}
          <button className="underline" onClick={() => setQuery("")}>
            Clear search
          </button>
        </p>
      )}
      {error && <p role="alert">{error}</p>}
      {data && !data.media.length && (
        <p>
          {backups
            ? "No backups found on the available storages."
            : "No ISO images or container templates found on the available storages."}
        </p>
      )}
      {shown.length > 0 && (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>{backups ? "Guest · date" : "Type"}</TableHead>
              <TableHead>Storage</TableHead>
              <TableHead>Size</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {page.items.map((m) => (
              <TableRow key={m.volid + m.node}>
                <TableCell data-label="Name" className="font-medium [overflow-wrap:anywhere]">
                  {m.name}
                </TableCell>
                <TableCell data-label={backups ? "Guest · date" : "Type"}>
                  {m.kind === "backup"
                    ? `${m.vmid ?? "?"} · ${m.ctime ? new Date(m.ctime * 1000).toLocaleString([], { dateStyle: "short", timeStyle: "short" }) : "?"}`
                    : m.kind === "iso"
                      ? "ISO"
                      : "Template"}
                </TableCell>
                <TableCell data-label="Storage">
                  {m.storage} · {m.node}
                </TableCell>
                <TableCell data-label="Size">{bytes(m.size)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {data?.truncated && <p className="text-xs text-primary">Showing the first {data.media.length} items.</p>}
      {page.pager}
    </div>
  );
}
