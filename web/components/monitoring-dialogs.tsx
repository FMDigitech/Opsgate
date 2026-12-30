"use client";

import { useState } from "react";
import { AgentAddressField, AgentCommand, AgentContainersField, agentModules, AgentModulesField, canManageContainers, newAgentCommand } from "@/components/monitoring-agent";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  api,
  type AlertChannel,
  type AlertMetric,
  type AlertRule,
  type AlertSeverity,
  type CheckKind,
  type Host,
  type MonitorKind,
  type MonitorTarget,
  type ServiceCheck,
} from "@/lib/api";

const selectCls = "h-10 w-full rounded-md border bg-background px-3 text-sm";

// --- Monitor Target Dialog (agent / SNMP / node_exporter) ---

export function TargetDialog({
  initial,
  hosts,
  onSaved,
  onDismiss,
}: {
  initial: MonitorTarget | null;
  hosts: Host[];
  onSaved: () => void;
  onDismiss: () => void;
}) {
  const cfg = initial?.config ?? {};
  const [name, setName] = useState(initial?.name ?? "");
  const [kind, setKind] = useState<MonitorKind>(initial?.kind ?? "agent");
  const [enabled, setEnabled] = useState(initial ? initial.enabled : true);
  const [hostId, setHostId] = useState(String(initial?.host_id ?? ""));
  const [address, setAddress] = useState(initial?.address ?? "");
  const [port, setPort] = useState(String(initial?.port || 161));
  const [intervalSec, setIntervalSec] = useState(String(initial?.interval_sec ?? 60));
  const [snmpVersion, setSnmpVersion] = useState(String(cfg.version ?? "2c"));
  const [diskMount, setDiskMount] = useState(String(cfg.disk_mount ?? cfg.disk_path ?? ""));
  const [promUrl, setPromUrl] = useState(String(cfg.url ?? "http://127.0.0.1:9100/metrics"));
  const [agentUrl, setAgentUrl] = useState(String(cfg.url ?? window.location.origin));
  const [modules, setModules] = useState(agentModules(initial));
  const [containers, setContainers] = useState(false);
  const [command, setCommand] = useState("");
  const [authUser, setAuthUser] = useState(String(cfg.auth_user ?? ""));
  const [insecureTls, setInsecureTls] = useState(Boolean(cfg.insecure_tls));
  const [secret, setSecret] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      const payload: Record<string, unknown> = {
        name: name.trim(),
        kind,
        enabled,
        interval_sec: Number(intervalSec) || 60,
        secret,
      };
      if (kind === "agent") {
        payload.host_id = Number(hostId) || null;
        payload.config = { url: agentUrl.trim().replace(/\/+$/, ""), modules };
      } else if (kind === "snmp") {
        payload.address = address.trim();
        payload.port = Number(port) || 161;
        payload.config = { version: snmpVersion, ...(diskMount.trim() ? { disk_mount: diskMount.trim() } : {}) };
      } else {
        payload.config = {
          url: promUrl.trim(),
          auth_user: authUser.trim() || undefined,
          insecure_tls: insecureTls,
          ...(diskMount.trim() ? { disk_path: diskMount.trim() } : {}),
        };
      }
      const path = initial ? `/monitoring/targets/${initial.id}` : "/monitoring/targets";
      const saved = await api<MonitorTarget>(path, { method: initial ? "PUT" : "POST", body: payload });
      if (initial || kind !== "agent") return onSaved();
      // The host exists now. If this fails, its page offers the command again.
      await newAgentCommand(saved.id, containers && canManageContainers(agentUrl, !!hostId)).then(setCommand, onSaved);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save the host");
    } finally {
      setSaving(false);
    }
  }

  if (command)
    return (
      <Dialog key="command" title={`Install the agent · ${name.trim()}`} onDismiss={onSaved}>
        <AgentCommand command={command} />
        <div className="flex justify-end pt-4">
          <Button type="button" onClick={onSaved}>
            Done
          </Button>
        </div>
      </Dialog>
    );

  return (
    <Dialog title={initial ? `Edit host · ${initial.name}` : "Monitor a host"} onDismiss={onDismiss}>
      <form onSubmit={submit} className="space-y-4">
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="mt-name">Name</Label>
            <Input
              id="mt-name"
              data-initial-focus
              required
              placeholder="e.g. synology-nas or web-01"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="mt-kind">How to monitor it</Label>
            <select
              id="mt-kind"
              className={selectCls}
              value={kind}
              onChange={(e) => setKind(e.target.value as MonitorKind)}
            >
              {(!initial || kind === "agent") && <option value="agent">Agent (Linux)</option>}
              {(!initial || initial.kind !== "agent") && (
                <>
                  <option value="snmp">SNMP (NAS, router, switch)</option>
                  <option value="node_exporter">Prometheus node_exporter</option>
                </>
              )}
            </select>
          </div>
        </div>

        {kind === "agent" && <AgentAddressField value={agentUrl} onChange={setAgentUrl} />}

        {kind === "agent" && (
          <div className="space-y-1">
            <Label htmlFor="mt-host">Host in the inventory (optional)</Label>
            <select
              id="mt-host"
              className={selectCls}
              value={hostId}
              onChange={(e) => setHostId(e.target.value)}
            >
              <option value="">None</option>
              {hosts.map((h) => (
                <option key={h.id} value={h.id}>
                  {h.name} ({h.address})
                </option>
              ))}
            </select>
          </div>
        )}

        {kind === "snmp" && (
          <>
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="space-y-1 sm:col-span-2">
                <Label htmlFor="mt-addr">Device address</Label>
                <Input
                  id="mt-addr"
                  required
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  placeholder="192.168.1.50 or nas.lan"
                  value={address}
                  onChange={(e) => setAddress(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="mt-port">UDP port</Label>
                <Input id="mt-port" inputMode="numeric" value={port} onChange={(e) => setPort(e.target.value)} />
              </div>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1">
                <Label htmlFor="mt-ver">SNMP version</Label>
                <select
                  id="mt-ver"
                  className={selectCls}
                  value={snmpVersion}
                  onChange={(e) => setSnmpVersion(e.target.value)}
                >
                  <option value="2c">SNMPv2c (recommended)</option>
                  <option value="1">SNMPv1</option>
                </select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="mt-comm">Community string (encrypted)</Label>
                <Input
                  id="mt-comm"
                  type="password"
                  required={!initial}
                  placeholder={initial?.secret_set ? "Leave blank to keep stored" : "e.g. public"}
                  value={secret}
                  onChange={(e) => setSecret(e.target.value)}
                />
              </div>
            </div>
          </>
        )}

        {kind === "node_exporter" && (
          <>
            <div className="space-y-1">
              <Label htmlFor="mt-url">Metrics URL</Label>
              <Input
                id="mt-url"
                type="url"
                required
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="http://10.0.0.10:9100/metrics"
                value={promUrl}
                onChange={(e) => setPromUrl(e.target.value)}
              />
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1">
                <Label htmlFor="mt-auser">Basic auth user (optional)</Label>
                <Input
                  id="mt-auser"
                  autoCorrect="off"
                  autoCapitalize="none"
                  value={authUser}
                  onChange={(e) => setAuthUser(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="mt-asec">Password or Bearer token (optional)</Label>
                <Input
                  id="mt-asec"
                  type="password"
                  placeholder={initial?.secret_set ? "Leave blank to keep stored" : "Optional secret"}
                  value={secret}
                  onChange={(e) => setSecret(e.target.value)}
                />
              </div>
            </div>
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={insecureTls} onChange={(e) => setInsecureTls(e.target.checked)} />
              Skip TLS certificate verification (self-signed HTTPS)
            </label>
          </>
        )}

        <div className="grid gap-3 sm:grid-cols-2">
          {kind !== "agent" && (
            <div className="space-y-1">
              <Label htmlFor="mt-disk">Disk shown in the list (optional)</Label>
              <Input
                id="mt-disk"
                autoCorrect="off"
                autoCapitalize="none"
                placeholder="Default: / (or e.g. /volume1)"
                value={diskMount}
                onChange={(e) => setDiskMount(e.target.value)}
              />
            </div>
          )}
          <div className="space-y-1">
            <Label htmlFor="mt-int">{kind === "agent" ? "Report every (seconds)" : "Poll every (seconds)"}</Label>
            <Input
              id="mt-int"
              inputMode="numeric"
              value={intervalSec}
              onChange={(e) => setIntervalSec(e.target.value)}
            />
          </div>
        </div>

        {kind === "agent" && <AgentModulesField value={modules} onChange={setModules} />}
        {kind === "agent" && !initial && (
          <AgentContainersField value={containers} onChange={setContainers} url={agentUrl} linked={!!hostId} />
        )}

        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          Enabled
        </label>

        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" variant="outline" onClick={onDismiss}>
            Cancel
          </Button>
          <Button type="submit" disabled={saving}>
            {saving ? "Saving…" : initial ? "Save changes" : kind === "agent" ? "Next: install command" : "Add host"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

// --- Service Check Dialog (HTTP / TCP) ---

export function CheckDialog({
  initial,
  targets,
  onSaved,
  onDismiss,
}: {
  initial: ServiceCheck | null;
  targets: MonitorTarget[];
  onSaved: () => void;
  onDismiss: () => void;
}) {
  const cfg = initial?.config ?? {};
  const [name, setName] = useState(initial?.name ?? "");
  const [kind, setKind] = useState<CheckKind>(initial?.kind ?? "http");
  const [enabled, setEnabled] = useState(initial ? initial.enabled : true);
  const [targetId, setTargetId] = useState(initial?.target_id ? String(initial.target_id) : "");
  const [intervalSec, setIntervalSec] = useState(String(initial?.interval_sec ?? 60));

  const [url, setUrl] = useState(String(cfg.url ?? "https://"));
  const [method, setMethod] = useState(String(cfg.method ?? "GET"));
  const [expectStatus, setExpectStatus] = useState(String(cfg.expect_status ?? 200));
  const [contains, setContains] = useState(String(cfg.contains ?? ""));
  const [insecureTls, setInsecureTls] = useState(Boolean(cfg.insecure_tls));
  const [tcpAddr, setTcpAddr] = useState(String(cfg.address ?? ""));
  const [tcpPort, setTcpPort] = useState(String(cfg.port ?? 443));

  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      let config: Record<string, unknown> = {};
      if (kind === "http") {
        config = {
          url: url.trim(),
          method,
          expect_status: Number(expectStatus) || 200,
          contains: contains || undefined,
          insecure_tls: insecureTls,
        };
      } else {
        config = { address: tcpAddr.trim(), port: Number(tcpPort) || 80 };
      }
      const payload = {
        name: name.trim(),
        kind,
        enabled,
        host_id: initial?.host_id ?? null,
        target_id: targetId ? Number(targetId) : null,
        interval_sec: Number(intervalSec) || 60,
        config,
      };
      const path = initial ? `/monitoring/checks/${initial.id}` : "/monitoring/checks";
      await api(path, { method: initial ? "PUT" : "POST", body: payload });
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save service check");
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog title={initial ? `Edit check · ${initial.name}` : "Add service check"} onDismiss={onDismiss}>
      <form onSubmit={submit} className="space-y-4">
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="sc-name">Check name</Label>
            <Input
              id="sc-name"
              data-initial-focus
              required
              placeholder="e.g. API health or PostgreSQL port"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="sc-kind">Check type</Label>
            <select
              id="sc-kind"
              className={selectCls}
              value={kind}
              onChange={(e) => setKind(e.target.value as CheckKind)}
            >
              <option value="http">HTTP / HTTPS endpoint</option>
              <option value="tcp">TCP port</option>
            </select>
          </div>
        </div>

        {kind === "http" && (
          <>
            <div className="space-y-1">
              <Label htmlFor="sc-url">URL</Label>
              <Input
                id="sc-url"
                type="url"
                required
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                value={url}
                onChange={(e) => setUrl(e.target.value)}
              />
            </div>
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="space-y-1">
                <Label htmlFor="sc-method">Method</Label>
                <select id="sc-method" className={selectCls} value={method} onChange={(e) => setMethod(e.target.value)}>
                  <option value="GET">GET</option>
                  <option value="HEAD">HEAD</option>
                </select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="sc-status">Expected HTTP status</Label>
                <Input
                  id="sc-status"
                  inputMode="numeric"
                  value={expectStatus}
                  onChange={(e) => setExpectStatus(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="sc-contains">Body contains (optional)</Label>
                <Input id="sc-contains" value={contains} onChange={(e) => setContains(e.target.value)} />
              </div>
            </div>
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={insecureTls} onChange={(e) => setInsecureTls(e.target.checked)} />
              Skip TLS certificate verification
            </label>
          </>
        )}

        {kind === "tcp" && (
          <div className="grid gap-3 sm:grid-cols-3">
            <div className="space-y-1 sm:col-span-2">
              <Label htmlFor="sc-tcp-addr">Host / IP</Label>
              <Input
                id="sc-tcp-addr"
                required
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="10.0.0.5"
                value={tcpAddr}
                onChange={(e) => setTcpAddr(e.target.value)}
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="sc-tcp-port">TCP port</Label>
              <Input
                id="sc-tcp-port"
                inputMode="numeric"
                required
                value={tcpPort}
                onChange={(e) => setTcpPort(e.target.value)}
              />
            </div>
          </div>
        )}

        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="sc-target">Monitored host (optional)</Label>
            <select id="sc-target" className={selectCls} value={targetId} onChange={(e) => setTargetId(e.target.value)}>
              <option value="">None</option>
              {targets.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.name}
                </option>
              ))}
            </select>
          </div>
          <div className="space-y-1">
            <Label htmlFor="sc-int">Check interval (seconds)</Label>
            <Input
              id="sc-int"
              inputMode="numeric"
              value={intervalSec}
              onChange={(e) => setIntervalSec(e.target.value)}
            />
          </div>
        </div>

        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          Enabled
        </label>

        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" variant="outline" onClick={onDismiss}>
            Cancel
          </Button>
          <Button type="submit" disabled={saving}>
            {saving ? "Saving…" : initial ? "Save changes" : "Add check"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

// --- Alert Rule Dialog ---

export function RuleDialog({
  initial,
  targets,
  checks,
  channels,
  onSaved,
  onDismiss,
}: {
  initial: AlertRule | null;
  targets: MonitorTarget[];
  checks: ServiceCheck[];
  channels: AlertChannel[];
  onSaved: () => void;
  onDismiss: () => void;
}) {
  const [name, setName] = useState(initial?.name ?? "");
  const [metric, setMetric] = useState<AlertMetric>(initial?.metric ?? "disk_pct");
  const [operator, setOperator] = useState<AlertRule["operator"]>(initial?.operator ?? "gte");
  const [threshold, setThreshold] = useState(String(initial?.threshold ?? 85));
  const [targetId, setTargetId] = useState(initial?.target_id ? String(initial.target_id) : "");
  const [checkId, setCheckId] = useState(initial?.check_id ? String(initial.check_id) : "");
  const [severity, setSeverity] = useState<AlertSeverity>(initial?.severity ?? "warning");
  const [consecutive, setConsecutive] = useState(String(initial?.consecutive ?? 1));
  const [cooldownSec, setCooldownSec] = useState(String(initial?.cooldown_sec ?? 300));
  const [channelIds, setChannelIds] = useState<number[]>(initial?.channel_ids ?? []);
  const [enabled, setEnabled] = useState(initial ? initial.enabled : true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const isService = metric === "service_down";
  const isBinary = metric === "target_down" || metric === "service_down";

  function toggleChannel(id: number) {
    setChannelIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      const payload = {
        name: name.trim(),
        enabled,
        target_id: !isService && targetId ? Number(targetId) : null,
        check_id: isService && checkId ? Number(checkId) : null,
        metric,
        operator: isBinary ? "gte" : operator,
        threshold: isBinary ? 1 : Number(threshold) || 0,
        consecutive: Number(consecutive) || 1,
        cooldown_sec: Number(cooldownSec) || 0,
        severity,
        channel_ids: channelIds,
      };
      const path = initial ? `/monitoring/rules/${initial.id}` : "/monitoring/rules";
      await api(path, { method: initial ? "PUT" : "POST", body: payload });
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save alert rule");
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog title={initial ? `Edit rule · ${initial.name}` : "Add alert rule"} onDismiss={onDismiss}>
      <form onSubmit={submit} className="space-y-4">
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="ar-name">Rule name</Label>
            <Input
              id="ar-name"
              data-initial-focus
              required
              placeholder="e.g. NAS disk > 85%"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="ar-metric">Metric / condition</Label>
            <select
              id="ar-metric"
              className={selectCls}
              value={metric}
              onChange={(e) => setMetric(e.target.value as AlertMetric)}
            >
              <option value="cpu_pct">CPU usage (%)</option>
              <option value="mem_pct">Memory usage (%)</option>
              <option value="disk_pct">Disk usage (%)</option>
              <option value="load1">Load average (1m)</option>
              <option value="net_rx_bps">Network RX (bytes/sec)</option>
              <option value="net_tx_bps">Network TX (bytes/sec)</option>
              <option value="target_down">Host unreachable</option>
              <option value="service_down">Service check down</option>
            </select>
          </div>
        </div>

        {!isService ? (
          <div className="space-y-1">
            <Label htmlFor="ar-target">Hosts</Label>
            <select id="ar-target" className={selectCls} value={targetId} onChange={(e) => setTargetId(e.target.value)}>
              <option value="">All monitored hosts</option>
              {targets.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.name}
                </option>
              ))}
            </select>
          </div>
        ) : (
          <div className="space-y-1">
            <Label htmlFor="ar-check">Service check scope</Label>
            <select id="ar-check" className={selectCls} value={checkId} onChange={(e) => setCheckId(e.target.value)}>
              <option value="">All service checks</option>
              {checks.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name} ({c.kind})
                </option>
              ))}
            </select>
          </div>
        )}

        {!isBinary && (
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <Label htmlFor="ar-op">Condition</Label>
              <select
                id="ar-op"
                className={selectCls}
                value={operator}
                onChange={(e) => setOperator(e.target.value as AlertRule["operator"])}
              >
                <option value="gt">&gt; greater than</option>
                <option value="gte">&gt;= greater or equal</option>
                <option value="lt">&lt; less than</option>
                <option value="lte">&lt;= less or equal</option>
                <option value="eq">= equal</option>
              </select>
            </div>
            <div className="space-y-1">
              <Label htmlFor="ar-thr">Threshold</Label>
              <Input
                id="ar-thr"
                inputMode="decimal"
                required
                value={threshold}
                onChange={(e) => setThreshold(e.target.value)}
              />
            </div>
          </div>
        )}

        <div className="grid gap-3 sm:grid-cols-3">
          <div className="space-y-1">
            <Label htmlFor="ar-sev">Severity</Label>
            <select
              id="ar-sev"
              className={selectCls}
              value={severity}
              onChange={(e) => setSeverity(e.target.value as AlertSeverity)}
            >
              <option value="info">Info</option>
              <option value="warning">Warning</option>
              <option value="critical">Critical</option>
            </select>
          </div>
          <div className="space-y-1">
            <Label htmlFor="ar-consec">Consecutive polls</Label>
            <Input
              id="ar-consec"
              inputMode="numeric"
              value={consecutive}
              onChange={(e) => setConsecutive(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="ar-cool">Cooldown (sec)</Label>
            <Input
              id="ar-cool"
              inputMode="numeric"
              value={cooldownSec}
              onChange={(e) => setCooldownSec(e.target.value)}
            />
          </div>
        </div>

        {channels.length > 0 && (
          <fieldset className="space-y-2 rounded-lg border p-3">
            <legend className="px-1 text-xs font-medium text-muted-foreground">
              Notification channels (leave all unchecked to notify every enabled channel)
            </legend>
            <div className="flex flex-wrap gap-3">
              {channels.map((ch) => (
                <label key={ch.id} className="flex items-center gap-1.5 text-sm">
                  <input
                    type="checkbox"
                    checked={channelIds.includes(ch.id)}
                    onChange={() => toggleChannel(ch.id)}
                  />
                  {ch.name} <span className="text-xs text-muted-foreground">({ch.kind})</span>
                </label>
              ))}
            </div>
          </fieldset>
        )}

        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          Enabled
        </label>

        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" variant="outline" onClick={onDismiss}>
            Cancel
          </Button>
          <Button type="submit" disabled={saving}>
            {saving ? "Saving…" : initial ? "Save changes" : "Add rule"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

export { ChannelDialog } from "@/components/monitoring-channel-dialog";
