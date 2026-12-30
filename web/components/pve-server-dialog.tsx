"use client";

import { useState, type FormEvent } from "react";
import { ShieldCheck, Trash2 } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, type PveServer } from "@/lib/api";

// Root password (typed now, never stored) and the optional SSH user and port, as in the automatic connection.
function SshFields({ hint }: { hint: string }) {
  return (
    <>
      <div className="space-y-2">
        <Label htmlFor="pve-pass">Root password</Label>
        <Input
          data-initial-focus
          id="pve-pass"
          name="password"
          type="password"
          required
          autoComplete="off"
        />
        <p className="text-xs text-muted-foreground">{hint}</p>
      </div>
      <details className="text-sm">
        <summary className="cursor-pointer">SSH settings</summary>
        <div className="mt-2 grid grid-cols-[1fr_6rem] gap-3">
          <div className="space-y-2">
            <Label htmlFor="pve-sshuser">SSH user</Label>
            <Input id="pve-sshuser" name="ssh_user" defaultValue="root" />
          </div>
          <div className="space-y-2">
            <Label htmlFor="pve-sshport">Port</Label>
            <Input
              id="pve-sshport"
              name="ssh_port"
              type="number"
              min={1}
              max={65535}
              defaultValue={22}
            />
          </div>
        </div>
      </details>
    </>
  );
}

export function ServerDialog({
  server,
  close,
  saved,
}: {
  server?: PveServer;
  close: () => void;
  saved: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [removing, setRemoving] = useState(false);
  const [updating, setUpdating] = useState(false); // re-apply the operations role, with the root password typed now
  const [notice, setNotice] = useState("");
  const [manual, setManual] = useState(false); // new servers connect automatically over SSH unless the user prefers tokens
  const auto = !server && !manual;
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    setBusy(true);
    setError("");
    try {
      if (auto) {
        await api("/pve/servers/onboard", {
          method: "POST",
          body: {
            name: f.get("name"),
            address: f.get("address"),
            ssh_user: f.get("ssh_user"),
            ssh_port: Number(f.get("ssh_port")),
            password: f.get("password"),
          },
        });
      } else if (!server) {
        await api("/pve/servers", {
          method: "POST",
          body: {
            name: f.get("name"),
            url: f.get("url"),
            monitor_token: f.get("monitor_token"),
            operations_token: f.get("operations_token"),
            fingerprint: f.get("fingerprint"),
          },
        });
      } else if (updating) {
        await api("/pve/servers/" + server.id + "/permissions", {
          method: "POST",
          body: {
            password: f.get("password"),
            ssh_user: f.get("ssh_user"),
            ssh_port: Number(f.get("ssh_port")),
          },
        });
        setUpdating(false);
        setNotice(
          "Permissions updated. New VMs, clones and backups can be requested now.",
        );
        return; // stay open to show the result
      } else if (removing) {
        await api("/pve/servers/" + server.id, { method: "DELETE" });
      } else {
        await api("/pve/servers/" + server.id + "/operations-token", {
          method: "PUT",
          body: { token: f.get("operations_token") },
        });
      }
      saved();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Request failed");
    } finally {
      setBusy(false);
    }
  }
  return (
    <Dialog
      title={server ? server.name : "Add Proxmox server"}
      onDismiss={() => !busy && close()}
    >
      <form className="space-y-5" onSubmit={submit}>
        {auto && (
          <>
            <div className="space-y-2">
              <Label htmlFor="pve-name">Name</Label>
              <Input
                data-initial-focus
                id="pve-name"
                name="name"
                required
                maxLength={100}
                placeholder="pve-lab"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="pve-addr">Proxmox address</Label>
              <Input
                id="pve-addr"
                name="address"
                required
                placeholder="192.168.1.10"
              />
            </div>
            <SshFields hint="Used once over SSH to create a read-only user and a separate operations user with API tokens. OpsGate stores the tokens, encrypted, and forgets the password." />
          </>
        )}
        {!server && manual && (
          <>
            <div className="space-y-2">
              <Label htmlFor="pve-name">Name</Label>
              <Input
                data-initial-focus
                id="pve-name"
                name="name"
                required
                maxLength={100}
                placeholder="pve-lab"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="pve-url">Address</Label>
              <Input
                id="pve-url"
                name="url"
                required
                placeholder="192.168.1.10 or https://pve:8006"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="pve-mon">Monitoring token (read-only)</Label>
              <Input
                id="pve-mon"
                name="monitor_token"
                type="password"
                required
                autoComplete="off"
                placeholder="user@pve!tokenid=secret"
              />
              <p className="text-xs text-muted-foreground">
                Create it in Datacenter → Permissions → API Tokens with the
                PVEAuditor role. No password or agent needed.
              </p>
            </div>
          </>
        )}
        {updating && (
          <SshFields hint="Used once over SSH to give the operations user the rights for new VMs, clones and backups. The existing token keeps working and nothing else changes. OpsGate forgets the password." />
        )}
        {!auto && !updating && (
          <div className="space-y-2">
            <Label htmlFor="pve-ops">Operations token (optional)</Label>
            <Input
              data-initial-focus={server ? true : undefined}
              id="pve-ops"
              name="operations_token"
              type="password"
              autoComplete="off"
              placeholder={
                server?.can_operate
                  ? "Configured: enter a new one, or leave empty to remove"
                  : "user@pve!tokenid=secret"
              }
            />
            <p className="text-xs text-muted-foreground">
              A separate token used only for power actions, snapshots, backups,
              clones and new guests. Every action still waits for approval.
              Without it this server is read-only.
            </p>
          </div>
        )}
        {!server && manual && (
          <div className="space-y-2">
            <Label htmlFor="pve-fp">Certificate fingerprint (optional)</Label>
            <Input
              id="pve-fp"
              name="fingerprint"
              autoComplete="off"
              placeholder="AA:BB:CC:…"
              className="font-mono"
            />
            <p className="text-xs text-muted-foreground">
              If you leave it empty OpsGate pins the certificate it sees now and
              refuses any other later.
            </p>
          </div>
        )}
        {server && (
          <p className="break-all font-mono text-xs text-muted-foreground">
            {server.url} · SHA-256 {server.fingerprint}
          </p>
        )}
        {removing && (
          <p className="text-sm">
            Remove this connection from OpsGate? Proxmox is not changed.
          </p>
        )}
        {notice && <p className="text-sm text-success">{notice}</p>}
        {error && <p role="alert">{error}</p>}
        <div className="flex flex-wrap justify-end gap-2">
          {server && !removing && !updating && (
            <Button
              type="button"
              className="mr-auto"
              variant="ghost"
              disabled={busy}
              onClick={() => setRemoving(true)}
            >
              <Trash2 />
              Remove
            </Button>
          )}
          {server?.can_operate && !removing && !updating && (
            <Button
              type="button"
              variant="ghost"
              disabled={busy}
              onClick={() => {
                setUpdating(true);
                setNotice("");
              }}
            >
              <ShieldCheck />
              Update permissions
            </Button>
          )}
          {!server && (
            <Button
              type="button"
              className="mr-auto"
              variant="ghost"
              disabled={busy}
              onClick={() => setManual(!manual)}
            >
              {manual ? "Connect automatically" : "Enter API tokens instead"}
            </Button>
          )}
          <Button
            type="button"
            variant="outline"
            disabled={busy}
            onClick={close}
          >
            Cancel
          </Button>
          <Button
            type="submit"
            variant={removing ? "destructive" : "default"}
            disabled={busy}
          >
            {busy
              ? auto
                ? "Connecting…"
                : updating
                  ? "Updating…"
                  : "Saving…"
              : removing
                ? "Remove connection"
                : updating
                  ? "Update permissions"
                  : server
                    ? "Save token"
                    : auto
                      ? "Connect"
                      : "Add server"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
