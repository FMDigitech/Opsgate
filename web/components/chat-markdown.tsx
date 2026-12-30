"use client";

import { Fragment, useState, type ReactNode } from "react";
import { Check, Copy } from "lucide-react";
import { copyText } from "@/lib/utils";

const PALETTE = [
  "var(--color-primary, #f97316)",
  "#38bdf8",
  "var(--color-success, #34d399)",
  "#a78bfa",
  "#f43f5e",
  "#eab308",
];

type ChartSeries = {
  name?: string;
  label?: string;
  color?: string;
  values: number[];
};

type ChartSpec = {
  type?: "bar" | "line" | "pie";
  title?: string;
  unit?: string;
  max?: number;
  labels?: string[];
  values?: number[];
  series?: ChartSeries[];
};

function fmtVal(n: number, unit = "") {
  const s = Number.isInteger(n) ? String(n) : n.toFixed(Math.abs(n) >= 100 ? 0 : 1);
  return unit ? `${s}${unit === "%" ? "%" : ` ${unit}`}` : s;
}

function normalizeChart(raw: string): ChartSpec | null {
  try {
    const parsed = JSON.parse(raw) as ChartSpec;
    if (!parsed || typeof parsed !== "object") return null;
    const labels = Array.isArray(parsed.labels) ? parsed.labels.map(String) : [];
    let series: ChartSeries[] = [];
    if (Array.isArray(parsed.series) && parsed.series.length > 0) {
      series = parsed.series
        .filter((s) => s && Array.isArray(s.values))
        .map((s) => ({
          name: s.name || s.label || "Value",
          color: typeof s.color === "string" && /^#[0-9a-fA-F]{3,8}$/.test(s.color) ? s.color : undefined,
          values: s.values.map((v) => (typeof v === "number" && Number.isFinite(v) ? v : Number(v) || 0)),
        }));
    } else if (Array.isArray(parsed.values) && parsed.values.length > 0) {
      series = [
        {
          name: parsed.title || "Value",
          values: parsed.values.map((v) => (typeof v === "number" && Number.isFinite(v) ? v : Number(v) || 0)),
        },
      ];
    }
    if (!series.length) return null;
    const maxLen = Math.max(labels.length, ...series.map((s) => s.values.length));
    const normLabels = Array.from({ length: maxLen }, (_, i) => labels[i] ?? String(i + 1));
    return {
      type: parsed.type === "line" || parsed.type === "pie" ? parsed.type : "bar",
      title: typeof parsed.title === "string" ? parsed.title : undefined,
      unit: typeof parsed.unit === "string" ? parsed.unit : "",
      max: typeof parsed.max === "number" && parsed.max > 0 ? parsed.max : undefined,
      labels: normLabels,
      series,
    };
  } catch {
    return null;
  }
}

function ChatChart({ spec }: { spec: ChartSpec }) {
  const labels = spec.labels ?? [];
  const series = spec.series ?? [];
  const unit = spec.unit ?? "";
  const allVals = series.flatMap((s) => s.values);
  const maxVal = spec.max ?? Math.max(1, ...allVals) * (spec.type === "line" ? 1.1 : 1);

  if (spec.type === "line") {
    const W = 560;
    const H = 150;
    const padX = 10;
    const padY = 12;
    const innerW = W - padX * 2;
    const innerH = H - padY * 2;
    const x = (i: number) => (labels.length > 1 ? padX + (i / (labels.length - 1)) * innerW : W / 2);
    const y = (v: number) => padY + innerH - Math.min(1, Math.max(0, v) / maxVal) * innerH;

    return (
      <figure className="my-2 rounded-lg border bg-sidebar/70 p-3">
        <figcaption className="mb-2 flex flex-wrap items-baseline justify-between gap-2 text-xs">
          <span className="font-semibold text-foreground">{spec.title || "Chart"}</span>
          <span className="flex flex-wrap gap-3 text-muted-foreground">
            {series.map((s, si) => {
              const color = s.color || PALETTE[si % PALETTE.length];
              const last = s.values.at(-1);
              return (
                <span key={si} className="inline-flex items-center gap-1.5">
                  <span className="size-2 rounded-full" style={{ background: color }} />
                  {s.name}: <strong className="text-foreground">{last != null ? fmtVal(last, unit) : "—"}</strong>
                </span>
              );
            })}
          </span>
        </figcaption>
        <svg
          viewBox={`0 0 ${W} ${H}`}
          className="h-36 w-full rounded border bg-background/60"
          role="img"
          aria-label={spec.title ? `${spec.title} line chart` : "Line chart"}
        >
          {[0.25, 0.5, 0.75].map((f) => (
            <line
              key={f}
              x1={padX}
              x2={W - padX}
              y1={padY + innerH * f}
              y2={padY + innerH * f}
              stroke="currentColor"
              opacity={0.12}
            />
          ))}
          {series.map((s, si) => {
            const color = s.color || PALETTE[si % PALETTE.length];
            const pts = s.values.map((v, i) => `${x(i)},${y(v)}`).join(" ");
            return (
              <g key={si}>
                <polyline fill="none" stroke={color} strokeWidth={2.2} points={pts} />
                {s.values.length <= 24 &&
                  s.values.map((v, i) => <circle key={i} cx={x(i)} cy={y(v)} r={3} fill={color} />)}
              </g>
            );
          })}
        </svg>
        <div className="mt-1 flex justify-between text-[11px] text-muted-foreground">
          <span>{labels[0] ?? ""}</span>
          <span>max {fmtVal(maxVal, unit)}</span>
          <span>{labels.at(-1) ?? ""}</span>
        </div>
      </figure>
    );
  }

  // Horizontal grouped bar chart (great for comparing nodes, hosts, VMs, disks, CPU/RAM % — readable on both desktop & mobile).
  return (
    <figure className="my-2 rounded-lg border bg-sidebar/70 p-3">
      <figcaption className="mb-2.5 flex flex-wrap items-baseline justify-between gap-2 text-xs">
        <span className="font-semibold text-foreground">{spec.title || "Chart"}</span>
        {series.length > 1 && (
          <span className="flex flex-wrap gap-3 text-muted-foreground">
            {series.map((s, si) => (
              <span key={si} className="inline-flex items-center gap-1.5">
                <span className="size-2 rounded-full" style={{ background: s.color || PALETTE[si % PALETTE.length] }} />
                {s.name}
              </span>
            ))}
          </span>
        )}
      </figcaption>
      <div className="space-y-2.5" role="img" aria-label={spec.title ? `${spec.title} bar chart` : "Bar chart"}>
        {labels.map((lbl, li) => (
          <div key={li} className="space-y-1">
            <div className="flex items-baseline justify-between gap-2 text-xs">
              <span className="truncate font-medium text-foreground" title={lbl}>
                {lbl}
              </span>
              {series.length === 1 && (
                <span className="shrink-0 font-mono text-muted-foreground">
                  {fmtVal(series[0].values[li] ?? 0, unit)}
                </span>
              )}
            </div>
            <div className="space-y-1">
              {series.map((s, si) => {
                const v = s.values[li] ?? 0;
                const pct = Math.min(100, Math.max(0, (v / maxVal) * 100));
                const color = s.color || PALETTE[si % PALETTE.length];
                return (
                  <div key={si} className="flex items-center gap-2">
                    <div className="h-2.5 flex-1 overflow-hidden rounded-full bg-muted">
                      <div className="h-full rounded-full transition-all" style={{ width: `${pct}%`, background: color }} />
                    </div>
                    {series.length > 1 && (
                      <span className="w-16 shrink-0 text-right font-mono text-[11px] text-muted-foreground">
                        {fmtVal(v, unit)}
                      </span>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        ))}
      </div>
    </figure>
  );
}

function CodeBlock({ lang, code }: { lang: string; code: string }) {
  const [copied, setCopied] = useState(false);

  async function copy() {
    if (!(await copyText(code))) return;
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  }

  return (
    <div className="my-2 overflow-hidden rounded-lg border bg-sidebar">
      <div className="flex items-center justify-between border-b px-3 py-1 text-[11px] text-muted-foreground">
        <span className="font-mono uppercase">{lang || "code"}</span>
        <button
          type="button"
          onClick={copy}
          className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-muted hover:text-foreground"
        >
          {copied ? <Check className="size-3" /> : <Copy className="size-3" />}
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre className="overflow-x-auto p-3 font-mono text-xs leading-relaxed">
        <code>{code}</code>
      </pre>
    </div>
  );
}

// Inline Markdown parser: code, bold, italic, strikethrough, safe links.
// Never uses dangerouslySetInnerHTML; only http(s) and relative / links are rendered as <a>.
function renderInline(text: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  const token = /(`[^`]+`|\*\*[^*]+\*\*|__[^_]+__|~~[^~]+~~|\*[^*\n]+\*|_[^_\n]+_|\[[^\]]+\]\(([^)\s]+)\))/g;
  let last = 0;
  let match: RegExpExecArray | null;
  let k = 0;

  while ((match = token.exec(text)) !== null) {
    if (match.index > last) {
      nodes.push(text.slice(last, match.index));
    }
    const raw = match[0];
    k++;
    if (raw.startsWith("`") && raw.endsWith("`")) {
      nodes.push(
        <code key={k} className="rounded bg-muted px-1 py-0.5 font-mono text-[0.85em]">
          {raw.slice(1, -1)}
        </code>,
      );
    } else if ((raw.startsWith("**") && raw.endsWith("**")) || (raw.startsWith("__") && raw.endsWith("__"))) {
      nodes.push(<strong key={k}>{renderInline(raw.slice(2, -2))}</strong>);
    } else if (raw.startsWith("~~") && raw.endsWith("~~")) {
      nodes.push(<del key={k}>{renderInline(raw.slice(2, -2))}</del>);
    } else if ((raw.startsWith("*") && raw.endsWith("*")) || (raw.startsWith("_") && raw.endsWith("_"))) {
      nodes.push(<em key={k}>{renderInline(raw.slice(1, -1))}</em>);
    } else if (raw.startsWith("[")) {
      const mid = raw.indexOf("](");
      const label = raw.slice(1, mid);
      const href = raw.slice(mid + 2, -1);
      const safe = href.startsWith("https://") || href.startsWith("http://") || href.startsWith("/");
      if (safe) {
        nodes.push(
          <a
            key={k}
            href={href}
            target={href.startsWith("/") ? undefined : "_blank"}
            rel={href.startsWith("/") ? undefined : "noopener noreferrer"}
            className="text-primary underline underline-offset-2 hover:opacity-80"
          >
            {label}
          </a>,
        );
      } else {
        nodes.push(label);
      }
    }
    last = match.index + raw.length;
  }
  if (last < text.length) {
    nodes.push(text.slice(last));
  }
  return nodes;
}

function splitTableRow(line: string): string[] {
  const trimmed = line.trim().replace(/^\|/, "").replace(/\|$/, "");
  return trimmed.split("|").map((c) => c.trim());
}

function isTableSeparator(line: string): boolean {
  const trimmed = line.trim();
  if (!trimmed.includes("|") && !trimmed.includes("-")) return false;
  const cells = splitTableRow(trimmed);
  return cells.length > 0 && cells.every((c) => /^:?-{2,}:?$/.test(c));
}

type Block =
  | { kind: "heading"; level: number; text: string }
  | { kind: "code"; lang: string; code: string; closed: boolean }
  | { kind: "table"; headers: string[]; rows: string[][] }
  | { kind: "ul"; items: string[] }
  | { kind: "ol"; items: string[] }
  | { kind: "quote"; lines: string[] }
  | { kind: "hr" }
  | { kind: "para"; lines: string[] };

function parseBlocks(src: string): Block[] {
  const lines = src.replace(/\r\n/g, "\n").split("\n");
  const blocks: Block[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    const trimmed = line.trim();

    if (!trimmed) {
      i++;
      continue;
    }

    // Fenced code / chart block
    const fence = trimmed.match(/^```([A-Za-z0-9_-]*)/);
    if (fence) {
      const lang = fence[1].toLowerCase();
      const buf: string[] = [];
      let closed = false;
      i++;
      while (i < lines.length) {
        if (lines[i].trim().startsWith("```")) {
          closed = true;
          i++;
          break;
        }
        buf.push(lines[i]);
        i++;
      }
      blocks.push({ kind: "code", lang, code: buf.join("\n"), closed });
      continue;
    }

    // Horizontal rule
    if (/^(-{3,}|\*{3,}|_{3,})$/.test(trimmed)) {
      blocks.push({ kind: "hr" });
      i++;
      continue;
    }

    // Heading
    const heading = trimmed.match(/^(#{1,4})\s+(.+)$/);
    if (heading) {
      blocks.push({ kind: "heading", level: heading[1].length, text: heading[2].trim() });
      i++;
      continue;
    }

    // GFM Table
    if (trimmed.includes("|") && i + 1 < lines.length && isTableSeparator(lines[i + 1])) {
      const headers = splitTableRow(line);
      const rows: string[][] = [];
      i += 2;
      while (i < lines.length && lines[i].trim().includes("|") && lines[i].trim() !== "") {
        rows.push(splitTableRow(lines[i]));
        i++;
      }
      blocks.push({ kind: "table", headers, rows });
      continue;
    }

    // Blockquote
    if (trimmed.startsWith(">")) {
      const q: string[] = [];
      while (i < lines.length && lines[i].trim().startsWith(">")) {
        q.push(lines[i].trim().replace(/^>\s?/, ""));
        i++;
      }
      blocks.push({ kind: "quote", lines: q });
      continue;
    }

    // Unordered list
    if (/^[-*+]\s+/.test(trimmed)) {
      const items: string[] = [];
      while (i < lines.length && /^[-*+]\s+/.test(lines[i].trim())) {
        items.push(lines[i].trim().replace(/^[-*+]\s+/, ""));
        i++;
      }
      blocks.push({ kind: "ul", items });
      continue;
    }

    // Ordered list
    if (/^\d+\.\s+/.test(trimmed)) {
      const items: string[] = [];
      while (i < lines.length && /^\d+\.\s+/.test(lines[i].trim())) {
        items.push(lines[i].trim().replace(/^\d+\.\s+/, ""));
        i++;
      }
      blocks.push({ kind: "ol", items });
      continue;
    }

    // Paragraph (coalesce consecutive plain lines)
    const p: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() !== "" &&
      !lines[i].trim().startsWith("```") &&
      !/^#{1,4}\s+/.test(lines[i].trim()) &&
      !/^[-*+]\s+/.test(lines[i].trim()) &&
      !/^\d+\.\s+/.test(lines[i].trim()) &&
      !lines[i].trim().startsWith(">") &&
      !/^(-{3,}|\*{3,}|_{3,})$/.test(lines[i].trim()) &&
      !(lines[i].trim().includes("|") && i + 1 < lines.length && isTableSeparator(lines[i + 1]))
    ) {
      p.push(lines[i]);
      i++;
    }
    if (p.length > 0) blocks.push({ kind: "para", lines: p });
  }

  return blocks;
}

export function ChatMarkdown({ content, streaming }: { content: string; streaming?: boolean }) {
  if (!content) {
    return <p className="text-muted-foreground">{streaming ? "…" : ""}</p>;
  }
  const blocks = parseBlocks(content);

  return (
    <div className="space-y-2.5 text-sm leading-relaxed [overflow-wrap:anywhere]">
      {blocks.map((b, idx) => {
        switch (b.kind) {
          case "heading": {
            const cls =
              b.level === 1
                ? "text-base font-semibold pt-1"
                : b.level === 2
                  ? "text-[15px] font-semibold pt-1"
                  : "text-sm font-semibold pt-0.5";
            return (
              <div key={idx} role="heading" aria-level={Math.min(6, b.level + 2)} className={cls}>
                {renderInline(b.text)}
              </div>
            );
          }

          case "code": {
            if (b.lang === "chart" || b.lang === "opsgate-chart") {
              const spec = normalizeChart(b.code);
              if (spec) return <ChatChart key={idx} spec={spec} />;
              if (streaming && !b.closed) {
                return (
                  <p key={idx} className="rounded-lg border bg-sidebar px-3 py-2 text-xs text-muted-foreground">
                    Drawing chart…
                  </p>
                );
              }
            }
            return <CodeBlock key={idx} lang={b.lang} code={b.code} />;
          }

          case "table":
            return (
              <div
                key={idx}
                className="my-2 overflow-x-auto rounded-lg border"
                tabIndex={0}
                role="region"
                aria-label="Data table"
              >
                <table className="w-full border-collapse text-left text-xs">
                  <thead className="border-b bg-muted/50 text-muted-foreground">
                    <tr>
                      {b.headers.map((h, hi) => (
                        <th key={hi} className="px-2.5 py-1.5 font-medium whitespace-nowrap">
                          {renderInline(h)}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody className="divide-y">
                    {b.rows.map((r, ri) => (
                      <tr key={ri} className="hover:bg-muted/30">
                        {b.headers.map((_, ci) => (
                          <td key={ci} className="px-2.5 py-1.5 align-top">
                            {renderInline(r[ci] ?? "")}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            );

          case "ul":
            return (
              <ul key={idx} className="list-disc space-y-1 pl-5">
                {b.items.map((item, ii) => (
                  <li key={ii}>{renderInline(item)}</li>
                ))}
              </ul>
            );

          case "ol":
            return (
              <ol key={idx} className="list-decimal space-y-1 pl-5">
                {b.items.map((item, ii) => (
                  <li key={ii}>{renderInline(item)}</li>
                ))}
              </ol>
            );

          case "quote":
            return (
              <blockquote key={idx} className="border-l-2 border-primary/50 pl-3 text-muted-foreground">
                {b.lines.map((l, li) => (
                  <p key={li}>{renderInline(l)}</p>
                ))}
              </blockquote>
            );

          case "hr":
            return <hr key={idx} className="border-border" />;

          case "para":
            return (
              <p key={idx}>
                {b.lines.map((l, li) => (
                  <Fragment key={li}>
                    {li > 0 && <br />}
                    {renderInline(l)}
                  </Fragment>
                ))}
              </p>
            );
        }
      })}
    </div>
  );
}
