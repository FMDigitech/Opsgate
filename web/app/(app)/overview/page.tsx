"use client";

import { useContext } from "react";
import Link from "next/link";
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Clock,
  Database,
  KeyRound,
  Monitor,
  RefreshCw,
  ShieldAlert,
  type LucideIcon,
} from "lucide-react";
import { PageHeader } from "@/components/ui/page";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { can, type DashboardSummary, type Role, type User } from "@/lib/api";
import { DashboardContext } from "@/lib/dashboard";
import { useUser } from "@/lib/user-context";
import { cn } from "@/lib/utils";
import { FleetMap } from "./fleet-map";
import styles from "./overview.module.css";

const OUTCOME_VARIANT = { ok: "default", denied: "destructive", error: "destructive", pending: "secondary" } as const;

export default function OverviewPage() {
  const { data, error, loading, refresh } = useContext(DashboardContext)!;
  const user = useUser();
  const { role } = user;

  return (
    <section className={styles.overview}>
      <PageHeader title="Overview">
        <Button
          variant="outline"
          size="icon"
          className="size-11 border-white/40 bg-transparent max-lg:ml-auto"
          onClick={refresh}
          aria-label="Refresh"
          title="Refresh"
          disabled={loading}
        >
          <RefreshCw className={cn("size-5", loading && "motion-safe:animate-spin")} />
        </Button>
      </PageHeader>

      {error && (
        <p role="alert" className="my-4 text-sm">
          {error}
        </p>
      )}
      {loading && !data && (
        <p role="status" className="py-6 text-muted-foreground">
          Loading fleet overview…
        </p>
      )}
      {data && (
        <>
          <Infrastructure data={data} user={user} />
          <Health data={data} user={user} />
          <Attention data={data} role={role} />
          {can(user, "audit") && <Audit events={data.recent_audit} />}
          <p className="mt-6 text-xs text-muted-foreground">OpsGate {data.version}</p>
        </>
      )}
    </section>
  );
}

function Infrastructure({ data, user }: { data: DashboardSummary; user: User }) {
  const { hosts, proxmox_servers, k8s_clusters } = data;
  if (!(["hosts", "proxmox", "kubernetes"] as const).some((s) => can(user, s))) return null;
  return (
    <section className={styles.infrastructure}>
      <div className={styles.inventory}>
        <h2>Infrastructure</h2>
        {can(user, "hosts") && (
          <Link href="/hosts/" className={styles.total}>
            <strong data-digits={String(hosts.total).length}>{hosts.total}</strong>
            <span>SSH {hosts.total === 1 ? "host" : "hosts"}</span>
          </Link>
        )}
      </div>
      <div className={styles.profiles}>
        <div className={styles.bar} aria-hidden="true">
          {hosts.total > 0 && (
            <>
              <span style={{ flex: hosts.trusted }} className="bg-primary" />
              <span style={{ flex: hosts.restricted }} className="bg-[#747983]" />
            </>
          )}
        </div>
        <div className={styles.legend} hidden={!can(user, "hosts")}>
          <span>
            <i className="bg-primary" />
            {hosts.trusted} trusted
          </span>
          <span>
            <i className="bg-[#747983]" />
            {hosts.restricted} restricted
          </span>
        </div>
        <div className={styles.platforms}>
          {can(user, "proxmox") && (
            <Link href="/proxmox/">
              <b>{proxmox_servers}</b> Proxmox {proxmox_servers === 1 ? "server" : "servers"}
            </Link>
          )}
          {can(user, "kubernetes") && (
            <Link href="/containers/?platform=k8s">
              <b>{k8s_clusters}</b> Kubernetes {k8s_clusters === 1 ? "cluster" : "clusters"}
            </Link>
          )}
        </div>
      </div>
      <FleetMap snapshot={data} monitored={can(user, "monitoring")} />
    </section>
  );
}

function Health({ data: { monitoring, backups }, user }: { data: DashboardSummary; user: User }) {
  const metrics = (
    [
      {
        section: "monitoring",
        label: "Monitored targets",
        icon: Monitor,
        href: "/monitoring/",
        ok: monitoring.targets_ok,
        total: monitoring.targets_total,
      },
      {
        section: "monitoring",
        label: "Service checks",
        icon: Activity,
        href: "/monitoring/?tab=checks",
        ok: monitoring.checks_up,
        total: monitoring.checks_total,
      },
      {
        section: "backups",
        label: "Verified backups",
        icon: Database,
        href: "/backups/",
        ok: backups.verified_ok,
        total: backups.jobs_total,
      },
    ] as const
  ).filter((m) => can(user, m.section));
  if (!metrics.length) return null;
  return (
    <div className={styles.health}>
      {metrics.map(({ label, icon: Icon, href, ok, total }) => (
        <Link href={href} key={label}>
          <Icon />
          <span>{label}</span>
          <strong className={ok < total ? "text-primary" : "text-white"}>
            {total ? (
              `${ok}/${total}`
            ) : (
              <span className="text-sm font-normal text-muted-foreground">None configured</span>
            )}
          </strong>
        </Link>
      ))}
    </div>
  );
}

type AttentionItem = {
  icon: LucideIcon;
  label: string;
  detail?: string;
  at?: string | null;
  href: string;
  severity?: string;
};

function attentionItems({ monitoring, approvals, backups, hosts }: DashboardSummary, role: Role) {
  const items: AttentionItem[] = monitoring.firing_rules.map((rule) => ({
    icon: AlertTriangle,
    label: rule.name,
    detail: rule.firing.map((f) => f.name).join(", "),
    at: rule.last_fired_at,
    severity: rule.severity,
    href: "/monitoring/",
  }));
  const problems = monitoring.problems ?? [];
  for (const p of problems)
    items.push({
      icon: AlertTriangle,
      label: `${p.name}: ${p.summary}`,
      detail: p.target_name,
      at: p.changed_at,
      severity: p.state === "crit" ? "critical" : "warning",
      href: `/monitoring/?target=${p.target_id}`,
    });

  // The dashboard API includes at most five alerts of each sort and five requests.
  const moreAlerts = monitoring.alerts_firing - monitoring.firing_rules.length - problems.length;
  if (moreAlerts > 0)
    items.push({
      icon: AlertTriangle,
      label: `${moreAlerts} more active alert${moreAlerts === 1 ? "" : "s"}`,
      href: "/monitoring/",
    });

  if (role !== "readonly") {
    for (const request of approvals.pending) {
      items.push({
        icon: Clock,
        label: request.command,
        detail: request.host_name,
        at: request.created_at,
        href: "/approvals/",
      });
    }
    const more = approvals.pending_count - approvals.pending.length;
    if (more > 0)
      items.push({ icon: Clock, label: `${more} more pending request${more === 1 ? "" : "s"}`, href: "/approvals/" });
  }

  const counts = [
    [monitoring.targets_error, "Unreachable targets", AlertTriangle, "/monitoring/"],
    [monitoring.checks_down, "Service checks down", Activity, "/monitoring/?tab=checks"],
    [backups.last_failed, "Failed backups", Database, "/backups/"],
    [backups.verified_failed, "Failed restore verifications", ShieldAlert, "/backups/"],
    [hosts.no_credential, "Hosts without SSH credentials", KeyRound, "/hosts/"],
  ] as const;
  for (const [count, label, icon, href] of counts) {
    if (count > 0) items.push({ icon, label, detail: String(count), href });
  }
  return items;
}

function EventTime({ at }: { at: string }) {
  const date = new Date(at);
  if (!Number.isFinite(date.getTime())) return null;
  const minutes = Math.max(0, Math.floor((Date.now() - date.getTime()) / 60000));
  const age = minutes < 1 ? "now" : minutes < 60 ? `${minutes}m ago` : `${Math.floor(minutes / 60)}h ago`;
  return (
    <time dateTime={at} title={date.toLocaleString()}>
      {minutes < 1440
        ? `${date.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" })} (${age})`
        : date.toLocaleDateString()}
    </time>
  );
}

function Attention({ data, role }: { data: DashboardSummary; role: Role }) {
  const items = attentionItems(data, role);
  return (
    <section className={styles.attention}>
      <h2>Needs attention</h2>
      {items.length > 0 ? (
        <ul>
          {items.map(({ label, icon: Icon, detail, href, severity, at }, index) => (
            <li key={index}>
              <Link href={href} className={styles.row}>
                <Icon
                  className={
                    Icon === Clock ? "text-white" : severity === "critical" ? "text-destructive" : "text-primary"
                  }
                />
                <strong title={label}>
                  {severity && (
                    <span className={severity === "critical" ? "text-destructive" : "sr-only"}>
                      {severity === "critical" ? "Critical · " : `${severity} alert · `}
                    </span>
                  )}
                  {label}
                </strong>
                <span className="font-mono" title={detail}>
                  {detail}
                </span>
                {at && <EventTime at={at} />}
                <ArrowRight />
              </Link>
            </li>
          ))}
        </ul>
      ) : (
        <p className="flex items-center gap-3 border-b py-4 text-secondary-foreground">
          <CheckCircle2 className="size-6 text-success" /> No issues or pending requests.
        </p>
      )}
      {role !== "readonly" && data.approvals.pending_count > 0 && (
        <Button asChild size="lg" className={styles.review}>
          <Link href="/approvals/">{role === "admin" ? "Review approvals" : "View my requests"}</Link>
        </Button>
      )}
    </section>
  );
}

function Audit({ events }: { events: DashboardSummary["recent_audit"] }) {
  return (
    <section className="mt-10">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <h2>Recent audit activity</h2>
        <Button variant="link" asChild>
          <Link href="/audit/">
            View all <ArrowRight />
          </Link>
        </Button>
      </div>
      {events.length ? (
        <ul className="divide-y border-y">
          {events.map((event) => (
            <li key={event.id} className="flex items-center justify-between gap-3 py-3 text-sm">
              <div className="min-w-0">
                <code className="font-mono">{event.action}</code>
                {event.target && <span className="text-secondary-foreground"> · {event.target}</span>}
                <p className="mt-1 text-muted-foreground">
                  {event.actor} · {new Date(event.at).toLocaleString()}
                </p>
              </div>
              <Badge variant={OUTCOME_VARIANT[event.outcome]}>{event.outcome}</Badge>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground">No audit events recorded yet.</p>
      )}
    </section>
  );
}
