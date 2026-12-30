"use client";

import { useCallback, useEffect, useState } from "react";
import {
  AlertTriangle,
  CheckCircle2,
  DatabaseBackup,
  Download,
  HardDrive,
  Lock,
  Play,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2,
  Wrench,
  XCircle,
} from "lucide-react";
import { JobDialog, ReportDialog, TargetDialog } from "@/components/backup-dialogs";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState, MetricStrip, PageHeader } from "@/components/ui/page";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  api,
  can,
  type BackupJob,
  type BackupRun,
  type BackupTarget,
  type BackupVerification,
  type Host,
} from "@/lib/api";
import { useUser } from "@/lib/user-context";
import { cn } from "@/lib/utils";

type Tab = "jobs" | "runs" | "verifications" | "targets";

function fmtBytes(n: number) {
  if (!n) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

function StatusBadge({ status }: { status: string }) {
  if (!status) return <span className="text-xs text-muted-foreground">—</span>;
  const ok = status === "ok" || status === "verified";
  const bad = status === "failed";
  return (
    <Badge variant={ok ? "default" : bad ? "destructive" : "secondary"} className="gap-1 capitalize">
      {ok && <CheckCircle2 className="size-3" />}
      {bad && <XCircle className="size-3" />}
      {status}
    </Badge>
  );
}

export default function BackupsPage() {
  const user = useUser();
  const isAdmin = user.role === "admin";
  const canOperate = user.role === "admin" || user.role === "operator";

  const [tab, setTab] = useState<Tab>("jobs");
  const [hosts, setHosts] = useState<Host[]>([]);
  const [targets, setTargets] = useState<BackupTarget[]>([]);
  const [jobs, setJobs] = useState<BackupJob[]>([]);
  const [runs, setRuns] = useState<BackupRun[]>([]);
  const [verifications, setVerifications] = useState<BackupVerification[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busyKey, setBusyKey] = useState("");

  const [editingTarget, setEditingTarget] = useState<BackupTarget | null | undefined>(undefined);
  const [editingJob, setEditingJob] = useState<BackupJob | null | undefined>(undefined);
  const [selectedReport, setSelectedReport] = useState<BackupVerification | null>(null);

  const load = useCallback(async () => {
    try {
      const [h, t, j, r, v] = await Promise.all([
        can(user, "hosts") ? api<Host[]>("/hosts") : [],
        api<BackupTarget[]>("/backups/targets"),
        api<BackupJob[]>("/backups/jobs"),
        api<BackupRun[]>("/backups/runs?limit=50"),
        api<BackupVerification[]>("/backups/verifications?limit=50"),
      ]);
      setHosts(h);
      setTargets(t);
      setJobs(j);
      setRuns(r);
      setVerifications(v);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not load backups");
    } finally {
      setLoading(false);
    }
  }, [user]);

  useEffect(() => {
    load();
  }, [load]);

  async function runJobNow(job: BackupJob) {
    setBusyKey(`run-${job.id}`);
    setError("");
    setNotice("");
    try {
      const res = await api<BackupRun>(`/backups/jobs/${job.id}/run`, { method: "POST" });
      setNotice(
        res.status === "ok"
          ? `Backup #${res.id} for "${job.name}" completed (${fmtBytes(res.size_bytes)}).`
          : `Backup #${res.id} failed: ${res.error ?? "unknown error"}`,
      );
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Backup failed");
    } finally {
      setBusyKey("");
    }
  }

  async function verifyNow(path: string, key: string) {
    setBusyKey(key);
    setError("");
    setNotice("");
    try {
      const v = await api<BackupVerification>(path, { method: "POST" });
      setNotice(`Verification #${v.id}: ${v.status} — ${v.summary}`);
      setSelectedReport(v);
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Verification failed");
    } finally {
      setBusyKey("");
    }
  }

  async function testTarget(t: BackupTarget) {
    setBusyKey(`test-${t.id}`);
    setError("");
    setNotice("");
    try {
      const res = await api<{ ok: boolean; error?: string }>(`/backups/targets/${t.id}/test`, { method: "POST" });
      if (res.ok) setNotice(`Target "${t.name}" is reachable and writable.`);
      else setError(`Target "${t.name}" check failed: ${res.error ?? "error"}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Target test failed");
    } finally {
      setBusyKey("");
    }
  }

  async function removeTarget(t: BackupTarget) {
    if (!window.confirm(`Delete backup target "${t.name}"?`)) return;
    try {
      await api(`/backups/targets/${t.id}`, { method: "DELETE" });
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not delete target");
    }
  }

  async function removeJob(j: BackupJob) {
    if (!window.confirm(`Delete backup job "${j.name}" and its history?`)) return;
    try {
      await api(`/backups/jobs/${j.id}`, { method: "DELETE" });
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not delete job");
    }
  }

  const verifiedCount = verifications.filter((v) => v.status === "verified").length;
  const failedCount =
    runs.filter((r) => r.status === "failed").length + verifications.filter((v) => v.status === "failed").length;

  const tabs: { id: Tab; label: string; count: number }[] = [
    { id: "jobs", label: "Jobs", count: jobs.length },
    { id: "runs", label: "Backups", count: runs.length },
    { id: "verifications", label: "Verifications", count: verifications.length },
    { id: "targets", label: "Targets", count: targets.length },
  ];

  function onTabKeyDown(e: React.KeyboardEvent, idx: number) {
    if (e.key !== "ArrowRight" && e.key !== "ArrowLeft") return;
    e.preventDefault();
    const next = (idx + (e.key === "ArrowRight" ? 1 : -1) + tabs.length) % tabs.length;
    setTab(tabs[next].id);
    document.getElementById(`backup-tab-${tabs[next].id}`)?.focus();
  }

  return (
    <section className="space-y-6">
      <PageHeader
        title="Backups"
        description="Encrypted backups and restore checks"
      >
        <Button type="button" variant="outline" className="mobile-icon" title="Refresh" onClick={load}>
          <RefreshCw /> <span className="max-sm:sr-only">Refresh</span>
        </Button>
        {isAdmin && (
          <>
            <Button type="button" variant="outline" onClick={() => setEditingTarget(null)}>
              <HardDrive /> Add target
            </Button>
            <Button type="button" onClick={() => setEditingJob(null)} disabled={targets.length === 0}>
              <Plus /> New job
            </Button>
          </>
        )}
      </PageHeader>

      <MetricStrip
        metrics={[
          { icon: DatabaseBackup, label: "Backup jobs", value: jobs.length },
          { icon: ShieldCheck, label: "Verified restores", value: verifiedCount },
          { icon: HardDrive, label: "Storage targets", value: targets.length },
          { icon: AlertTriangle, label: "Recent failures", value: failedCount, alert: failedCount > 0 },
        ]}
      />

      {!loading && (targets.length === 0 || jobs.length === 0 || verifiedCount === 0) && (
        <div className="border-b pb-6">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2>Quick setup guide</h2>
              <p className="text-xs text-muted-foreground">
                Follow these three steps to get automated encrypted backups with verified Docker restores.
              </p>
            </div>
          </div>
          <ol className="grid gap-3 md:grid-cols-3">
            <li className="flex flex-col justify-between gap-3 rounded-lg bg-card p-4">
              <div className="space-y-1">
                <div className="flex items-center gap-2 text-sm font-medium">
                  {targets.length > 0 ? (
                    <CheckCircle2 className="size-4 text-success" />
                  ) : (
                    <span className="grid size-6 place-items-center rounded-full bg-primary/15 text-xs font-bold text-primary">1</span>
                  )}
                  Add a storage target
                </div>
                <p className="text-xs text-muted-foreground">
                  Choose a local directory, an SFTP inventory host, or an S3-compatible bucket (MinIO, R2, AWS).
                </p>
              </div>
              {isAdmin && targets.length === 0 && (
                <div>
                  <Button type="button" size="sm" variant="outline" onClick={() => setEditingTarget(null)}>
                    <HardDrive className="size-3.5" /> Add target
                  </Button>
                </div>
              )}
            </li>
            <li className="flex flex-col justify-between gap-3 rounded-lg bg-card p-4">
              <div className="space-y-1">
                <div className="flex items-center gap-2 text-sm font-medium">
                  {jobs.length > 0 ? (
                    <CheckCircle2 className="size-4 text-success" />
                  ) : (
                    <span className="grid size-6 place-items-center rounded-full bg-primary/15 text-xs font-bold text-primary">2</span>
                  )}
                  Create a backup job
                </div>
                <p className="text-xs text-muted-foreground">
                  Pick Postgres, MySQL, a Docker volume or folder, set its cron schedule, and enable independent restore
                  verification on a Docker host.
                </p>
              </div>
              {isAdmin && targets.length > 0 && jobs.length === 0 && (
                <div>
                  <Button type="button" size="sm" onClick={() => setEditingJob(null)}>
                    <Plus className="size-3.5" /> New job
                  </Button>
                </div>
              )}
            </li>
            <li className="flex flex-col justify-between gap-3 rounded-lg bg-card p-4">
              <div className="space-y-1">
                <div className="flex items-center gap-2 text-sm font-medium">
                  {verifiedCount > 0 ? (
                    <CheckCircle2 className="size-4 text-success" />
                  ) : (
                    <span className="grid size-6 place-items-center rounded-full bg-primary/15 text-xs font-bold text-primary">3</span>
                  )}
                  Run &amp; verify a restore
                </div>
                <p className="text-xs text-muted-foreground">
                  Trigger a first backup and click Verify to test decryption, SHA-256 and an isolated Docker restore
                  right away.
                </p>
              </div>
              {canOperate && jobs.length > 0 && verifiedCount === 0 && (
                <div className="flex flex-wrap gap-1.5">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busyKey === `run-${jobs[0].id}`}
                    onClick={() => runJobNow(jobs[0])}
                  >
                    <Play className="size-3.5" /> Backup {jobs[0].name}
                  </Button>
                  {jobs[0].verify_host_id && runs.some((r) => r.job_id === jobs[0].id && r.status === "ok") && (
                    <Button
                      type="button"
                      size="sm"
                      disabled={busyKey === `verify-job-${jobs[0].id}`}
                      onClick={() => verifyNow(`/backups/jobs/${jobs[0].id}/verify`, `verify-job-${jobs[0].id}`)}
                    >
                      <ShieldCheck className="size-3.5" /> Verify now
                    </Button>
                  )}
                </div>
              )}
            </li>
          </ol>
        </div>
      )}

      {loading && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading backups…
        </p>
      )}
      {notice && (
        <p role="status" className="rounded-lg border border-primary/30 bg-primary/10 px-4 py-2.5 text-sm">
          {notice}
        </p>
      )}
      {error && (
        <p role="alert" className="rounded-lg border border-destructive/40 bg-destructive/10 px-4 py-2.5 text-sm text-destructive">
          {error}
        </p>
      )}

      <div
        role="tablist"
        aria-label="Backup sections"
        className="tab-list section-tabs"
      >
        {tabs.map((t, idx) => {
          const active = tab === t.id;
          return (
            <button
              key={t.id}
              id={`backup-tab-${t.id}`}
              type="button"
              role="tab"
              aria-selected={active}
              tabIndex={active ? 0 : -1}
              onClick={() => setTab(t.id)}
              onKeyDown={(e) => onTabKeyDown(e, idx)}
              className="tab"
            >
              <span>{t.label}</span>
              <span className="tab-count">{t.count}</span>
            </button>
          );
        })}
      </div>

      {tab === "jobs" && (
        <div role="tabpanel" aria-labelledby="backup-tab-jobs">
          {jobs.length > 0 ? (
            <Table className="backup-jobs" aria-label="Backup jobs">
              <TableHeader>
                <TableRow>
                  <TableHead>Job</TableHead>
                  <TableHead>Source</TableHead>
                  <TableHead>Target</TableHead>
                  <TableHead>Backup schedule</TableHead>
                  <TableHead>Last backup</TableHead>
                  <TableHead>Restore verification</TableHead>
                  <TableHead className="w-0" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {jobs.map((j) => (
                  <TableRow key={j.id}>
                    <TableCell data-label="Job">
                      <div className="font-medium">{j.name}</div>
                      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                        {j.encrypt && (
                          <span className="inline-flex items-center gap-1">
                            <Lock className="size-3" /> Encrypted
                          </span>
                        )}
                        <span>Keep {j.retention_count}</span>
                        {!j.enabled && <Badge variant="secondary">paused</Badge>}
                      </div>
                    </TableCell>
                    <TableCell data-label="Source">
                      <Badge variant="outline">{j.source_kind}</Badge>
                      <div className="mt-0.5 text-xs text-muted-foreground">{j.host_name}</div>
                    </TableCell>
                    <TableCell data-label="Target">
                      <div>{j.target_name}</div>
                      <div className="text-xs text-muted-foreground">{j.target_kind}</div>
                    </TableCell>
                    <TableCell data-label="Backup schedule">
                      <span className="font-mono text-xs">{j.schedule || "manual"}</span>
                    </TableCell>
                    <TableCell data-label="Last backup">
                      <StatusBadge status={j.last_backup_status} />
                      {j.last_backup_at && (
                        <div className="mt-0.5 text-xs text-muted-foreground">
                          {new Date(j.last_backup_at).toLocaleString()}
                        </div>
                      )}
                    </TableCell>
                    <TableCell data-label="Restore verification">
                      {j.verify_enabled ? (
                        <div>
                          <div className="flex items-center gap-1.5">
                            <StatusBadge status={j.last_verify_status} />
                            <span className="font-mono text-xs text-muted-foreground">
                              {j.verify_schedule || "manual"}
                            </span>
                          </div>
                          <div className="mt-0.5 text-xs text-muted-foreground">on {j.verify_host_name}</div>
                        </div>
                      ) : (
                        <span className="text-xs text-muted-foreground">disabled</span>
                      )}
                    </TableCell>
                    <TableCell>
                      <div className="job-actions flex flex-wrap gap-1">
                        {canOperate && (
                          <>
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              title="Backup"
                              disabled={busyKey === `run-${j.id}`}
                              onClick={() => runJobNow(j)}
                            >
                              <Play className="size-3.5" /> <span>{busyKey === `run-${j.id}` ? "Running…" : "Backup"}</span>
                            </Button>
                            {j.verify_host_id && (
                              <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                title="Verify"
                                disabled={busyKey === `verify-job-${j.id}`}
                                onClick={() => verifyNow(`/backups/jobs/${j.id}/verify`, `verify-job-${j.id}`)}
                              >
                                <ShieldCheck className="size-3.5" />{" "}
                                <span>{busyKey === `verify-job-${j.id}` ? "Verifying…" : "Verify"}</span>
                              </Button>
                            )}
                          </>
                        )}
                        {isAdmin && (
                          <>
                            <Button type="button" size="sm" variant="ghost" title="Edit job" onClick={() => setEditingJob(j)}>
                              <Wrench className="size-3.5" /> <span>Edit</span>
                            </Button>
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              aria-label={`Delete ${j.name}`}
                              onClick={() => removeJob(j)}
                            >
                              <Trash2 className="size-3.5" />
                            </Button>
                          </>
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          ) : (
            <EmptyState
              icon={DatabaseBackup}
              title="No backup jobs yet"
              description={
                targets.length === 0
                  ? "First add a backup destination target (local, SFTP or S3), then create your first backup job."
                  : "Create a backup job for PostgreSQL, MySQL, a Docker volume or a directory."
              }
            >
              {isAdmin && (
                <Button
                  type="button"
                  onClick={() => (targets.length === 0 ? setEditingTarget(null) : setEditingJob(null))}
                >
                  <Plus /> {targets.length === 0 ? "Add target" : "New job"}
                </Button>
              )}
            </EmptyState>
          )}
        </div>
      )}

      {tab === "runs" && (
        <div role="tabpanel" aria-labelledby="backup-tab-runs">
          {runs.length > 0 ? (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Run</TableHead>
                  <TableHead>Job</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead>Size / SHA-256</TableHead>
                  <TableHead>Restore verify</TableHead>
                  <TableHead>Started</TableHead>
                  <TableHead className="w-0" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {runs.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell data-label="Run" className="font-mono text-xs">
                      #{r.id}
                    </TableCell>
                    <TableCell data-label="Job">
                      <div className="font-medium">{r.job_name}</div>
                      <div className="text-xs text-muted-foreground">
                        {r.source_kind} → {r.target_name} ({r.trigger})
                      </div>
                    </TableCell>
                    <TableCell data-label="Status">
                      <StatusBadge status={r.status} />
                      {r.error && <div className="mt-0.5 max-w-xs truncate text-xs text-destructive">{r.error}</div>}
                    </TableCell>
                    <TableCell data-label="Size / SHA-256">
                      <div className="flex items-center gap-1.5">
                        <span>{fmtBytes(r.size_bytes)}</span>
                        {r.encrypted && <Lock className="size-3 text-muted-foreground" aria-label="Encrypted" />}
                      </div>
                      {r.sha256 && <div className="font-mono text-xs text-muted-foreground">{r.sha256.slice(0, 12)}…</div>}
                    </TableCell>
                    <TableCell data-label="Restore verify">
                      <StatusBadge status={r.last_verify_status} />
                    </TableCell>
                    <TableCell data-label="Started">
                      <div>{new Date(r.started_at).toLocaleString()}</div>
                      <div className="text-xs text-muted-foreground">{(r.duration_ms / 1000).toFixed(1)}s</div>
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap gap-1">
                        {canOperate && r.status === "ok" && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={busyKey === `verify-run-${r.id}`}
                            onClick={() => verifyNow(`/backups/runs/${r.id}/verify`, `verify-run-${r.id}`)}
                          >
                            <ShieldCheck className="size-3.5" />{" "}
                            {busyKey === `verify-run-${r.id}` ? "Verifying…" : "Verify restore"}
                          </Button>
                        )}
                        {isAdmin && r.status === "ok" && (
                          <Button type="button" size="sm" variant="ghost" asChild>
                            <a href={`/api/backups/runs/${r.id}/download`} download>
                              <Download className="size-3.5" /> Download
                            </a>
                          </Button>
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          ) : (
            <EmptyState icon={DatabaseBackup} title="No backup runs yet" description="Run a backup job to see archives here." />
          )}
        </div>
      )}

      {tab === "verifications" && (
        <div role="tabpanel" aria-labelledby="backup-tab-verifications">
          {verifications.length > 0 ? (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Verification</TableHead>
                  <TableHead>Job / Run</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead>Verify host</TableHead>
                  <TableHead>Summary</TableHead>
                  <TableHead>When</TableHead>
                  <TableHead className="w-0" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {verifications.map((v) => (
                  <TableRow key={v.id}>
                    <TableCell data-label="Verification" className="font-mono text-xs">
                      #{v.id}
                    </TableCell>
                    <TableCell data-label="Job / Run">
                      <div className="font-medium">{v.job_name}</div>
                      <div className="text-xs text-muted-foreground">
                        Run #{v.run_id} · {v.trigger}
                      </div>
                    </TableCell>
                    <TableCell data-label="Status">
                      <StatusBadge status={v.status} />
                    </TableCell>
                    <TableCell data-label="Verify host">{v.verify_host_name}</TableCell>
                    <TableCell data-label="Summary" className="max-w-sm whitespace-normal text-xs">
                      {v.summary || v.error || "—"}
                    </TableCell>
                    <TableCell data-label="When">
                      <div>{new Date(v.started_at).toLocaleString()}</div>
                      <div className="text-xs text-muted-foreground">{(v.duration_ms / 1000).toFixed(1)}s</div>
                    </TableCell>
                    <TableCell>
                      <Button type="button" size="sm" variant="outline" onClick={() => setSelectedReport(v)}>
                        Report
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          ) : (
            <EmptyState
              icon={ShieldCheck}
              title="No restore verifications yet"
              description="Enable restore verification on a job and run a verification to see detailed reports."
            />
          )}
        </div>
      )}

      {tab === "targets" && (
        <div role="tabpanel" aria-labelledby="backup-tab-targets">
          {targets.length > 0 ? (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Type</TableHead>
                  <TableHead>Location</TableHead>
                  <TableHead>Created</TableHead>
                  <TableHead className="w-0" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {targets.map((t) => {
                  const loc =
                    t.kind === "local"
                      ? String(t.config.path ?? "")
                      : t.kind === "sftp"
                        ? `host #${t.config.host_id}:${t.config.path ?? ""}`
                        : `${t.config.endpoint ?? ""}/${t.config.bucket ?? ""}${t.config.prefix ? "/" + t.config.prefix : ""}`;
                  return (
                    <TableRow key={t.id}>
                      <TableCell data-label="Name" className="font-medium">
                        {t.name}
                      </TableCell>
                      <TableCell data-label="Type">
                        <Badge variant="outline">{t.kind}</Badge>
                      </TableCell>
                      <TableCell data-label="Location" className="font-mono text-xs">
                        {loc}
                      </TableCell>
                      <TableCell data-label="Created">{new Date(t.created_at).toLocaleDateString()}</TableCell>
                      <TableCell>
                        {isAdmin && (
                          <div className="flex gap-1">
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              disabled={busyKey === `test-${t.id}`}
                              onClick={() => testTarget(t)}
                            >
                              {busyKey === `test-${t.id}` ? "Testing…" : "Test"}
                            </Button>
                            <Button type="button" size="sm" variant="ghost" onClick={() => setEditingTarget(t)}>
                              Edit
                            </Button>
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              aria-label={`Delete ${t.name}`}
                              onClick={() => removeTarget(t)}
                            >
                              <Trash2 className="size-3.5" />
                            </Button>
                          </div>
                        )}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          ) : (
            <EmptyState
              icon={HardDrive}
              title="No storage targets yet"
              description="Configure a local directory, SFTP server or S3-compatible bucket where encrypted backups will be stored."
            >
              {isAdmin && (
                <Button type="button" onClick={() => setEditingTarget(null)}>
                  <Plus /> Add target
                </Button>
              )}
            </EmptyState>
          )}
        </div>
      )}

      {editingTarget !== undefined && (
        <TargetDialog
          initial={editingTarget}
          hosts={hosts}
          onClose={() => setEditingTarget(undefined)}
          onSaved={() => {
            setEditingTarget(undefined);
            load();
          }}
        />
      )}

      {editingJob !== undefined && (
        <JobDialog
          initial={editingJob}
          hosts={hosts}
          targets={targets}
          onClose={() => setEditingJob(undefined)}
          onSaved={() => {
            setEditingJob(undefined);
            load();
          }}
        />
      )}

      {selectedReport && <ReportDialog verification={selectedReport} onClose={() => setSelectedReport(null)} />}
    </section>
  );
}
