"use client";

import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, type MonitorTarget } from "@/lib/api";
import { copyText } from "@/lib/utils";

/** A new token and the command that installs the agent with it. The previous token stops working. */
export const newAgentCommand = (targetId: number, containers: boolean) =>
  api<{ command: string }>(`/monitoring/targets/${targetId}/agent${containers ? "?containers=1" : ""}`, { method: "POST" }).then((r) => r.command);

/** What the agent can report besides CPU, memory, disks and network. The ids are those of internal/agentapi. */
const MODULES: [string, string, string][] = [
  ["systemd", "Systemd services", ""],
  ["ports", "Listening TCP ports", ""],
  ["docker", "Docker containers", "Reads the list of containers from the Docker socket."],
  ["raid", "RAID and ZFS", ""],
  ["smart", "Disk health and temperature", "Needs smartmontools on the host."],
];

export const agentModules = (target?: MonitorTarget | null) =>
  (target?.config.modules as string[] | undefined) ?? MODULES.map(([id]) => id);

export function AgentModulesField({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  return (
    <fieldset className="space-y-2">
      <legend className="mb-2 text-sm font-medium">What to report</legend>
      {MODULES.map(([id, label, help]) => (
        <label key={id} className="flex items-start gap-2 text-sm">
          <input
            type="checkbox"
            className="mt-0.5"
            checked={value.includes(id)}
            onChange={(e) => onChange(MODULES.map(([m]) => m).filter((m) => (m === id ? e.target.checked : value.includes(m))))}
          />
          <span>
            {label}
            {help && <span className="block text-xs leading-5 text-muted-foreground">{help}</span>}
          </span>
        </label>
      ))}
      <p className="text-xs leading-5 text-muted-foreground">
        CPU, memory, disks and network are always included. The agent takes changes with its next report, with no restart.
      </p>
    </fieldset>
  );
}

/** The agents that can move to the version that comes with this OpsGate, among the given hosts. */
export function AgentUpdates({ targets, isAdmin, onChanged }: { targets: MonitorTarget[]; isAdmin: boolean; onChanged: () => void }) {
  const [release, setRelease] = useState<{ version: string; signed: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    api<{ version: string; signed: boolean }>("/monitoring/agent").then(setRelease, () => {}); // no news of it is no harm
  }, []);

  const version = (t: MonitorTarget) => Number(t.last_snapshot?.agent_version) || 0;
  const old = targets.filter((t) => t.kind === "agent" && version(t) > 0 && version(t) < Number(release?.version));
  if (!release || old.length === 0) return null;
  const updating = old.filter((t) => t.agent_update);
  // Version 3 is the first that can replace itself.
  const ready = release.signed ? old.filter((t) => !t.agent_update && version(t) >= 3) : [];
  const manual = old.length - updating.length - ready.length;
  const failed = ready.filter((t) => t.agent_update_error);
  const agents = (n: number) => `${n} ${n === 1 ? "agent" : "agents"}`;

  return (
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-card px-4 py-3 text-sm">
      <div className="min-w-0 space-y-1">
        {ready.length > 0 && <p>{agents(ready.length)} can be updated to version {release.version}.</p>}
        {updating.length > 0 && <p role="status">{agents(updating.length)} updating: it happens after the next report.</p>}
        {manual > 0 && (
          <p>
            {agents(manual)} with an older version: run a new install command on {manual === 1 ? "the host" : "those hosts"} to
            update.
          </p>
        )}
        {failed.map((t) => (
          <p key={t.id} className="break-words text-destructive">
            {t.name}: the last update did not work and the old version is still running ({t.agent_update_error}).
          </p>
        ))}
        {error && <p role="alert" className="text-destructive">{error}</p>}
      </div>
      {isAdmin && ready.length > 0 && (
        <Button
          type="button"
          size="sm"
          disabled={busy}
          onClick={async () => {
            setBusy(true);
            setError("");
            try {
              await api("/monitoring/agent/update", { method: "POST", body: { target_ids: ready.map((t) => t.id) } });
              onChanged();
            } catch (err) {
              setError(err instanceof Error ? err.message : "Could not ask for the update");
            } finally {
              setBusy(false);
            }
          }}
        >
          Update {agents(ready.length)}
        </Button>
      )}
    </div>
  );
}

// The same rule as ContainersURL in internal/agentapi: https, or http to this machine or to a private IP address.
const safeAddress = (url: string) =>
  /^(https:\/\/|http:\/\/(localhost|\[::1\]|\[(f[cd]|fe[89ab])[0-9a-f:]+\])([:/]|$))/i.test(url.trim()) ||
  /^http:\/\/(127\.\d+|10\.\d+|192\.168|169\.254|172\.(1[6-9]|2\d|3[01])|100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7]))\.\d+\.\d+([:/]|$)/i.test(url.trim());

export const canManageContainers = (url: string, linked: boolean) => linked && safeAddress(url);

/** Allowed on the host by the install command; it needs a host of the inventory and an address nobody can listen to. */
export function AgentContainersField({
  value,
  onChange,
  url,
  linked,
}: {
  value: boolean;
  onChange: (v: boolean) => void;
  url: string;
  linked: boolean;
}) {
  const missing = !linked ? "Choose its host in the inventory first." : !safeAddress(url) ? "Needs an https address of OpsGate, or its private IP address (local network or VPN)." : "";
  return (
    <label className="flex items-start gap-2 text-sm">
      <input
        type="checkbox"
        className="mt-0.5"
        checked={value && !missing}
        disabled={!!missing}
        onChange={(e) => onChange(e.target.checked)}
      />
      <span>
        Manage Docker containers through the agent
        <span className="block text-xs leading-5 text-muted-foreground">
          {missing ||
            "List, logs, start, stop, restart, kill and shell without SSH. Roles, approvals and audit stay the same. To take it back, install again without this."}
          {!missing && /^http:/i.test(url.trim()) && " Over http the orders are not encrypted: use it only inside a VPN or a trusted network."}
        </span>
      </span>
    </label>
  );
}

export function AgentAddressField({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  return (
    <div className="space-y-1">
      <Label htmlFor="mt-agent-url">OpsGate address, as seen from the host</Label>
      <Input
        id="mt-agent-url"
        type="url"
        required
        autoCorrect="off"
        autoCapitalize="none"
        spellCheck={false}
        placeholder="https://opsgate.example.com"
        aria-describedby="mt-agent-url-help"
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
      <p id="mt-agent-url-help" className="text-xs leading-5 text-muted-foreground">
        A local address for hosts on the same network, the public HTTPS one for hosts elsewhere. The agent calls OpsGate:
        no port to open on the host.
      </p>
      {/^http:/i.test(value.trim()) && (
        <p className="text-xs leading-5 text-amber-300">
          Over http the token and the data travel in clear. Use it on a trusted network only.
        </p>
      )}
      {/\/\/(localhost|127\.|\[::1\])/i.test(value) && (
        <p className="text-xs leading-5 text-amber-300">
          This address works only on the machine that runs OpsGate. Enter the one that the host can reach.
        </p>
      )}
    </div>
  );
}

export function AgentCommand({ command }: { command: string }) {
  const [copied, setCopied] = useState(false);
  const [failed, setFailed] = useState(false);
  return (
    <div className="space-y-3">
      <p className="text-sm">Run this on the host to monitor. It needs systemd, curl and sudo.</p>
      <pre
        tabIndex={0}
        aria-label="Install command"
        className="rounded-md border bg-sidebar p-3 font-mono text-xs leading-5 break-all whitespace-pre-wrap"
      >
        {command}
      </pre>
      <Button
        type="button"
        variant="outline"
        onClick={() => copyText(command).then((done) => (setCopied(done), setFailed(!done)))}
      >
        {copied ? <Check /> : <Copy />} {copied ? "Copied" : "Copy command"}
      </Button>
      {failed && (
        <p role="alert" className="text-sm text-destructive">
          The browser did not allow the copy: select the command and copy it by hand.
        </p>
      )}
      <p className="text-xs leading-5 text-muted-foreground">
        The command holds the token of this host and is not shown again. The first report arrives as soon as it is
        installed. To remove the agent, run the same command with <code>uninstall</code> in place of the address and token.
      </p>
    </div>
  );
}

export function AgentCommandDialog({ target, onDismiss }: { target: MonitorTarget; onDismiss: () => void }) {
  const [command, setCommand] = useState("");
  const moved = !target.config.url; // it was monitored over SSH: nobody has said yet how it reaches OpsGate
  const [url, setUrl] = useState(moved ? window.location.origin : "");
  const [containers, setContainers] = useState(false);
  const address = moved ? url : String(target.config.url);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return (
    <Dialog title={`Install the agent · ${target.name}`} onDismiss={onDismiss}>
      {command ? (
        <AgentCommand command={command} />
      ) : (
        <form
          className="space-y-4"
          onSubmit={async (e) => {
            e.preventDefault();
            setBusy(true);
            setError("");
            try {
              if (moved)
                await api(`/monitoring/targets/${target.id}`, {
                  method: "PUT",
                  body: {
                    name: target.name,
                    kind: "agent",
                    enabled: target.enabled,
                    host_id: target.host_id,
                    interval_sec: target.interval_sec,
                    config: { ...target.config, url: url.trim().replace(/\/+$/, "") },
                  },
                });
              setCommand(await newAgentCommand(target.id, containers && canManageContainers(address, !!target.host_id)));
            } catch (err) {
              setError(err instanceof Error ? err.message : "Could not create the command");
            } finally {
              setBusy(false);
            }
          }}
        >
          {moved && <AgentAddressField value={url} onChange={setUrl} />}
          <AgentContainersField value={containers} onChange={setContainers} url={address} linked={!!target.host_id} />
          <p className="text-sm leading-6">
            A new command comes with a new token.
            {target.last_collected_at && " The agent already installed stops being accepted until you run it on the host."}
          </p>
          {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
          <Button type="submit" disabled={busy}>
            Create the command
          </Button>
        </form>
      )}
    </Dialog>
  );
}
