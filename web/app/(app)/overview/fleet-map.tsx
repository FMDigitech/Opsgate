"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { Rack } from "@/components/rack";
import { api, type FleetNode } from "@/lib/api";
import styles from "./fleet-map.module.css";

const ROW = 60; // px, the same as --row in the stylesheet
const SHOWN = 10; // machines drawn one by one: the others are gathered in the last place

type State = FleetNode["state"];
type Row = { key: string; href: string; name: string; text: string; state: State; kind?: FleetNode["kind"]; items?: FleetNode["items"] };

const WORST: State[] = ["crit", "warn", "ok", "unknown"];
const LEGEND = { ok: "healthy", warn: "warning", crit: "critical", unknown: "not monitored" };
const ITEM = { host: "container", proxmox: "guest", kubernetes: "pod" };

const count = (n: number, what: string) => `${n} ${what}${n === 1 ? "" : "s"}`;
const total = ({ ok, warn, crit, off }: FleetNode["items"]) => ok + warn + crit + off;

function toRow(n: FleetNode, monitored: boolean): Row {
  const { ok, off, crit } = n.items;
  const items = total(n.items);
  const text = [
    n.detail || (n.state === "unknown" && monitored && LEGEND.unknown),
    crit > 0 && !n.detail?.includes("failing") && `${crit} failing`,
    items > 0 && count(items, ITEM[n.kind]),
    items > 0 && ok > 0 && off > 0 && `${off} stopped`,
  ].filter(Boolean);
  return {
    ...n,
    key: `${n.kind} ${n.id} ${n.target_id}`,
    text: text.join(" · ") || (n.state === "ok" ? LEGEND.ok : ""),
    href:
      n.kind === "proxmox"
        ? "/proxmox/"
        : n.kind === "kubernetes"
          ? "/containers/?platform=k8s"
          : n.target_id
            ? `/monitoring/?target=${n.target_id}`
            : `/host/?id=${n.id}`,
  };
}

/** The worst first, then Proxmox and clusters, then the hosts with the most containers. */
function toRows(nodes: FleetNode[], monitored: boolean): Row[] {
  const sorted = [...nodes].sort(
    (a, b) =>
      WORST.indexOf(a.state) - WORST.indexOf(b.state) ||
      Number(a.kind === "host") - Number(b.kind === "host") ||
      total(b.items) - total(a.items) ||
      a.name.localeCompare(b.name),
  );
  if (sorted.length <= SHOWN) return sorted.map((n) => toRow(n, monitored));
  const rest = sorted.slice(SHOWN - 1);
  const bad = rest.filter((n) => n.state === "crit" || n.state === "warn").length;
  return [
    ...sorted.slice(0, SHOWN - 1).map((n) => toRow(n, monitored)),
    {
      key: "more",
      href: bad ? "/monitoring/" : "/hosts/",
      name: `+${rest.length} more`,
      text: bad ? `${bad} with problems` : rest[0].state === "ok" ? "no problems" : monitored ? LEGEND.unknown : "",
      state: rest[0].state,
    },
  ];
}

export function FleetMap({ snapshot, monitored }: { snapshot: unknown; monitored: boolean }) {
  const [nodes, setNodes] = useState<FleetNode[]>();
  const [error, setError] = useState("");

  // Asked again with every new dashboard snapshot, so it follows its timer, its pause in background and Refresh.
  useEffect(() => {
    let active = true;
    api<FleetNode[]>("/dashboard/fleet").then(
      (list) => {
        if (!active) return;
        setNodes(list);
        setError("");
      },
      (e) => active && setError(e instanceof Error ? e.message : "Could not load the fleet map"),
    );
    return () => {
      active = false;
    };
  }, [snapshot]);

  const rows = toRows(nodes ?? [], monitored);
  const sides = [rows.filter((_, i) => i % 2 === 0), rows.filter((_, i) => i % 2 === 1)];
  return (
    <div className={styles.fleet}>
      <div className={styles.map}>
        <Rack bare className={styles.rack} />
        {sides.map(
          (side, i) =>
            side.length > 0 && (
              <div key={i} className={styles.side} data-right={i === 1 || undefined}>
                <Links rows={side} />
                <ul>
                  {side.map((row) => (
                    <li key={row.key} data-state={row.state}>
                      <svg className={styles.stub} viewBox={`0 0 28 ${ROW}`} aria-hidden="true">
                        <path className={styles.trunk} d={`M8 0V${ROW}`} />
                        <Wire d={`M28 ${ROW / 2}H16L8 ${ROW / 2 - 8}V0`} />
                      </svg>
                      <Link href={row.href} title={`${row.name}: ${row.text}`}>
                        <Machine row={row} />
                        <span>
                          <strong>{row.name}</strong>
                          <small>{row.text}</small>
                        </span>
                      </Link>
                    </li>
                  ))}
                </ul>
              </div>
            ),
        )}
      </div>
      {error ? (
        <p role="alert">{error}</p>
      ) : (
        <p className={styles.legend}>
          {(["ok", "warn", "crit", "unknown"] as const).map((state) => {
            const n = nodes?.filter((v) => v.state === state).length ?? 0;
            return (
              n > 0 &&
              (monitored || state !== "unknown") && (
                <span key={state} data-state={state}>
                  <i />
                  {n} {LEGEND[state]}
                </span>
              )
            );
          })}
        </p>
      )}
    </div>
  );
}

function Wire({ d, delay }: { d: string; delay?: number }) {
  return (
    <>
      <path className={styles.wire} d={d} />
      <path className={styles.flow} d={d} style={delay ? { animationDelay: `${delay}s` } : undefined} />
    </>
  );
}

// From each machine into the rack. Only the width stretches, so the rows need no measuring.
function Links({ rows }: { rows: Row[] }) {
  const height = rows.length * ROW;
  return (
    <svg className={styles.links} viewBox={`0 0 100 ${height}`} preserveAspectRatio="none" style={{ height }} aria-hidden="true">
      {rows.map((row, i) => {
        const y = (i + 0.5) * ROW;
        const port = height / 2 + (i - (rows.length - 1) / 2) * 12 - 8;
        return (
          <g key={row.key} data-state={row.state}>
            <Wire d={`M0 ${y}H12L52 ${port}H100`} delay={-i * 0.7} />
          </g>
        );
      })}
    </svg>
  );
}

const CELLS = [0, 1, 2].flatMap((a) => [0, 1, 2].map((b) => [a, b])).sort((p, q) => p[0] + p[1] - (q[0] + q[1]));

// A machine in the same projection as the rack, with up to nine blocks for what runs on it, the failing ones first.
function Machine({ row: { kind, items } }: { row: Row }) {
  const blocks = items
    ? (["crit", "warn", "ok", "off"] as const).flatMap((s) => Array<string>(Math.min(items[s], 9)).fill(s)).slice(0, 9)
    : [];
  const depth = kind === "proxmox" ? 14 : 7;
  return (
    <svg viewBox="0 0 64 54" className={styles.machine} aria-hidden="true">
      {kind === "kubernetes" ? (
        <>
          <path className={styles.left} d="M4 26v7a28 14 0 0 0 56 0v-7z" />
          <ellipse className={styles.top} cx="32" cy="26" rx="28" ry="14" />
          <path className={styles.led} d="M14 40.5q8 4.5 18 4.5" />
        </>
      ) : (
        <>
          <path className={styles.left} d={`M4 26l28 14v${depth}l-28-14z`} />
          <path className={styles.right} d={`M60 26l-28 14v${depth}l28-14z`} />
          <path className={styles.top} d="M4 26l28-14 28 14-28 14z" />
          {depth > 7 && <path className={styles.seam} d="M4 33l28 14 28-14" />}
          <path className={styles.led} d="M8 31.5l10 5" />
          {depth > 7 && <path className={styles.led} d="M8 38.5l10 5" />}
        </>
      )}
      {blocks.map((state, i) => {
        const [a, b] = CELLS[i];
        return (
          <g key={i} data-state={state} transform={`translate(${32 + (a - b) * 7.5} ${26 + (a + b - 2) * 3.75})`}>
            <path className={styles.block} d="M-6-4L0-1 6-4V0L0 3-6 0z" />
            <path className={styles.lid} d="M-6-4L0-7 6-4 0-1z" />
          </g>
        );
      })}
    </svg>
  );
}
