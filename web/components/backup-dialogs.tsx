"use client";

import { useState } from "react";
import Link from "next/link";
import { CheckCircle2, ShieldCheck, XCircle } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  api,
  type BackupJob,
  type BackupSourceKind,
  type BackupTarget,
  type BackupTargetKind,
  type BackupVerification,
  type Host,
} from "@/lib/api";

const cronPresets = [
  { label: "Manual only", value: "" },
  { label: "Hourly", value: "0 * * * *" },
  { label: "Daily 02:00 UTC", value: "0 2 * * *" },
  { label: "Weekly Sun 03:00 UTC", value: "0 3 * * 0" },
];

const weekdays = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

function describeCron(expr: string): string {
  const s = expr.trim();
  if (!s) return "Runs only when triggered manually or via MCP.";
  if (s === "@hourly") return "Every hour at :00 UTC.";
  if (s === "@daily") return "Every day at 00:00 UTC.";
  if (s === "@weekly") return "Every Sunday at 00:00 UTC.";
  const parts = s.split(/\s+/);
  if (parts.length !== 5) return "Expected 5 fields: minute hour day-of-month month day-of-week (UTC).";
  const [min, hour, dom, mon, dow] = parts;
  const pad = (v: string) => v.padStart(2, "0");
  if (/^\d+$/.test(min) && hour === "*" && dom === "*" && mon === "*" && dow === "*") {
    return `Every hour at :${pad(min)} UTC.`;
  }
  if (/^\d+$/.test(min) && /^\d+$/.test(hour) && dom === "*" && mon === "*" && dow === "*") {
    return `Every day at ${pad(hour)}:${pad(min)} UTC.`;
  }
  if (/^\d+$/.test(min) && /^\d+$/.test(hour) && dom === "*" && mon === "*" && /^[0-7]$/.test(dow)) {
    const day = weekdays[Number(dow) % 7];
    return `Every ${day} at ${pad(hour)}:${pad(min)} UTC.`;
  }
  return "Custom cron schedule (minute hour day month weekday, evaluated in UTC).";
}

const selectCls =
  "flex h-10 w-full rounded-md border border-input bg-background px-3 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

export function TargetDialog({
  initial,
  hosts,
  onClose,
  onSaved,
}: {
  initial: BackupTarget | null;
  hosts: Host[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const cfg = (initial?.config ?? {}) as Record<string, unknown>;
  const [name, setName] = useState(initial?.name ?? "");
  const [kind, setKind] = useState<BackupTargetKind>(initial?.kind ?? "local");
  const [localPath, setLocalPath] = useState(String(cfg.path ?? "default"));
  const [sftpHostID, setSftpHostID] = useState(String(cfg.host_id ?? hosts[0]?.id ?? ""));
  const [sftpPath, setSftpPath] = useState(String(cfg.path ?? "/var/backups/opsgate"));
  const [s3Endpoint, setS3Endpoint] = useState(String(cfg.endpoint ?? ""));
  const [s3Region, setS3Region] = useState(String(cfg.region ?? "us-east-1"));
  const [s3Bucket, setS3Bucket] = useState(String(cfg.bucket ?? ""));
  const [s3Prefix, setS3Prefix] = useState(String(cfg.prefix ?? ""));
  const [s3AccessKey, setS3AccessKey] = useState(String(cfg.access_key ?? ""));
  const [s3Secret, setS3Secret] = useState("");
  const [s3PathStyle, setS3PathStyle] = useState(cfg.path_style !== false);
  const [s3Insecure, setS3Insecure] = useState(Boolean(cfg.insecure_tls));
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      let config: Record<string, unknown>;
      if (kind === "local") {
        config = { path: localPath.trim() };
      } else if (kind === "sftp") {
        config = { host_id: Number(sftpHostID), path: sftpPath.trim() };
      } else {
        config = {
          endpoint: s3Endpoint.trim(),
          region: s3Region.trim() || "us-east-1",
          bucket: s3Bucket.trim(),
          prefix: s3Prefix.trim(),
          access_key: s3AccessKey.trim(),
          path_style: s3PathStyle,
          insecure_tls: s3Insecure,
        };
      }
      const body = { name: name.trim(), kind, config, secret: kind === "s3" ? s3Secret : "" };
      if (initial) {
        await api(`/backups/targets/${initial.id}`, { method: "PUT", body });
      } else {
        await api("/backups/targets", { method: "POST", body });
      }
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save target");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog title={initial ? `Edit target · ${initial.name}` : "Add backup target"} onDismiss={onClose}>
      <form onSubmit={submit} className="space-y-4">
        <div className="space-y-1.5">
          <Label htmlFor="tgt-name">Target name</Label>
          <Input
            id="tgt-name"
            data-initial-focus
            required
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="nas-sftp or minio-prod"
            autoCorrect="off"
            autoCapitalize="none"
            spellCheck={false}
          />
        </div>

        <fieldset className="space-y-2">
          <legend className="text-sm font-medium">Destination type</legend>
          <div className="grid grid-cols-3 gap-2">
            {(
              [
                ["local", "Local"],
                ["sftp", "SFTP host"],
                ["s3", "S3-compatible"],
              ] as const
            ).map(([val, label]) => (
              <label
                key={val}
                className={`flex cursor-pointer items-center justify-center gap-2 rounded-md border px-3 py-2 text-sm transition-colors ${
                  kind === val ? "border-primary bg-primary/10 text-primary" : "border-input hover:bg-muted"
                }`}
              >
                <input
                  type="radio"
                  name="target_kind"
                  value={val}
                  checked={kind === val}
                  onChange={() => setKind(val)}
                  className="sr-only"
                />
                {label}
              </label>
            ))}
          </div>
        </fieldset>

        {kind === "local" && (
          <div className="space-y-1.5">
            <Label htmlFor="tgt-local-path">Directory path</Label>
            <Input
              id="tgt-local-path"
              required
              value={localPath}
              onChange={(e) => setLocalPath(e.target.value)}
              placeholder="default (stored under /data/backups/default) or /mnt/backups"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
            />
            <p className="text-xs text-muted-foreground">
              Relative paths are stored inside OpsGate&apos;s data directory.
            </p>
          </div>
        )}

        {kind === "sftp" && (
          <div className="space-y-3">
            <div className="space-y-1.5">
              <Label htmlFor="tgt-sftp-host">Inventory host</Label>
              <select
                id="tgt-sftp-host"
                required
                value={sftpHostID}
                onChange={(e) => setSftpHostID(e.target.value)}
                className={selectCls}
              >
                <option value="">Select a host…</option>
                {hosts.map((h) => (
                  <option key={h.id} value={h.id} className="bg-background">
                    {h.name} ({h.address})
                  </option>
                ))}
              </select>
              <p className="text-xs text-muted-foreground">
                Reuses the host&apos;s encrypted SSH credential and pinned host key.{" "}
                {hosts.length === 0 && (
                  <Link href="/hosts/" className="underline">
                    Add a host first.
                  </Link>
                )}
              </p>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="tgt-sftp-path">Remote directory</Label>
              <Input
                id="tgt-sftp-path"
                required
                value={sftpPath}
                onChange={(e) => setSftpPath(e.target.value)}
                placeholder="/var/backups/opsgate"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
              />
            </div>
          </div>
        )}

        {kind === "s3" && (
          <div className="space-y-3">
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="tgt-s3-ep">Endpoint URL</Label>
                <Input
                  id="tgt-s3-ep"
                  required
                  value={s3Endpoint}
                  onChange={(e) => setS3Endpoint(e.target.value)}
                  placeholder="https://s3.eu-central-1.amazonaws.com"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="tgt-s3-region">Region</Label>
                <Input
                  id="tgt-s3-region"
                  value={s3Region}
                  onChange={(e) => setS3Region(e.target.value)}
                  placeholder="us-east-1"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="tgt-s3-bucket">Bucket</Label>
                <Input
                  id="tgt-s3-bucket"
                  required
                  value={s3Bucket}
                  onChange={(e) => setS3Bucket(e.target.value)}
                  placeholder="opsgate-backups"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="tgt-s3-prefix">Key prefix (optional)</Label>
                <Input
                  id="tgt-s3-prefix"
                  value={s3Prefix}
                  onChange={(e) => setS3Prefix(e.target.value)}
                  placeholder="prod"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="tgt-s3-ak">Access key</Label>
                <Input
                  id="tgt-s3-ak"
                  required
                  value={s3AccessKey}
                  onChange={(e) => setS3AccessKey(e.target.value)}
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="tgt-s3-sk">
                  Secret key {initial?.secret_set ? "(leave blank to keep)" : ""}
                </Label>
                <Input
                  id="tgt-s3-sk"
                  type="password"
                  autoComplete="new-password"
                  required={!initial?.secret_set}
                  value={s3Secret}
                  onChange={(e) => setS3Secret(e.target.value)}
                />
              </div>
            </div>
            <div className="flex flex-wrap gap-4 pt-1 text-sm">
              <label className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={s3PathStyle}
                  onChange={(e) => setS3PathStyle(e.target.checked)}
                />
                Path-style URLs (MinIO, Garage, R2)
              </label>
              <label className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={s3Insecure}
                  onChange={(e) => setS3Insecure(e.target.checked)}
                />
                Allow self-signed TLS
              </label>
            </div>
          </div>
        )}

        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" disabled={busy}>
            {busy ? "Saving…" : "Save target"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

export function JobDialog({
  initial,
  hosts,
  targets,
  onClose,
  onSaved,
}: {
  initial: BackupJob | null;
  hosts: Host[];
  targets: BackupTarget[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const sc = (initial?.source_config ?? {}) as Record<string, unknown>;
  const vc = (initial?.verify_config ?? {}) as Record<string, unknown>;

  const [name, setName] = useState(initial?.name ?? "");
  const [enabled, setEnabled] = useState(initial ? initial.enabled : true);
  const [hostID, setHostID] = useState(String(initial?.host_id ?? hosts[0]?.id ?? ""));
  const [sourceKind, setSourceKind] = useState<BackupSourceKind>(initial?.source_kind ?? "postgres");
  const [container, setContainer] = useState(String(sc.container ?? ""));
  const [database, setDatabase] = useState(String(sc.database ?? ""));
  const [username, setUsername] = useState(String(sc.username ?? (initial?.source_kind === "mysql" ? "root" : "postgres")));
  const [dbHost, setDbHost] = useState(String(sc.host ?? ""));
  const [dbPort, setDbPort] = useState(sc.port ? String(sc.port) : "");
  const [sourceSecret, setSourceSecret] = useState("");
  const [volume, setVolume] = useState(String(sc.volume ?? ""));
  const [helperImage, setHelperImage] = useState(String(sc.helper_image ?? "alpine:3.20"));
  const [dirPath, setDirPath] = useState(String(sc.path ?? "/etc"));

  const [targetID, setTargetID] = useState(String(initial?.target_id ?? targets[0]?.id ?? ""));
  const [schedule, setSchedule] = useState(initial?.schedule ?? "0 2 * * *");
  const [retention, setRetention] = useState(String(initial?.retention_count ?? 7));
  const [encrypt, setEncrypt] = useState(initial ? initial.encrypt : true);

  const [verifyEnabled, setVerifyEnabled] = useState(initial?.verify_enabled ?? false);
  const [verifyHostID, setVerifyHostID] = useState(String(initial?.verify_host_id ?? hosts[0]?.id ?? ""));
  const [verifySchedule, setVerifySchedule] = useState(initial?.verify_schedule ?? "0 4 * * 0");
  const [verifyImage, setVerifyImage] = useState(String(vc.image ?? ""));
  const [checkQuery, setCheckQuery] = useState(String(vc.check_query ?? ""));
  const [checkPath, setCheckPath] = useState(String(vc.check_path ?? ""));
  const [minFiles, setMinFiles] = useState(vc.min_files !== undefined ? String(vc.min_files) : "1");

  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      let source_config: Record<string, unknown>;
      if (sourceKind === "postgres" || sourceKind === "mysql") {
        source_config = {
          container: container.trim(),
          database: database.trim(),
          username: username.trim(),
          host: dbHost.trim(),
          port: dbPort ? Number(dbPort) : 0,
        };
      } else if (sourceKind === "docker_volume") {
        source_config = { volume: volume.trim(), helper_image: helperImage.trim() || "alpine:3.20" };
      } else {
        source_config = { path: dirPath.trim() };
      }

      const verify_config: Record<string, unknown> = {};
      if (verifyImage.trim()) verify_config.image = verifyImage.trim();
      if (sourceKind === "postgres" || sourceKind === "mysql") {
        if (checkQuery.trim()) verify_config.check_query = checkQuery.trim();
      } else {
        if (checkPath.trim()) verify_config.check_path = checkPath.trim();
        if (minFiles.trim() !== "") verify_config.min_files = Number(minFiles);
      }

      const body = {
        name: name.trim(),
        enabled,
        host_id: Number(hostID),
        source_kind: sourceKind,
        source_config,
        source_secret: sourceSecret,
        target_id: Number(targetID),
        schedule: schedule.trim(),
        retention_count: Number(retention) || 7,
        encrypt,
        verify_enabled: verifyEnabled,
        verify_host_id: verifyEnabled && verifyHostID ? Number(verifyHostID) : null,
        verify_schedule: verifyEnabled ? verifySchedule.trim() : "",
        verify_config,
      };
      if (initial) {
        await api(`/backups/jobs/${initial.id}`, { method: "PUT", body });
      } else {
        await api("/backups/jobs", { method: "POST", body });
      }
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save backup job");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      title={initial ? `Edit job · ${initial.name}` : "New backup job"}
      onDismiss={onClose}
      className="max-w-2xl"
    >
      <form onSubmit={submit} className="max-h-[75dvh] space-y-5 overflow-y-auto pr-1">
        {hosts.length === 0 && (
          <p className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            No SSH hosts found in your inventory yet.{" "}
            <Link href="/hosts/" className="underline">
              Add a host first
            </Link>{" "}
            before creating a backup job.
          </p>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor="job-name">Job name</Label>
            <Input
              id="job-name"
              data-initial-focus
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="prod-postgres"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="job-host">Source host (SSH)</Label>
            <select id="job-host" required value={hostID} onChange={(e) => setHostID(e.target.value)} className={selectCls}>
              <option value="">Select a host…</option>
              {hosts.map((h) => (
                <option key={h.id} value={h.id} className="bg-background">
                  {h.name} ({h.address})
                </option>
              ))}
            </select>
          </div>
        </div>

        <fieldset className="space-y-3 rounded-lg border p-3">
          <legend className="px-1 text-sm font-medium">Source</legend>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            {(
              [
                ["postgres", "PostgreSQL"],
                ["mysql", "MySQL / MariaDB"],
                ["docker_volume", "Docker volume"],
                ["directory", "Directory"],
              ] as const
            ).map(([val, label]) => (
              <label
                key={val}
                className={`flex cursor-pointer items-center justify-center rounded-md border px-2 py-2 text-xs font-medium transition-colors ${
                  sourceKind === val ? "border-primary bg-primary/10 text-primary" : "border-input hover:bg-muted"
                }`}
              >
                <input
                  type="radio"
                  name="source_kind"
                  value={val}
                  checked={sourceKind === val}
                  onChange={() => {
                    setSourceKind(val);
                    if (!initial && val === "mysql" && username === "postgres") setUsername("root");
                    if (!initial && val === "postgres" && username === "root") setUsername("postgres");
                  }}
                  className="sr-only"
                />
                {label}
              </label>
            ))}
          </div>

          {(sourceKind === "postgres" || sourceKind === "mysql") && (
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="src-container">Docker container (optional)</Label>
                <Input
                  id="src-container"
                  value={container}
                  onChange={(e) => setContainer(e.target.value)}
                  placeholder="Leave empty if DB runs directly on host"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="src-db">Database name</Label>
                <Input
                  id="src-db"
                  required
                  value={database}
                  onChange={(e) => setDatabase(e.target.value)}
                  placeholder="opsgate"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="src-user">DB user</Label>
                <Input
                  id="src-user"
                  required
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="src-pw">
                  DB password {initial?.source_secret_set ? "(leave blank to keep)" : "(optional)"}
                </Label>
                <Input
                  id="src-pw"
                  type="password"
                  autoComplete="new-password"
                  value={sourceSecret}
                  onChange={(e) => setSourceSecret(e.target.value)}
                />
                <p className="text-xs text-muted-foreground">
                  Stored encrypted; sent over SSH stdin and never logged.
                </p>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="src-dbhost">DB host (optional)</Label>
                <Input
                  id="src-dbhost"
                  value={dbHost}
                  onChange={(e) => setDbHost(e.target.value)}
                  placeholder="127.0.0.1"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="src-dbport">DB port (optional)</Label>
                <Input
                  id="src-dbport"
                  inputMode="numeric"
                  value={dbPort}
                  onChange={(e) => setDbPort(e.target.value)}
                  placeholder={sourceKind === "postgres" ? "5432" : "3306"}
                />
              </div>
            </div>
          )}

          {sourceKind === "docker_volume" && (
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="src-vol">Volume name</Label>
                <Input
                  id="src-vol"
                  required
                  value={volume}
                  onChange={(e) => setVolume(e.target.value)}
                  placeholder="app_data"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="src-helper">Helper image</Label>
                <Input
                  id="src-helper"
                  value={helperImage}
                  onChange={(e) => setHelperImage(e.target.value)}
                  placeholder="alpine:3.20"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </div>
            </div>
          )}

          {sourceKind === "directory" && (
            <div className="space-y-1.5">
              <Label htmlFor="src-dir">Absolute path on host</Label>
              <Input
                id="src-dir"
                required
                value={dirPath}
                onChange={(e) => setDirPath(e.target.value)}
                placeholder="/etc/nginx"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
              />
            </div>
          )}
        </fieldset>

        <fieldset className="space-y-3 rounded-lg border p-3">
          <legend className="px-1 text-sm font-medium">Destination, schedule &amp; retention</legend>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Label htmlFor="job-target">Backup target</Label>
              <select
                id="job-target"
                required
                value={targetID}
                onChange={(e) => setTargetID(e.target.value)}
                className={selectCls}
              >
                <option value="">Select a target…</option>
                {targets.map((t) => (
                  <option key={t.id} value={t.id} className="bg-background">
                    {t.name} ({t.kind})
                  </option>
                ))}
              </select>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="job-ret">Keep last N backups</Label>
              <Input
                id="job-ret"
                inputMode="numeric"
                required
                value={retention}
                onChange={(e) => setRetention(e.target.value)}
              />
            </div>
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="job-sched">Backup schedule (5-field cron UTC, empty = manual)</Label>
            <Input
              id="job-sched"
              value={schedule}
              onChange={(e) => setSchedule(e.target.value)}
              placeholder="0 2 * * *"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
            />
            <p className="text-xs text-muted-foreground">{describeCron(schedule)}</p>
            <div className="flex flex-wrap gap-1.5 pt-1">
              {cronPresets.map((p) => (
                <Button key={p.label} type="button" size="sm" variant="outline" onClick={() => setSchedule(p.value)}>
                  {p.label}
                </Button>
              ))}
            </div>
          </div>

          <div className="flex flex-wrap gap-5 pt-1 text-sm">
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={encrypt} onChange={(e) => setEncrypt(e.target.checked)} />
              Encrypt archive (AES-256-GCM)
            </label>
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
              Schedule enabled
            </label>
          </div>
        </fieldset>

        <fieldset className="space-y-3 rounded-lg border p-3">
          <legend className="px-1 text-sm font-medium">Independent restore verification</legend>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={verifyEnabled}
              onChange={(e) => setVerifyEnabled(e.target.checked)}
            />
            Verify restores automatically on a dedicated Docker host (independent schedule)
          </label>

          {verifyEnabled && (
            <div className="space-y-3 pt-1">
              <p className="text-xs text-muted-foreground">
                OpsGate decrypts the latest archive, verifies its SHA-256 checksum, starts a temporary container with{" "}
                <code className="font-mono">--network none</code> on the chosen Docker host, restores the data, runs the
                check, and removes the container automatically.
              </p>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label htmlFor="ver-host">Dedicated Docker verify host</Label>
                  <select
                    id="ver-host"
                    required
                    value={verifyHostID}
                    onChange={(e) => setVerifyHostID(e.target.value)}
                    className={selectCls}
                  >
                    <option value="">Select a Docker host…</option>
                    {hosts.map((h) => (
                      <option key={h.id} value={h.id} className="bg-background">
                        {h.name} ({h.address})
                      </option>
                    ))}
                  </select>
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor="ver-image">Docker image (optional)</Label>
                  <Input
                    id="ver-image"
                    value={verifyImage}
                    onChange={(e) => setVerifyImage(e.target.value)}
                    placeholder={
                      sourceKind === "postgres"
                        ? "postgres:18-alpine"
                        : sourceKind === "mysql"
                          ? "mariadb:11"
                          : "alpine:3.20"
                    }
                    autoCorrect="off"
                    autoCapitalize="none"
                    spellCheck={false}
                  />
                </div>
              </div>

              <div className="space-y-1.5">
                <Label htmlFor="ver-sched">Verification schedule (cron UTC, independent of backup)</Label>
                <Input
                  id="ver-sched"
                  value={verifySchedule}
                  onChange={(e) => setVerifySchedule(e.target.value)}
                  placeholder="0 4 * * 0"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
                <p className="text-xs text-muted-foreground">{describeCron(verifySchedule)}</p>
                <div className="flex flex-wrap gap-1.5 pt-1">
                  {cronPresets.map((p) => (
                    <Button
                      key={p.label}
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => setVerifySchedule(p.value)}
                    >
                      {p.label}
                    </Button>
                  ))}
                </div>
              </div>

              {sourceKind === "postgres" || sourceKind === "mysql" ? (
                <div className="space-y-1.5">
                  <Label htmlFor="ver-query">Integrity check SQL query (optional)</Label>
                  <Input
                    id="ver-query"
                    value={checkQuery}
                    onChange={(e) => setCheckQuery(e.target.value)}
                    placeholder="Default: count restored tables"
                    autoCorrect="off"
                    autoCapitalize="none"
                    spellCheck={false}
                  />
                </div>
              ) : (
                <div className="grid gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label htmlFor="ver-min">Minimum extracted files</Label>
                    <Input
                      id="ver-min"
                      inputMode="numeric"
                      value={minFiles}
                      onChange={(e) => setMinFiles(e.target.value)}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label htmlFor="ver-path">Expected relative file (optional)</Label>
                    <Input
                      id="ver-path"
                      value={checkPath}
                      onChange={(e) => setCheckPath(e.target.value)}
                      placeholder="nginx.conf"
                      autoCorrect="off"
                      autoCapitalize="none"
                      spellCheck={false}
                    />
                  </div>
                </div>
              )}
            </div>
          )}
        </fieldset>

        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" disabled={busy}>
            {busy ? "Saving…" : "Save job"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

export function ReportDialog({ verification, onClose }: { verification: BackupVerification; onClose: () => void }) {
  const Check = ({ ok, label }: { ok: boolean; label: string }) => (
    <div className="flex items-center gap-2 rounded-md border px-3 py-2 text-sm">
      {ok ? <CheckCircle2 className="size-4 text-success" /> : <XCircle className="size-4 text-destructive" />}
      <span>{label}</span>
    </div>
  );
  return (
    <Dialog title={`Verification #${verification.id} · ${verification.job_name}`} onDismiss={onClose} className="max-w-2xl">
      <div className="space-y-4">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <Badge variant={verification.status === "verified" ? "default" : "destructive"}>
            <ShieldCheck className="mr-1 size-3.5" />
            {verification.status}
          </Badge>
          <span className="text-muted-foreground">
            Run #{verification.run_id} · Host: <strong className="text-foreground">{verification.verify_host_name}</strong> ·{" "}
            {(verification.duration_ms / 1000).toFixed(1)}s
          </span>
        </div>

        <div className="grid gap-2 sm:grid-cols-3">
          <Check ok={verification.checksum_ok} label="Decrypt & SHA-256" />
          <Check ok={verification.restore_ok} label="Isolated restore" />
          <Check ok={verification.check_ok} label="Integrity check" />
        </div>

        {verification.summary && <p className="text-sm font-medium">{verification.summary}</p>}
        {verification.error && (
          <p role="alert" className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive">
            {verification.error}
          </p>
        )}

        <div>
          <p className="mb-1.5 text-xs font-medium text-muted-foreground">Execution report</p>
          <pre className="max-h-72 overflow-auto rounded-lg border bg-muted/40 p-3 font-mono text-xs whitespace-pre-wrap">
            {verification.report || "(no log output)"}
          </pre>
        </div>

        <div className="flex justify-end">
          <Button type="button" onClick={onClose}>
            Close
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
