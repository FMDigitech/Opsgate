export function fmtBytes(n?: number | null, perSec = false) {
  if (n == null || Number.isNaN(n)) return "—";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  let v = Math.max(0, n);
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v >= 100 || i === 0 ? 0 : 1)} ${units[i]}${perSec ? "/s" : ""}`;
}

export function fmtUptime(sec?: number | null) {
  if (sec == null || sec < 0) return "—";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

type Series = { label: string; color: string; values: (number | null | undefined)[] };

export function MetricChart({
  title,
  times,
  series,
  max,
  format,
}: {
  title: string;
  times: string[];
  series: Series[];
  max?: number;
  format: (n: number) => string;
}) {
  const W = 600;
  const H = 120;
  const numericVals = series.flatMap((s) => s.values.filter((v): v is number => typeof v === "number"));
  const top = max ?? Math.max(1, ...numericVals) * 1.1;
  const x = (i: number) => (times.length > 1 ? (i / (times.length - 1)) * W : W / 2);
  const y = (v: number) => H - Math.min(1, Math.max(0, v) / top) * H;
  const lastOf = (s: Series) => {
    for (let i = s.values.length - 1; i >= 0; i--) {
      if (typeof s.values[i] === "number") return s.values[i] as number;
    }
    return null;
  };
  const fmtTime = (iso: string) =>
    new Date(iso).toLocaleString([], {
      month: "short",
      day: "numeric",
      hour: "2-digit",
      minute: "2-digit",
    });

  return (
    <figure className="min-w-0 space-y-1">
      <figcaption className="flex flex-wrap items-baseline justify-between gap-x-4 text-sm">
        <span className="font-medium">{title}</span>
        <span className="flex flex-wrap gap-x-3 text-xs text-secondary-foreground">
          {series.map((s) => {
            const last = lastOf(s);
            return (
              <span key={s.label} className="inline-flex items-center gap-1.5">
                <span className="size-2 rounded-full" style={{ background: s.color }} />
                {s.label} <strong>{last != null ? format(last) : "—"}</strong>
              </span>
            );
          })}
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
        {series.map((s) => {
          const pts = s.values
            .map((v, i) => (typeof v === "number" ? `${x(i)},${y(v)}` : null))
            .filter(Boolean)
            .join(" ");
          if (!pts) return null;
          return (
            <polyline
              key={s.label}
              fill="none"
              stroke={s.color}
              strokeWidth={2}
              vectorEffect="non-scaling-stroke"
              points={pts}
            />
          );
        })}
      </svg>
      <div className="flex justify-between text-[11px] text-muted-foreground">
        <span>{times.length ? fmtTime(times[0]) : ""}</span>
        <span>max {format(top)}</span>
        <span>{times.length ? fmtTime(times[times.length - 1]) : ""}</span>
      </div>
    </figure>
  );
}

export function MeterBar({ value }: { value?: number | null }) {
  if (value == null) return <span className="text-xs text-muted-foreground">—</span>;
  const pct = Math.min(100, Math.max(0, value));
  const color = pct >= 90 ? "bg-destructive" : pct >= 75 ? "bg-amber-500" : "bg-primary";
  return (
    <div className="usage-meter flex items-center gap-2">
      <div className="h-1.5 w-16 overflow-hidden rounded-full bg-muted" aria-hidden="true">
        <div className={`h-full rounded-full ${color}`} style={{ width: `${pct}%` }} />
      </div>
      <span className="font-mono text-xs tabular-nums">{pct.toFixed(1)}%</span>
    </div>
  );
}
