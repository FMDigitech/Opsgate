"use client";

import { useContext, type ReactNode } from "react";
import { Search, type LucideIcon } from "lucide-react";
import { DashboardContext } from "@/lib/dashboard";
import { Button } from "./button";

type HeadingProps = { title: string; description?: ReactNode; children?: ReactNode };

export function QuickSearchButton() {
  const dashboard = useContext(DashboardContext);
  if (!dashboard) return null;
  return (
    <Button
      variant="outline"
      className="console-search ml-auto hidden lg:flex"
      onClick={dashboard.search}
      aria-keyshortcuts="Control+k Meta+k"
      aria-label="Quick search"
      title="Quick search"
    >
      <Search />
      <span>Search…</span>
      <kbd>{navigator.platform?.includes("Mac") ? "⌘ K" : "Ctrl K"}</kbd>
    </Button>
  );
}

export function PageHeader({ title, description, children }: HeadingProps) {
  return (
    <header className="page-heading">
      <div className="page-title">
        <h1>{title}</h1>
        {description && <p>{description}</p>}
      </div>
      <QuickSearchButton />
      {children && <div className="page-actions">{children}</div>}
    </header>
  );
}

type Metric = { icon: LucideIcon; label: string; value: number; detail?: string; alert?: boolean };

export function MetricStrip({ metrics }: { metrics: Metric[] }) {
  return (
    <dl className="metric-strip">
      {metrics.map(({ icon: Icon, label, value, detail, alert }) => (
        <div key={label}>
          <dt>
            <Icon aria-hidden />
            {label}
          </dt>
          <dd className={alert ? "text-destructive" : ""}>{value}</dd>
          {detail && <dd>{detail}</dd>}
        </div>
      ))}
    </dl>
  );
}

export function EmptyState({ icon: Icon, title, description, children }: HeadingProps & { icon: LucideIcon }) {
  return (
    <div className="flex flex-col items-center gap-2 border-y bg-sidebar/40 px-4 py-12 text-center sm:py-16">
      <Icon aria-hidden className="mb-3 size-10 stroke-[1.4] text-primary" />
      <h2 className="text-xl">{title}</h2>
      {description && <p className="max-w-md text-sm leading-6 text-muted-foreground">{description}</p>}
      {children && <div className="mt-4">{children}</div>}
    </div>
  );
}
