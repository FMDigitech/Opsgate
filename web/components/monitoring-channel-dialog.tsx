"use client";

import { useState } from "react";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, type AlertChannel, type ChannelKind } from "@/lib/api";

const selectCls =
  "h-9 w-full rounded-md border border-input bg-background px-3 text-sm focus:outline-none focus:ring-2 focus:ring-ring";

const EVENT_OPTIONS = [
  { id: "alert", label: "Monitoring alerts" },
  { id: "backup_failed", label: "Backup / verify failures" },
  { id: "approval_pending", label: "Pending approvals" },
] as const;

export function ChannelDialog({
  initial,
  onSaved,
  onDismiss,
}: {
  initial: AlertChannel | null;
  onSaved: () => void;
  onDismiss: () => void;
}) {
  const cfg = initial?.config ?? {};
  const [name, setName] = useState(initial?.name ?? "");
  const [kind, setKind] = useState<ChannelKind>(initial?.kind ?? "webhook");
  const [enabled, setEnabled] = useState(initial ? initial.enabled : true);
  const [events, setEvents] = useState<string[]>(
    initial?.events && initial.events.length > 0 ? initial.events : ["alert", "backup_failed", "approval_pending"],
  );
  const [urlVal, setUrlVal] = useState(String(cfg.url ?? "https://"));
  const [chatId, setChatId] = useState(String(cfg.chat_id ?? ""));
  const [roleId, setRoleId] = useState(String(cfg.role_id ?? ""));
  const [priority, setPriority] = useState(String(cfg.priority ?? ""));
  const [smtpHost, setSmtpHost] = useState(String(cfg.host ?? ""));
  const [smtpPort, setSmtpPort] = useState(String(cfg.port ?? 587));
  const [smtpUser, setSmtpUser] = useState(String(cfg.username ?? ""));
  const [fromAddr, setFromAddr] = useState(String(cfg.from ?? ""));
  const [toAddrs, setToAddrs] = useState(Array.isArray(cfg.to) ? (cfg.to as string[]).join(", ") : "");
  const [tlsMode, setTlsMode] = useState(String(cfg.tls_mode ?? "starttls"));
  const [secret, setSecret] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  function toggleEvent(id: string) {
    setEvents((cur) => (cur.includes(id) ? cur.filter((x) => x !== id) : [...cur, id]));
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      let config: Record<string, unknown> = {};
      switch (kind) {
        case "webhook":
        case "slack":
          config = { url: urlVal.trim() };
          break;
        case "discord":
          config = { url: urlVal.trim(), role_id: roleId.trim() };
          break;
        case "telegram":
          config = { chat_id: chatId.trim() };
          break;
        case "ntfy":
          config = { url: urlVal.trim(), ...(priority ? { priority } : {}) };
          break;
        case "email":
          config = {
            host: smtpHost.trim(),
            port: Number(smtpPort) || 587,
            username: smtpUser.trim() || undefined,
            from: fromAddr.trim(),
            to: toAddrs
              .split(",")
              .map((s) => s.trim())
              .filter(Boolean),
            tls_mode: tlsMode,
          };
          break;
      }
      const payload = {
        name: name.trim(),
        kind,
        enabled,
        events: events.length > 0 ? events : ["alert"],
        config,
        secret,
      };
      const path = initial ? `/monitoring/channels/${initial.id}` : "/monitoring/channels";
      await api(path, { method: initial ? "PUT" : "POST", body: payload });
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save channel");
    } finally {
      setSaving(false);
    }
  }

  const urlLabel =
    kind === "slack"
      ? "Slack incoming webhook URL"
      : kind === "discord"
        ? "Discord webhook URL"
        : kind === "ntfy"
          ? "ntfy topic URL"
          : "Webhook URL";

  const urlPlaceholder =
    kind === "slack"
      ? "https://hooks.slack.com/services/…"
      : kind === "discord"
        ? "https://discord.com/api/webhooks/…"
        : kind === "ntfy"
          ? "https://ntfy.sh/opsgate-alerts"
          : "https://example.com/webhook";

  return (
    <Dialog title={initial ? `Edit channel · ${initial.name}` : "Add notification channel"} onDismiss={onDismiss}>
      <form onSubmit={submit} className="space-y-4">
        {error && (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="ch-name">Channel name</Label>
            <Input
              id="ch-name"
              data-initial-focus
              required
              placeholder="e.g. Ops Slack, Discord Alerts"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="ch-kind">Type</Label>
            <select
              id="ch-kind"
              className={selectCls}
              value={kind}
              onChange={(e) => setKind(e.target.value as ChannelKind)}
            >
              <option value="webhook">Webhook (HTTP POST JSON)</option>
              <option value="slack">Slack (Incoming Webhook)</option>
              <option value="discord">Discord (Webhook)</option>
              <option value="telegram">Telegram (Bot API)</option>
              <option value="ntfy">ntfy (Push topic)</option>
              <option value="email">Email (SMTP)</option>
            </select>
          </div>
        </div>

        {(kind === "webhook" || kind === "slack" || kind === "discord" || kind === "ntfy") && (
          <>
            <div className="space-y-1">
              <Label htmlFor="ch-url">{urlLabel}</Label>
              <Input
                id="ch-url"
                type="url"
                required
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder={urlPlaceholder}
                value={urlVal}
                onChange={(e) => setUrlVal(e.target.value)}
              />
            </div>
            {kind === "discord" && (
              <div className="space-y-1">
                <Label htmlFor="ch-role">Role to tag when critical (optional)</Label>
                <Input
                  id="ch-role"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  placeholder="Role ID, e.g. 123456789012345678"
                  aria-describedby="ch-role-help"
                  value={roleId}
                  onChange={(e) => setRoleId(e.target.value)}
                />
                <p id="ch-role-help" className="text-xs text-muted-foreground">
                  In Discord turn on Developer Mode (Settings → Advanced), then Server Settings → Roles → right-click the role → Copy Role ID. Warnings
                  and recoveries tag nobody; the Test button does.
                </p>
              </div>
            )}
            {kind === "ntfy" && (
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <Label htmlFor="ch-prio">Default priority</Label>
                  <select
                    id="ch-prio"
                    className={selectCls}
                    value={priority}
                    onChange={(e) => setPriority(e.target.value)}
                  >
                    <option value="">Auto (high on critical/failures)</option>
                    <option value="min">min</option>
                    <option value="low">low</option>
                    <option value="default">default</option>
                    <option value="high">high</option>
                    <option value="urgent">urgent</option>
                  </select>
                </div>
                <div className="space-y-1">
                  <Label htmlFor="ch-ntfy-tok">Access token (optional)</Label>
                  <Input
                    id="ch-ntfy-tok"
                    type="password"
                    placeholder={initial?.secret_set ? "Leave blank to keep stored" : "Optional Bearer token"}
                    value={secret}
                    onChange={(e) => setSecret(e.target.value)}
                  />
                </div>
              </div>
            )}
            {kind === "webhook" && (
              <div className="space-y-1">
                <Label htmlFor="ch-wsec">Signing secret (optional, HMAC-SHA256)</Label>
                <Input
                  id="ch-wsec"
                  type="password"
                  placeholder={initial?.secret_set ? "Leave blank to keep stored" : "Optional X-OpsGate-Signature secret"}
                  value={secret}
                  onChange={(e) => setSecret(e.target.value)}
                />
              </div>
            )}
          </>
        )}

        {kind === "telegram" && (
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <Label htmlFor="ch-tg-chat">Chat ID</Label>
              <Input
                id="ch-tg-chat"
                required
                autoCorrect="off"
                autoCapitalize="none"
                placeholder="-1001234567890"
                value={chatId}
                onChange={(e) => setChatId(e.target.value)}
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="ch-tg-tok">Bot token</Label>
              <Input
                id="ch-tg-tok"
                type="password"
                required={!initial?.secret_set}
                placeholder={initial?.secret_set ? "Leave blank to keep stored" : "123456:ABC-DEF…"}
                value={secret}
                onChange={(e) => setSecret(e.target.value)}
              />
            </div>
          </div>
        )}

        {kind === "email" && (
          <>
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="space-y-1 sm:col-span-2">
                <Label htmlFor="ch-shost">SMTP host</Label>
                <Input
                  id="ch-shost"
                  required
                  autoCorrect="off"
                  autoCapitalize="none"
                  placeholder="smtp.example.com"
                  value={smtpHost}
                  onChange={(e) => setSmtpHost(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="ch-sport">Port</Label>
                <Input
                  id="ch-sport"
                  inputMode="numeric"
                  value={smtpPort}
                  onChange={(e) => setSmtpPort(e.target.value)}
                />
              </div>
            </div>
            <div className="grid gap-3 sm:grid-cols-3">
              <div className="space-y-1">
                <Label htmlFor="ch-tls">TLS mode</Label>
                <select id="ch-tls" className={selectCls} value={tlsMode} onChange={(e) => setTlsMode(e.target.value)}>
                  <option value="starttls">STARTTLS (587)</option>
                  <option value="tls">Implicit TLS (465)</option>
                  <option value="none">None (local relay)</option>
                </select>
              </div>
              <div className="space-y-1">
                <Label htmlFor="ch-suser">SMTP username</Label>
                <Input
                  id="ch-suser"
                  autoCorrect="off"
                  autoCapitalize="none"
                  value={smtpUser}
                  onChange={(e) => setSmtpUser(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="ch-spass">SMTP password</Label>
                <Input
                  id="ch-spass"
                  type="password"
                  placeholder={initial?.secret_set ? "Leave blank to keep" : "Encrypted at rest"}
                  value={secret}
                  onChange={(e) => setSecret(e.target.value)}
                />
              </div>
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="space-y-1">
                <Label htmlFor="ch-from">From address</Label>
                <Input
                  id="ch-from"
                  type="email"
                  required
                  autoCorrect="off"
                  autoCapitalize="none"
                  placeholder="opsgate@example.com"
                  value={fromAddr}
                  onChange={(e) => setFromAddr(e.target.value)}
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="ch-to">Recipients (comma-separated)</Label>
                <Input
                  id="ch-to"
                  required
                  autoCorrect="off"
                  autoCapitalize="none"
                  placeholder="ops@example.com, admin@example.com"
                  value={toAddrs}
                  onChange={(e) => setToAddrs(e.target.value)}
                />
              </div>
            </div>
          </>
        )}

        <fieldset className="space-y-1.5 rounded-md border p-3">
          <legend className="px-1 text-xs font-medium text-muted-foreground">Notify on</legend>
          <div className="flex flex-wrap gap-4">
            {EVENT_OPTIONS.map((ev) => (
              <label key={ev.id} className="flex items-center gap-2 text-sm">
                <input type="checkbox" checked={events.includes(ev.id)} onChange={() => toggleEvent(ev.id)} />
                {ev.label}
              </label>
            ))}
          </div>
        </fieldset>

        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          Enabled
        </label>

        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" variant="outline" onClick={onDismiss}>
            Cancel
          </Button>
          <Button type="submit" disabled={saving}>
            {saving ? "Saving…" : initial ? "Save changes" : "Add channel"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
