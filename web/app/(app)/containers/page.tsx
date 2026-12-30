"use client";

import { useEffect, useState, type FormEvent } from "react";
import { useSearchParams } from "next/navigation";
import { Boxes, Network, Plus, Settings2, Trash2 } from "lucide-react";
import { EmptyState, PageHeader } from "@/components/ui/page";
import { useChoice, usePagination } from "@/components/ui/inventory";
import { Dialog } from "@/components/ui/dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, can, type HostDocker, type K8sCluster, type K8sOverview } from "@/lib/api";
import { useUser } from "@/lib/user-context";
import { useWorkloadFilter, WorkloadToolbar, WorkloadGrid, WorkloadCard } from "@/components/workloads";

function useSnapshot<T>(path: string) {
  const [data, setData] = useState<T>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(true);
  const [version, setVersion] = useState(0);
  useEffect(() => {
    let active = true;
    setBusy(true);
    setError("");
    api<T>(path)
      .then((value) => {
        if (active) setData(value);
      })
      .catch((e) => {
        if (active) setError(e.message);
      })
      .finally(() => {
        if (active) setBusy(false);
      });
    return () => {
      active = false;
    };
  }, [path, version]);
  return { data, error, busy, refresh: () => setVersion((v) => v + 1) };
}

type KnownHost = HostDocker & { stale?: boolean };

// Each host shows up as soon as it answers: first its containers, then their statistics, which take docker longer.
// One that does not answer keeps its last known containers instead of dropping them from the page.
function useHosts() {
  const [hosts, setHosts] = useState<KnownHost[]>();
  const [error, setError] = useState("");
  const [pending, setPending] = useState(1);
  const [version, setVersion] = useState(0);
  useEffect(() => {
    let active = true;
    const ask = (id: number, quick: boolean) =>
      api<HostDocker[]>("/containers?host=" + id + (quick ? "&quick=1" : "")).then((list) => list.find((h) => h.host_id === id));
    const change = (id: number, next: (old: KnownHost) => KnownHost) => {
      if (active) setHosts((all) => all?.map((h) => (h.host_id === id ? next(h) : h)));
    };
    const load = async (id: number) => {
      let done = false;
      ask(id, true).then(
        (h) => {
          if (done || !h || h.error) return;
          change(id, (old) => ({
            ...h,
            containers: h.containers.map((c) => {
              const known = c.state === "running" && old.containers.find((o) => o.id === c.id);
              return known ? { ...c, cpu: known.cpu, memory: known.memory } : c;
            }),
          }));
        },
        () => {}, // the full answer tells what is wrong
      );
      const h = await ask(id, false).catch((e): Partial<HostDocker> => ({ error: e.message }));
      done = true;
      change(id, (old) => (h?.error && !h.containers?.length ? { ...old, error: h.error, stale: !!old.containers.length } : { ...old, stale: false, error: undefined, ...h }));
      if (active) setPending((n) => n - 1);
    };
    setPending(1);
    setError("");
    api<HostDocker[]>("/containers?hosts=1")
      .then((list) => {
        if (!active) return;
        setHosts((all) => list.map((h) => all?.find((old) => old.host_id === h.host_id) ?? { ...h, containers: [], images: [], volumes: [] }));
        setPending(list.length);
        list.forEach((h) => load(h.host_id));
      })
      .catch((e) => {
        if (!active) return;
        setError(e.message);
        setPending(0);
      });
    return () => {
      active = false;
    };
  }, [version]);
  return { hosts, error, busy: pending > 0, refresh: () => setVersion((v) => v + 1) };
}

function DockerView() {
  const admin = useUser().role === "admin";
  const { hosts, error, busy, refresh } = useHosts();
  // Containers acted on stay visible with "Hide exited" on, so a killed one can be started again.
  const [touched, setTouched] = useState<string[]>([]);
  const filter = useWorkloadFilter("docker");
  const all = (hosts || []).flatMap((h) =>
    h.containers.map((c) => ({
      h,
      c,
      key: h.host_id + "-" + c.id,
      facets: { host: h.host_name, stack: c.stack, state: c.state },
    })),
  );
  const shown = all
    .filter(
      ({ h, c, key, facets }) =>
        filter.picked(facets) &&
        (!filter.hide || !["exited", "dead"].includes(c.state) || touched.includes(key)) &&
        filter.matches(c.name, c.stack, c.image, h.host_name, c.id, c.state, c.ports),
    )
    .sort((a, b) => filter.compare(a.c.name, b.c.name, a.c.state, b.c.state));
  const viaAgent = hosts?.filter((h) => h.agent).length;
  const page = usePagination("docker", shown, [filter.query, filter.picks, filter.hide, filter.sort]);
  const issues = hosts?.filter((h) => h.error && (!filter.picks.host || h.host_name === filter.picks.host));
  return (
    <div className="scroll-mt-20 space-y-4" ref={page.top}>
      <WorkloadToolbar
        filter={filter}
        rows={all.map((w) => w.facets)}
        facets={[
          ["host", "All hosts"],
          ["stack", "All stacks"],
          ["state", "All states"],
        ]}
        hideLabel="Hide exited"
        refresh={refresh}
        busy={busy}
        summary={hosts ? shown.length + " of " + all.length + " containers" + (viaAgent ? " · " + viaAgent + " of " + hosts.length + " hosts through the agent" : "") : ""}
      />
      {error && <p role="alert">{error}</p>}
      {!!issues?.length && (
        <details className="rounded-lg border px-4 py-3 text-sm [overflow-wrap:anywhere]">
          <summary className="cursor-pointer text-primary">
            {issues.length === 1 ? "1 host needs attention" : issues.length + " hosts need attention"}
          </summary>
          <ul className="mt-2 space-y-1 text-muted-foreground">
            {issues.map((h) => (
              <li key={h.host_id}>
                <strong className="text-foreground">{h.host_name}</strong> · {h.error}
                {h.stale && " · showing the last known containers"}
              </li>
            ))}
          </ul>
        </details>
      )}
      {admin && shown.some(({ h, c }) => c.state === "running" && h.profile !== "trusted") && (
        <p className="text-xs text-muted-foreground">Interactive shells are available on trusted hosts only.</p>
      )}
      {!busy && !error && !shown.length && (
        <EmptyState
          icon={Boxes}
          title={all.length ? "No matching containers" : "No containers found"}
          description={
            all.length ? "Adjust the filters or include exited containers." : "Check the hosts and their Docker access."
          }
        />
      )}
      <WorkloadGrid view={filter.view}>
        {page.items.map(({ h, c, key }) => (
          <WorkloadCard
            key={key}
            name={c.name}
            location={[h.host_name, c.stack].filter(Boolean).join(" · ")}
            subtitle={c.image}
            state={c.state}
            summary={
              h.stale ? (
                "Host not answering · last known state"
              ) : c.state === "running" ? (
                <>
                  <span>
                    CPU <strong>{c.cpu || "—"}</strong>
                  </span>
                  <span>
                    RAM <strong>{c.memory || "—"}</strong>
                  </span>
                </>
              ) : (
                c.status
              )
            }
            base={"/hosts/" + h.host_id + "/containers/" + encodeURIComponent(c.id)}
            admin={admin}
            canShell={h.profile === "trusted"}
            canRestart={["running", "paused", "restarting"].includes(c.state)}
            canKill={["running", "paused", "restarting"].includes(c.state)}
            disabledReason={h.profile !== "trusted" ? "Shell requires a trusted host" : undefined}
            refresh={() => {
              setTouched((t) => [...t, key]);
              refresh();
            }}
            facts={[
              ["Image", c.image],
              ["Container ID", c.id],
              ["Stack", c.stack],
              ["Ports", c.ports],
            ]}
          />
        ))}
      </WorkloadGrid>
      {page.pager}
      {hosts?.some((h) => h.images.length || h.volumes.length) && (
        <details className="text-sm">
          <summary className="cursor-pointer text-muted-foreground">Images and volumes per host</summary>
          <div className="mt-2 grid gap-3 sm:grid-cols-2">
            {hosts
              .filter((h) => h.images.length || h.volumes.length)
              .map((h) => (
                <Card key={h.host_id}>
                  <CardHeader>
                    <CardTitle className="text-base">{h.host_name}</CardTitle>
                  </CardHeader>
                  <CardContent className="space-y-2 text-xs [overflow-wrap:anywhere]">
                    <p>
                      <b>{h.images.length} images:</b> {h.images.map((i) => `${i.name} (${i.size})`).join(", ") || "—"}
                    </p>
                    <p>
                      <b>{h.volumes.length} volumes:</b> {h.volumes.map((v) => v.name).join(", ") || "—"}
                    </p>
                  </CardContent>
                </Card>
              ))}
          </div>
        </details>
      )}
    </div>
  );
}

type Pod = K8sOverview["pods"][number];

function PodCard({ pod: p, cluster, refresh }: { pod: Pod; cluster: K8sCluster; refresh: () => void }) {
  const admin = useUser().role === "admin";
  const [selected, setSelected] = useState("");
  const container =
    p.containers.find((c) => c.name === selected) ?? p.containers.find((c) => c.running) ?? p.containers[0];
  const replaceable = cluster.managed && !!p.owner && ["Running", "Pending", "Unknown"].includes(p.phase);
  const base =
    "/k8s/clusters/" +
    cluster.id +
    "/namespaces/" +
    encodeURIComponent(p.namespace) +
    "/pods/" +
    encodeURIComponent(p.name);
  return (
    <WorkloadCard
      pod
      name={p.name}
      state={p.phase}
      location={[cluster.name, p.namespace, p.node].filter(Boolean).join(" · ")}
      subtitle={container?.image || ""}
      summary={
        <>
          <span>
            Ready <strong>{p.ready}</strong>
          </span>
          <span>
            Restarts <strong>{p.restarts}</strong>
          </span>
        </>
      }
      base={base}
      params={{ uid: p.uid, container: container?.name || "" }}
      admin={admin}
      canShell={cluster.managed && !!container?.running}
      canRestart={replaceable}
      canKill={replaceable || (cluster.managed && p.phase === "Terminating")}
      disabledReason={
        !cluster.managed
          ? "Pod actions are disabled"
          : !container?.running
            ? "This container is not running"
            : undefined
      }
      facts={[
        ["Cluster", cluster.name],
        ["Namespace", p.namespace],
        ["Node", p.node],
        ["Controller", p.owner],
        ["Created", p.created ? new Date(p.created).toLocaleString() : ""],
        ["Restarts", String(p.restarts)],
      ]}
      refresh={refresh}
    >
      {p.containers.length > 1 && (
        <select
          aria-label={"Container in " + p.name}
          className="w-full min-w-0 text-sm sm:h-8"
          value={container.name}
          onChange={(e) => setSelected(e.target.value)}
        >
          {p.containers.map((c) => (
            <option key={c.name} value={c.name}>
              {c.name}
              {c.running ? "" : " (inactive)"}
            </option>
          ))}
        </select>
      )}
    </WorkloadCard>
  );
}

type LoadedCluster = { overview?: K8sOverview; error?: string };

// Each cluster shows up as soon as it answers; one that fails keeps its last known pods.
function useOverviews(clusters: K8sCluster[]) {
  const [loaded, setLoaded] = useState<Record<number, LoadedCluster>>({});
  const [pending, setPending] = useState(clusters.length);
  const [version, setVersion] = useState(0);
  useEffect(() => {
    let active = true;
    setPending(clusters.length);
    for (const { id } of clusters) {
      api<K8sOverview>("/k8s/clusters/" + id + "/overview")
        .then(
          (overview): LoadedCluster => ({ overview, error: undefined }),
          (e): LoadedCluster => ({ error: e.message }),
        )
        .then((result) => {
          if (!active) return;
          setLoaded((all) => ({ ...all, [id]: { ...all[id], ...result } }));
          setPending((n) => n - 1);
        });
    }
    return () => {
      active = false;
    };
  }, [clusters, version]);
  return { loaded, busy: pending > 0, refresh: () => setVersion((v) => v + 1) };
}

function Clusters({ clusters, filter }: { clusters: K8sCluster[]; filter: ReturnType<typeof useWorkloadFilter> }) {
  const { loaded, busy, refresh } = useOverviews(clusters);
  const visible = clusters
    .filter((c) => !filter.picks.cluster || c.name === filter.picks.cluster)
    .map((cluster) => ({ cluster, ...loaded[cluster.id] }));
  const issues = visible.filter((c) => c.error);
  const all = clusters.flatMap((cluster) =>
    (loaded[cluster.id]?.overview?.pods ?? []).map((p) => ({
      cluster,
      p,
      facets: { cluster: cluster.name, namespace: p.namespace, node: p.node, state: p.phase },
    })),
  );
  const shown = all
    .filter(
      ({ p, facets }) =>
        filter.picked(facets) &&
        (!filter.hide || !["Succeeded", "Failed"].includes(p.phase)) &&
        filter.matches(...Object.values(facets), p.name, ...p.containers.flatMap((c) => [c.name, c.image])),
    )
    .sort((a, b) => filter.compare(a.p.name, b.p.name, a.p.phase, b.p.phase));
  const page = usePagination("k8s", shown, [filter.query, filter.picks, filter.hide, filter.sort]);
  // An evicted pod takes a while to go and be replaced: look again a few times.
  const settle = () => [0, 5000, 15000, 35000].forEach((ms) => window.setTimeout(refresh, ms));
  return (
    <div className="scroll-mt-20 space-y-4" ref={page.top}>
      <WorkloadToolbar
        filter={filter}
        rows={[...clusters.map((c) => ({ cluster: c.name })), ...all.map((w) => w.facets)]}
        facets={[
          ["cluster", "All clusters"],
          ["namespace", "All namespaces"],
          ["node", "All nodes"],
          ["state", "All states"],
        ]}
        hideLabel="Hide finished"
        refresh={refresh}
        busy={busy}
        summary={all.length || !busy ? shown.length + " of " + all.length + " pods" : ""}
      />
      {issues.map(({ cluster, error, overview }) => (
        <p role="alert" key={cluster.id}>
          <strong>{cluster.name}</strong> · {error}
          {overview && " · showing the last known pods"}
        </p>
      ))}
      {visible.some((c) => c.overview?.truncated) && (
        <p className="text-xs text-primary">
          Showing the first 500 pods of{" "}
          {visible
            .filter((c) => c.overview?.truncated)
            .map((c) => c.cluster.name)
            .join(", ")}
          .
        </p>
      )}
      {!shown.length && !busy && !issues.length && (
        <EmptyState
          icon={Boxes}
          title={all.length ? "No matching pods" : "No pods found"}
          description={all.length ? "Adjust the filters or include finished pods." : undefined}
        />
      )}
      <WorkloadGrid view={filter.view}>
        {page.items.map(({ cluster, p }) => (
          <PodCard key={cluster.id + "-" + p.uid} pod={p} cluster={cluster} refresh={settle} />
        ))}
      </WorkloadGrid>
      {page.pager}
      {visible.map(
        ({ cluster, overview: ov }) =>
          ov && (
            <details key={cluster.id} className="space-y-3 text-sm text-muted-foreground">
              <summary className="cursor-pointer">Nodes and namespaces · {cluster.name}</summary>
            <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Node</TableHead>
                    <TableHead>Status</TableHead>
                    <TableHead>Roles</TableHead>
                    <TableHead>Version</TableHead>
                    <TableHead>CPU</TableHead>
                    <TableHead>Memory</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {ov.nodes.map((n) => (
                    <TableRow key={n.name}>
                      <TableCell data-label="Node" className="font-medium">
                        {n.name}
                      </TableCell>
                      <TableCell data-label="Status">
                        <Badge variant={n.ready ? "default" : "destructive"}>{n.ready ? "Ready" : "NotReady"}</Badge>
                      </TableCell>
                      <TableCell data-label="Roles">{n.roles.join(", ") || "worker"}</TableCell>
                      <TableCell data-label="Version">{n.version}</TableCell>
                      <TableCell data-label="CPU">{n.cpu}</TableCell>
                      <TableCell data-label="Memory">{n.memory}</TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
              <p className="[overflow-wrap:anywhere]">
                {ov.namespaces.length} namespaces · {ov.namespaces.map((n) => n.name).join(", ")}
              </p>
            </details>
          ),
      )}
    </div>
  );
}

function ClusterDialog({
  cluster,
  close,
  saved,
}: {
  cluster?: K8sCluster;
  close: () => void;
  saved: (c: K8sCluster | null) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [managed, setManaged] = useState(cluster?.managed ?? false);
  const [removing, setRemoving] = useState(false);
  async function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setBusy(true);
    setError("");
    try {
      if (!cluster) {
        saved(
          await api<K8sCluster>("/k8s/clusters", {
            method: "POST",
            body: { name: form.get("name"), kubeconfig: form.get("kubeconfig"), managed },
          }),
        );
      } else if (removing) {
        await api("/k8s/clusters/" + cluster.id, { method: "DELETE" });
        saved(null);
      } else {
        await api("/k8s/clusters/" + cluster.id + "/management", { method: "PUT", body: { managed } });
        saved({ ...cluster, managed });
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Request failed");
    } finally {
      setBusy(false);
    }
  }
  return (
    <Dialog
      title={cluster ? cluster.name : "Add cluster"}
      onDismiss={() => {
        if (!busy) close();
      }}
    >
      <form className="space-y-5" onSubmit={save}>
        {!cluster ? (
          <>
            <div className="space-y-2">
              <Label htmlFor="k8s-name">Cluster name</Label>
              <Input data-initial-focus id="k8s-name" name="name" required maxLength={100} />
            </div>
            <div className="space-y-2">
              <Label htmlFor="k8s-config">Kubeconfig</Label>
              <textarea
                id="k8s-config"
                name="kubeconfig"
                required
                rows={7}
                className="font-mono"
                autoComplete="off"
                spellCheck={false}
              />
              <p className="text-xs text-muted-foreground">
                Use embedded credentials and CA data. OpsGate encrypts the configuration and never displays it again.
              </p>
            </div>
          </>
        ) : (
          <p className="break-all font-mono text-xs text-muted-foreground">{cluster.server}</p>
        )}
        {removing ? (
          <p className="text-sm">Remove this connection from OpsGate? The cluster will keep running.</p>
        ) : (
          <div className="space-y-2">
            <label className="flex items-center gap-2 text-sm font-medium">
              <input type="checkbox" checked={managed} onChange={(e) => setManaged(e.target.checked)} />
              Enable pod shells, restarts and force delete
            </label>
            <p className="text-sm text-muted-foreground">
              Admins can open interactive shells and restart or force delete controller-managed pods. The cluster must
              allow pods/exec, pods/eviction and delete on pods.
            </p>
          </div>
        )}
        {error && <p role="alert">{error}</p>}
        <div className="flex flex-wrap justify-end gap-2">
          {cluster && !removing && (
            <Button
              type="button"
              className="mr-auto"
              variant="ghost"
              disabled={busy}
              onClick={() => {
                setError("");
                setRemoving(true);
              }}
            >
              <Trash2 />
              Remove
            </Button>
          )}
          <Button type="button" variant="outline" disabled={busy} onClick={close}>
            Cancel
          </Button>
          <Button type="submit" variant={removing ? "destructive" : "default"} disabled={busy}>
            {busy ? "Saving…" : removing ? "Remove connection" : cluster ? "Save changes" : "Add cluster"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

function K8sView() {
  const admin = useUser().role === "admin";
  const { data: clusters, busy, error, refresh } = useSnapshot<K8sCluster[]>("/k8s/clusters");
  const filter = useWorkloadFilter("k8s");
  const [dialog, setDialog] = useState<"new" | "settings">();
  const any = !!clusters?.length;
  const current = clusters?.length === 1 ? clusters[0] : clusters?.find((c) => c.name === filter.picks.cluster);
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2">
        {any && (
          <>
            {admin && (
              <Button
                variant="outline"
                size="icon"
                aria-label="Cluster settings"
                title={current ? "Settings of " + current.name : "Choose a cluster to change its settings"}
                disabled={!current}
                onClick={() => setDialog("settings")}
              >
                <Settings2 />
              </Button>
            )}
            <span className="text-xs text-muted-foreground">
              {!current
                ? clusters.length + " clusters"
                : current.name + " · " + (admin && current.managed ? "Pod actions enabled" : "Read only")}
            </span>
          </>
        )}
        {admin && (
          <Button
            className={any ? "ml-auto max-sm:size-11 max-sm:p-0" : ""}
            title="Add cluster"
            variant={any ? "outline" : "default"}
            onClick={() => setDialog("new")}
          >
            <Plus />
            <span className={any ? "max-sm:sr-only" : ""}>Add cluster</span>
          </Button>
        )}
      </div>
      {error && (
        <p role="alert">
          {error}{" "}
          <Button size="sm" variant="outline" onClick={refresh}>
            Retry
          </Button>
        </p>
      )}
      {any ? (
        <Clusters clusters={clusters} filter={filter} />
      ) : busy ? (
        <p>Loading clusters…</p>
      ) : (
        !error && (
          <EmptyState
            icon={Boxes}
            title="No clusters connected"
            description={
              admin ? "Add a kubeconfig to browse pods and namespaces." : "An administrator can connect a cluster."
            }
          />
        )
      )}
      {dialog && (
        <ClusterDialog
          cluster={dialog === "settings" ? current : undefined}
          close={() => setDialog(undefined)}
          saved={(c) => {
            setDialog(undefined);
            if (!c) filter.pick("cluster", "");
            else if (dialog === "new" && any) filter.pick("cluster", c.name);
            refresh();
          }}
        />
      )}
    </div>
  );
}

export default function ContainersPage() {
  const platform = useSearchParams().get("platform");
  const user = useUser();
  const [choice, setTab] = useChoice("containers.platform", ["docker", "k8s"] as const, "docker", platform);
  const docker = can(user, "containers"),
    k8s = can(user, "kubernetes");
  const tab = docker && k8s ? choice : k8s ? "k8s" : "docker";
  return (
    <section className="space-y-6">
      <PageHeader title="Containers" description="Docker containers and Kubernetes pods" />
      <div className="tab-list" role="group" aria-label="Platform">
        {docker && (
          <button className="tab" aria-pressed={tab === "docker"} onClick={() => setTab("docker")}>
            <Boxes aria-hidden /> Docker
          </button>
        )}
        {k8s && (
          <button className="tab" aria-pressed={tab === "k8s"} onClick={() => setTab("k8s")}>
            <Network aria-hidden /> Kubernetes
          </button>
        )}
      </div>
      {tab === "docker" ? <DockerView /> : <K8sView />}
    </section>
  );
}
