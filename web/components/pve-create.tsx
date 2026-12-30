"use client";

import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useBridges } from "@/components/pve-options";
import {
  CpuStep,
  DisksStep,
  GeneralStep,
  MemoryStep,
  NetworkStep,
  ExtraStep,
  OsStep,
  SystemStep,
} from "@/components/pve-create-steps";
import {
  defaultBridge,
  newDisk,
  newDraft,
  storagesFor,
  toBody,
  type Draft,
} from "@/components/pve-draft";
import {
  api,
  type PveCreatePreview,
  type PveMedia,
  type PveOverview,
  type PveServer,
} from "@/lib/api";

const VM_STEPS = ["General", "OS", "System", "Disks", "CPU", "Memory", "Network", "Extra", "Confirm"];
const CT_STEPS = ["General", "Template", "Disk", "CPU", "Memory", "Network", "Extra", "Confirm"];

// Request a new VM or container, one small step at a time like the Proxmox wizard. Every choice comes from what the cluster
// reports. The last step asks the backend what it would send to Proxmox; nothing is created until a person approves.
export function CreateDialog({
  server,
  ov,
  close,
  queued,
}: {
  server: PveServer;
  ov: PveOverview;
  close: () => void;
  queued: (res: { status?: string; approval_id?: number; message?: string; upid?: string }) => void;
}) {
  const nodes = ov.nodes.filter((n) => n.status === "online").map((n) => n.name);
  const bridges = useBridges(server.id);
  const [d, setD] = useState<Draft>(() => newDraft(ov, nodes[0] ?? "", "vmbr0"));
  const [step, setStep] = useState(0);
  const [reached, setReached] = useState(0);
  const [adv, setAdv] = useState(false);
  const [media, setMedia] = useState<PveMedia["media"]>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [preview, setPreview] = useState<PveCreatePreview | string>();
  const form = useRef<HTMLFormElement>(null);

  const lxc = d.kind === "lxc";
  const steps = lxc ? CT_STEPS : VM_STEPS;
  const name = steps[step];
  const last = step === steps.length - 1;
  const set = (p: Partial<Draft>) => setD((x) => ({ ...x, ...p }));
  const body = useMemo(() => JSON.stringify(toBody(d)), [d]);

  useEffect(() => {
    api<PveMedia>(`/pve/servers/${server.id}/media`)
      .then((m) => setMedia(m.media))
      .catch((e) => setError(e.message));
  }, [server.id]);

  const images = useMemo(
    () =>
      (media ?? []).filter(
        (m) =>
          m.kind === (lxc ? "vztmpl" : "iso") &&
          storagesFor(ov, d.node, m.kind).some((s) => s.name === m.storage),
      ),
    [media, ov, d.node, lxc],
  );

  // After the node or the type changes, or the networks arrive: keep only choices that exist there.
  useEffect(() => {
    setD((p) => {
      const ok = storagesFor(ov, p.node, p.kind === "lxc" ? "rootdir" : "images").map((s) => s.name);
      const disks = p.disks.map((x) => (!ok.length || ok.includes(x.storage) ? x : { ...x, storage: ok[0], format: "" }));
      const image = images.some((m) => m.volid === p.image) ? p.image : "";
      const here = bridges.filter((b) => b.node === p.node || b.node === "");
      const fallback = defaultBridge(bridges, p.node);
      const cards = p.cards.map((c) => (!here.length || here.some((b) => b.name === c.bridge) ? c : { ...c, bridge: fallback }));
      const same = disks.every((x, i) => x === p.disks[i]) && image === p.image && cards.every((c, i) => c === p.cards[i]);
      return same ? p : { ...p, disks, image, cards };
    });
  }, [ov, images, bridges, d.node, d.kind]);

  function setKind(kind: "qemu" | "lxc") {
    const stores = storagesFor(ov, d.node, kind === "lxc" ? "rootdir" : "images");
    set({ kind, image: "", memory: kind === "lxc" ? 512 : 2048, disks: [newDisk(stores[0]?.name ?? "", kind === "lxc" ? 8 : 32)] });
  }

  // The last step shows what would be sent, as the server checks it now.
  useEffect(() => {
    if (!last) return;
    let dead = false;
    setPreview(undefined);
    api<PveCreatePreview>(`/pve/servers/${server.id}/guests?preview=1`, { method: "POST", body: JSON.parse(body) })
      .then((p) => !dead && setPreview(p))
      .catch((e) => !dead && setPreview(e instanceof Error ? e.message : "Check failed"));
    return () => {
      dead = true;
    };
  }, [last, body, server.id]);

  function go(to: number) {
    setStep(to);
    setReached((r) => Math.max(r, to));
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!form.current?.reportValidity()) return;
    if (!last) return go(step + 1);
    setBusy(true);
    setError("");
    try {
      const r = await api<{ status?: string; approval_id?: number; message?: string; upid?: string }>(
        `/pve/servers/${server.id}/guests`,
        { method: "POST", body: JSON.parse(body) },
      );
      queued(r);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Request failed");
    } finally {
      setBusy(false);
    }
  }

  const props = { d, set, ov, adv };
  return (
    <Dialog title={`New guest · ${server.name}`} onDismiss={() => !busy && close()} className="w-[95vw] max-w-2xl">
      <form ref={form} className="space-y-4" onSubmit={submit}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <ol className="flex flex-wrap gap-1 text-xs">
            {steps.map((s, i) => (
              <li key={s}>
                <button
                  type="button"
                  disabled={i > reached || busy}
                  aria-current={i === step ? "step" : undefined}
                  onClick={() => i <= reached && form.current?.reportValidity() !== false && setStep(i)}
                  className={cn(
                    "rounded-md px-2 py-1 disabled:opacity-40",
                    i === step ? "bg-primary text-primary-foreground" : "bg-secondary text-secondary-foreground",
                  )}
                >
                  {i + 1}. {s}
                </button>
              </li>
            ))}
          </ol>
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={adv} onChange={(e) => setAdv(e.target.checked)} /> Advanced options
          </label>
        </div>

        <div className="h-[min(30rem,55vh)] overflow-y-auto px-1">
          {name === "General" && <GeneralStep {...props} nodes={nodes} setKind={setKind} />}
          {(name === "OS" || name === "Template") && <OsStep {...props} images={images} loaded={!!media} />}
          {name === "System" && <SystemStep {...props} />}
          {(name === "Disks" || name === "Disk") && <DisksStep {...props} />}
          {name === "CPU" && <CpuStep {...props} />}
          {name === "Memory" && <MemoryStep {...props} />}
          {name === "Network" && <NetworkStep {...props} bridges={bridges} />}
          {name === "Extra" && <ExtraStep {...props} />}
          {name === "Confirm" && <Confirm d={d} set={set} preview={preview} />}
        </div>

        {error && <p role="alert">{error}</p>}
        <div className="flex flex-wrap justify-between gap-2">
          <Button type="button" variant="outline" disabled={busy} onClick={close}>
            Cancel
          </Button>
          <div className="flex gap-2">
            <Button type="button" variant="outline" disabled={busy || step === 0} onClick={() => go(step - 1)}>
              Back
            </Button>
            <Button type="submit" disabled={busy || (last && typeof preview !== "object")}>
              {last ? (busy ? "Creating…" : "Create guest") : "Next"}
            </Button>
          </div>
        </div>
      </form>
    </Dialog>
  );
}

function Confirm({ d, set, preview }: { d: Draft; set: (p: Partial<Draft>) => void; preview?: PveCreatePreview | string }) {
  return (
    <div className="space-y-3">
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={d.start} onChange={(e) => set({ start: e.target.checked })} /> Start it after it is created
      </label>
      {preview === undefined && <p className="text-sm text-muted-foreground">Checking with Proxmox…</p>}
      {typeof preview === "string" && (
        <p role="alert">
          {preview} <span className="block text-xs">Go back to the step that needs fixing.</span>
        </p>
      )}
      {typeof preview === "object" && (
        <>
          <p className="text-sm">{preview.message}</p>
          <dl className="max-h-64 divide-y overflow-auto rounded-lg border text-xs">
            {preview.config.map(([k, v]) => (
              <div key={k} className="grid grid-cols-[8rem_1fr] gap-2 px-3 py-1.5">
                <dt className="font-mono text-muted-foreground">{k}</dt>
                <dd className="break-all font-mono">{v}</dd>
              </div>
            ))}
          </dl>
          <p className="text-xs text-muted-foreground">
            These are the settings that will be sent to Proxmox.
          </p>
        </>
      )}
    </div>
  );
}
