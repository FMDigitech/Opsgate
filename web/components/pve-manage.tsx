"use client";

import { useEffect, useRef, useState } from "react";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { GuestOptions, NetworkEdit, NicFields, useBridges, useGuestConfig } from "@/components/pve-options";
import { Devices } from "@/components/pve-edit-more";
import { api, type PveGuest, type PveServer } from "@/lib/api";

// Edit a guest: only what is changed is sent (see changedFields). Nothing reaches Proxmox until a person approves the request.
export function ConfigFields({ server, guest }: { server: PveServer; guest: PveGuest }) {
  const cfg = useGuestConfig(server.id, guest.vmid);
  const bridges = useBridges(server.id);
  const lxc = guest.kind === "lxc";
  if (cfg === undefined) return <p className="text-sm text-muted-foreground">Reading the settings…</p>;
  return (
    <div className="space-y-4">
      {cfg === null && (
        <p className="text-xs text-primary">
          The current settings could not be read: fill only what you want to change.
        </p>
      )}
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="space-y-1.5">
          <Label htmlFor="cfg-cores">{lxc ? "Cores" : "Cores per socket"}</Label>
          <Input
            id="cfg-cores"
            name="cores"
            type="number"
            min={1}
            max={128}
            defaultValue={cfg?.cores ?? ""}
            placeholder={String(guest.maxcpu)}
          />
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="cfg-mem">RAM (MB)</Label>
          <Input
            id="cfg-mem"
            name="memory_mb"
            type="number"
            min={64}
            defaultValue={cfg?.memory_mb ?? ""}
            placeholder={String(Math.round(guest.maxmem / 2 ** 20))}
          />
        </div>
        <div className="space-y-1.5 sm:col-span-2">
          <Label htmlFor="cfg-name">Name</Label>
          <Input
            id="cfg-name"
            name="new_name"
            autoComplete="off"
            defaultValue={guest.name}
            pattern="[A-Za-z0-9]([A-Za-z0-9.\-]*[A-Za-z0-9])?"
          />
        </div>
      </div>
      {(cfg === null || cfg.nics.length > 0) && (
        <div className="space-y-2">
          <h3 className="text-sm font-medium">Network</h3>
          {cfg ? (
            <NetworkEdit nics={cfg.nics} bridges={bridges} node={guest.node} lxc={lxc} />
          ) : (
            <NicFields lxc={lxc} bridges={bridges} node={guest.node} />
          )}
        </div>
      )}
      {cfg && <Devices serverId={server.id} node={guest.node} lxc={lxc} cfg={cfg} bridges={bridges} />}
      <GuestOptions lxc={lxc} cfg={cfg ?? undefined} />
      <p className="text-xs text-muted-foreground">
        A running guest usually applies CPU, memory and network-model changes after a restart.
      </p>
    </div>
  );
}

// Deleting asks for the name: the browser refuses to submit until it is typed exactly (a name has no regex characters but the dot).
export function DeleteFields({ guest }: { guest: PveGuest }) {
  return (
    <div className="space-y-1.5">
      <Label htmlFor="del-confirm">
        Type <strong>{guest.name}</strong> to confirm
      </Label>
      <Input
        id="del-confirm"
        name="confirm"
        required
        autoComplete="off"
        pattern={guest.name.replace(/[.]/g, "\\.")}
        title={`Type ${guest.name} exactly`}
        data-initial-focus
      />
    </div>
  );
}

// Graphical console (VNC). The first request asks OpsGate to open it on Proxmox; the browser then connects to a one-time URL.
export function ConsoleDialog({ serverId, guest, close }: { serverId: number; guest: PveGuest; close: () => void }) {
  const box = useRef<HTMLDivElement>(null);
  const rfb = useRef<import("@novnc/novnc").default | null>(null);
  const [status, setStatus] = useState<"connecting" | "connected" | "closed">("connecting");
  const [reason, setReason] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [fit, setFit] = useState(true);

  useEffect(() => {
    let dead = false;
    function disconnected(message: string) {
      if (dead) return;
      setStatus("closed");
      setReason(message);
    }
    async function connect() {
      try {
        const { default: RFB } = await import("@novnc/novnc");
        if (dead) return;
        const s = await api<{ session: string; password: string }>(
          `/pve/servers/${serverId}/guests/${guest.vmid}/console`,
          { method: "POST" },
        );
        if (dead || !box.current) return;
        const url = new URL("/api/pve/console/" + s.session, location.origin);
        url.protocol = location.protocol === "https:" ? "wss:" : "ws:";
        const c = new RFB(box.current, url.toString(), { credentials: { password: s.password } });
        rfb.current = c;
        c.scaleViewport = true;
        c.resizeSession = false;
        c.addEventListener("connect", () => {
          if (dead) return;
          setStatus("connected");
          c.focus();
        });
        c.addEventListener("disconnect", (event) => {
          disconnected((event as CustomEvent).detail?.clean ? "Disconnected" : "Connection lost");
        });
      } catch (e) {
        disconnected(e instanceof Error ? e.message : "Could not open the console");
      }
    }
    connect();
    return () => {
      dead = true;
      rfb.current?.disconnect();
      rfb.current = null;
    };
  }, [serverId, guest.vmid, attempt]);

  return (
    <Dialog resizable title={`Console · ${guest.name}`} onDismiss={close}>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <p role="status" className="mr-auto flex items-center gap-2 text-sm text-muted-foreground">
          <span
            className={status === "connected" ? "size-2 rounded-full bg-success" : "size-2 rounded-full bg-current"}
          />
          {status === "connecting" ? "Connecting…" : status === "connected" ? "Connected" : reason}
        </p>
        {status === "closed" ? (
          <Button
            size="sm"
            variant="outline"
            onClick={() => {
              setStatus("connecting");
              setFit(true);
              setAttempt(attempt + 1);
            }}
          >
            Reconnect
          </Button>
        ) : (
          <>
            <Button
              size="sm"
              variant="outline"
              disabled={status !== "connected"}
              onClick={() => {
                if (!rfb.current) return;
                rfb.current.scaleViewport = !fit;
                setFit(!fit);
                rfb.current.focus();
              }}
            >
              {fit ? "Actual size" : "Fit to window"}
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={status !== "connected"}
              onClick={() => {
                rfb.current?.sendCtrlAltDel();
                rfb.current?.focus();
              }}
            >
              Ctrl+Alt+Del
            </Button>
          </>
        )}
      </div>
      <div ref={box} className="min-h-24 w-full flex-1 overflow-hidden rounded-md bg-black" />
    </Dialog>
  );
}
