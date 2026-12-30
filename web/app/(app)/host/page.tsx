"use client";

import { Suspense, useCallback, useEffect, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import { ArrowLeft, History, RefreshCw, Trash2 } from "lucide-react";
import { EmptyState, PageHeader } from "@/components/ui/page";
import { ProfileLabel, TagBadge } from "@/components/host-meta";
import { Button } from "@/components/ui/button";
import { ResultBlock } from "@/components/exec-panel";
import { FileBrowser } from "@/components/file-browser";
import { Terminal } from "@/components/terminal";
import { api, type Host, type Run } from "@/lib/api";
import { useUser } from "@/lib/user-context";

// Pagina di dettaglio: usa ?id= perché l'export statico non ha rotte dinamiche.
function HostDetail() {
  const id = Number(useSearchParams().get("id"));
  return <HostView key={id} id={id} />;
}

function HostView({ id }: { id: number }) {
  const router = useRouter();
  const user = useUser();
  const role = user.role;
  const isAdmin = role === "admin";
  const [host, setHost] = useState<Host | null>(null);
  const [loading, setLoading] = useState(true);
  const [runs, setRuns] = useState<Run[]>([]);
  const [tab, setTab] = useState<"logs" | "files" | "terminal">("logs");
  const [error, setError] = useState("");
  const [note, setNote] = useState("");

  const load = useCallback(() => {
    setError("");
    Promise.all([api<Host[]>("/hosts"), api<Run[]>(`/hosts/${id}/runs?limit=50`)])
      .then(([hs, r]) => {
        setHost(hs.find((h) => h.id === id) ?? null);
        setRuns(r);
      })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false));
  }, [id]);
  useEffect(load, [load]);

  if (loading)
    return (
      <p role="status" className="text-sm text-muted-foreground">
        Loading host…
      </p>
    );
  if (!host) {
    return (
      <section className="space-y-6">
        <PageHeader title="Hosts" />
        <EmptyState icon={ArrowLeft} title="Host unavailable" description={error || "Host not found."}>
          <Button variant="outline" asChild>
            <Link href="/hosts/">Back to hosts</Link>
          </Button>
        </EmptyState>
      </section>
    );
  }
  const canTerminal = isAdmin && !!host.credential_id && host.profile === "trusted";

  async function remove() {
    if (!host || !confirm(`Delete host "${host.name}" and its command log?`)) return;
    await api(`/hosts/${id}`, { method: "DELETE" })
      .then(() => router.replace("/hosts/"))
      .catch((e) => setError(e.message));
  }
  async function resetKey() {
    if (!confirm("Forget the stored host key? Do this only if the host was reinstalled.")) return;
    await api(`/hosts/${id}/reset-hostkey`, { method: "POST" })
      .then(() => {
        setNote("Host key reset: it will be pinned again at the next connection.");
        load();
      })
      .catch((e) => setError(e.message));
  }

  return (
    <section className="space-y-6">
      <PageHeader
        title={host.name}
        description={
          <span className="font-mono text-[13px]">
            {host.username}@{host.address}:{host.port}
          </span>
        }
      >
        <Button variant="outline" asChild>
          <Link href="/hosts/">
            <ArrowLeft /> Hosts
          </Link>
        </Button>
        {isAdmin && (
          <Button variant="outline" size="sm" onClick={resetKey}>
            Reset host key
          </Button>
        )}
        {isAdmin && (
          <Button variant="destructive" size="sm" onClick={remove}>
            <Trash2 />
            Delete
          </Button>
        )}
      </PageHeader>
      {error && <p role="alert">{error}</p>}
      {note && (
        <p role="status" className="text-sm text-muted-foreground">
          {note}
        </p>
      )}
      <dl className="grid gap-5 border-b pb-6 font-medium [overflow-wrap:anywhere] sm:grid-cols-3 [&_dt]:mb-1 [&_dt]:text-sm [&_dt]:font-normal [&_dt]:text-muted-foreground">
        <div>
          <dt>Access profile</dt>
          <dd>
            <ProfileLabel profile={host.profile} />
          </dd>
        </div>
        <div>
          <dt>Credential</dt>
          <dd>{host.credential_name || "Not configured"}</dd>
        </div>
        <div>
          <dt>Group</dt>
          <dd>{host.group_name || "Ungrouped"}</dd>
        </div>
        <div className="sm:col-span-3">
          <dt>Host key</dt>
          <dd className="font-mono text-xs">{host.host_key || "Not seen yet. The first connection pins the key."}</dd>
        </div>
        {host.tags.length > 0 && (
          <div className="sm:col-span-3">
            <dt>Tags</dt>
            <dd className="flex flex-wrap gap-2">
              {host.tags.map((t) => (
                <TagBadge key={t.id} tag={t} />
              ))}
            </dd>
          </div>
        )}
      </dl>
      <div className="tab-list" role="group" aria-label="Host tools">
        {(["logs", "files", "terminal"] as const).map((t) => (
          <button key={t} type="button" onClick={() => setTab(t)} className="tab" aria-pressed={tab === t}>
            {t === "logs" ? "Command log" : t === "files" ? "Files" : "Terminal"}
          </button>
        ))}
      </div>
      {tab === "logs" && (
        <div className="space-y-4">
          <div className="flex items-center justify-between gap-2">
            <h2>Recent commands</h2>
            <Button variant="outline" size="sm" onClick={load}>
              <RefreshCw />
              Refresh
            </Button>
          </div>
          {runs.length === 0 && <EmptyState title="No commands yet" icon={History} />}
          {runs.map((r) => (
            <div key={r.id}>
              <p className="mb-1 text-xs text-muted-foreground">
                {new Date(r.started_at).toLocaleString()} · {r.user_email} · <code>{r.command}</code>
              </p>
              <ResultBlock r={{ ...r, host_name: host.name }} />
            </div>
          ))}
        </div>
      )}
      {tab === "files" && !!host.credential_id && <FileBrowser hostId={id} isAdmin={isAdmin || role === "operator"} />}
      {(tab === "files" || tab === "terminal") && !host.credential_id && (
        <p className="text-sm text-muted-foreground">Set an SSH credential in the Hosts inventory to connect</p>
      )}
      {tab === "terminal" &&
        !!host.credential_id &&
        (canTerminal ? (
          <Terminal hostId={id} />
        ) : (
          <p className="text-sm text-muted-foreground">
            The web terminal is available to administrators on trusted hosts only.
            {isAdmin && " To request a command, select this host on the Hosts page."}
          </p>
        ))}
    </section>
  );
}

export default function HostPage() {
  return (
    <Suspense>
      <HostDetail />
    </Suspense>
  );
}
