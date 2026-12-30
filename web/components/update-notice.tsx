"use client";

import { useEffect, useState } from "react";
import { ArrowUpCircle } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { api } from "@/lib/api";

type Update = {
  current: string;
  latest?: string;
  url?: string;
  available: boolean;
  can_apply: boolean;
  update_error?: string;
};

const INSTALL = "curl -fsSL https://github.com/FMDigitech/Opsgate/releases/latest/download/install.sh | sudo sh";

// Administrators only: when GitHub has a newer release, the button that installs it.
export function UpdateNotice() {
  const [info, setInfo] = useState<Update | null>(null);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    api<Update>("/update")
      .then(setInfo)
      .catch(() => {});
  }, []);

  async function apply(latest: string) {
    setBusy(true);
    setError("");
    try {
      await api("/update", { method: "POST" });
      // The server restarts: wait until it answers with the new version.
      for (let i = 0; i < 120; i++) {
        await new Promise((resolve) => setTimeout(resolve, 5000));
        const health = await api<{ version: string }>("/health").catch(() => null);
        if (health?.version === latest) return window.location.reload();
        const status = health && (await api<Update>("/update").catch(() => null));
        if (status?.update_error) throw new Error(status.update_error);
      }
      throw new Error("The update is taking too long. Check 'docker compose logs updater' on the server.");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Update failed");
      setBusy(false);
    }
  }

  if (!info?.available) return null;
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        className="update-notice mb-2 w-full"
        title={`Update to ${info.latest}`}
        onClick={() => setOpen(true)}
      >
        <ArrowUpCircle />
        <span>Update to {info.latest}</span>
      </Button>
      {open && info.latest && (
        <Dialog title={`Update to ${info.latest}`} onDismiss={() => setOpen(false)}>
          <div className="space-y-4 text-sm">
            {info.url && (
              <a href={info.url} target="_blank" rel="noreferrer" className="text-primary underline">
                Release notes
              </a>
            )}
            {info.can_apply ? (
              <p>
                The database is saved first, then OpsGate restarts. Open terminals, consoles and running jobs are
                interrupted.
              </p>
            ) : (
              <>
                <p>One-click updates are not enabled here. Run this on the server:</p>
                <code className="block rounded-md border p-2 font-mono text-xs break-all select-all">{INSTALL}</code>
              </>
            )}
            {error && (
              <p role="alert" className="text-destructive">
                {error}
              </p>
            )}
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => setOpen(false)}>
                Close
              </Button>
              {info.can_apply && (
                <Button disabled={busy} onClick={() => apply(info.latest!)}>
                  {busy ? "Updating…" : "Update now"}
                </Button>
              )}
            </div>
          </div>
        </Dialog>
      )}
    </>
  );
}
