"use client";

import Link from "next/link";
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  FolderOpen,
  FolderTree,
  Pencil,
  Fingerprint,
  Plus,
  RefreshCw,
  SearchX,
  Server,
  ShieldCheck,
  LockKeyhole,
  SquareTerminal,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import {
  ActiveFilters,
  ClearFilters,
  FilterToggle,
  SearchBox,
  useChoice,
  usePagination,
  useView,
  ViewSwitch,
} from "@/components/ui/inventory";
import { EmptyState, PageHeader } from "@/components/ui/page";
import { ExecPanel } from "@/components/exec-panel";
import { FileBrowser } from "@/components/file-browser";
import { Terminal } from "@/components/terminal";
import { folderPaths } from "@/components/organize";
import { HostForm } from "@/components/host-form";
import { ProfileLabel, TagBadge } from "@/components/host-meta";
import { Rack } from "@/components/rack";
import { api, can, type Credential, type Folder, type Group, type Host, type Profile, type Tag } from "@/lib/api";
import { useUser } from "@/lib/user-context";
import { cn } from "@/lib/utils";

type Test = { busy?: boolean; ok?: boolean; message: string };

export default function HostsPage() {
  const user = useUser();
  const role = user.role;
  const isAdmin = role === "admin";
  const canOperate = isAdmin || role === "operator"; // can ask for changes (the policy still limits what runs)
  const [hosts, setHosts] = useState<Host[]>([]);
  const [folders, setFolders] = useState<Folder[]>([]);
  const [folder, setFolder] = useState("");
  const paths = useMemo(() => folderPaths(folders), [folders]);
  const [active, setActive] = useState<{ host: Host; tool: "files" | "ssh" | "edit" } | null>(null);
  const [groups, setGroups] = useState<Group[]>([]);
  const [tags, setTags] = useState<Tag[]>([]);
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [selected, setSelected] = useState<number[]>([]);
  const [filterGroup, setFilterGroup] = useState("");
  const [filterTag, setFilterTag] = useState("");
  const [profile, setProfile] = useState<Profile | "all">("all");
  const [search, setSearch] = useState("");
  const [view, setView] = useView("hosts");
  const cards = view === "cards";
  const [sort, setSort] = useChoice("hosts.sort", ["name", "reverse", "address", "newest"] as const, "name");
  const [filters, setFilters] = useState(false);
  const [credential, setCredential] = useState("");
  const [hostKey, setHostKey] = useState("");
  const count = [filterGroup, filterTag, folder, credential, hostKey].filter(Boolean).length;
  const [testing, setTesting] = useState<Record<number, Test>>({});
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const [dialog, setDialog] = useState<"add" | "command" | null>(null);

  const load = useCallback(() => {
    setError("");
    setLoading(true);
    Promise.all([
      api<Host[]>("/hosts"),
      api<Group[]>("/groups"),
      api<Tag[]>("/tags"),
      can(user, "credentials") ? api<Credential[]>("/credentials") : [],
      api<Folder[]>("/folders"),
    ])
      .then(([h, g, t, c, f]) => {
        setHosts(h);
        setFolders(f);
        setSelected((ids) => ids.filter((id) => h.some((host) => host.id === id && host.credential_id)));
        setGroups(g);
        setTags(t);
        setCredentials(c);
      })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false));
  }, [user]);
  useEffect(load, [load]);

  const visible = useMemo(() => {
    const query = search.trim().toLowerCase();
    const included = new Set(paths.filter((f) => f.ancestors.includes(Number(folder))).map((f) => f.id));
    return hosts
      .filter(
        (h) =>
          (!folder || (folder === "none" ? !h.folder_id : included.has(h.folder_id ?? 0))) &&
          (profile === "all" || h.profile === profile) &&
          (!filterGroup || (filterGroup === "none" ? !h.group_id : String(h.group_id) === filterGroup)) &&
          (!filterTag || (filterTag === "none" ? !h.tags.length : h.tags.some((t) => String(t.id) === filterTag))) &&
          (!credential || !!h.credential_id === (credential === "set")) &&
          (!hostKey || !!h.host_key === (hostKey === "pinned")) &&
          `${h.name} ${h.username}@${h.address}:${h.port} ${h.group_name || ""} ${h.tags.map((t) => t.name).join(" ")}`
            .toLowerCase()
            .includes(query),
      )
      .sort((a, b) => {
        if (sort === "newest") return b.id - a.id;
        if (sort === "address") return a.address.localeCompare(b.address, undefined, { numeric: true });
        return a.name.localeCompare(b.name, undefined, { numeric: true }) * (sort === "reverse" ? -1 : 1);
      });
  }, [hosts, profile, filterGroup, filterTag, search, folder, paths, credential, hostKey, sort]);
  const page = usePagination("hosts", visible, [
    profile,
    filterGroup,
    filterTag,
    search,
    folder,
    credential,
    hostKey,
    sort,
  ]);
  const selectedHosts = hosts.filter((h) => selected.includes(h.id));
  const selectable = page.items.filter((h) => h.credential_id);
  const checked = selectable.filter((h) => selected.includes(h.id)).length;
  const trusted = hosts.filter((h) => h.profile === "trusted").length;
  const tabs = [
    { id: "all", icon: Server, label: "All hosts", count: hosts.length },
    { id: "trusted", icon: ShieldCheck, label: "Trusted", count: trusted },
    { id: "restricted", icon: LockKeyhole, label: "Restricted", count: hosts.length - trusted },
  ] as const;

  function reset() {
    setSearch("");
    setFolder("");
    setProfile("all");
    setFilterGroup("");
    setFilterTag("");
    setHostKey("");
    setCredential("");
  }

  async function test(h: Host) {
    const report = (result: Test) => setTesting((t) => ({ ...t, [h.id]: result }));
    report({ busy: true, message: "Testing…" });
    try {
      const r = await api<{ ok: boolean; latency_ms: number; error?: string }>(`/hosts/${h.id}/test`, {
        method: "POST",
      });
      report({ ok: r.ok, message: r.ok ? `Reachable · ${r.latency_ms} ms` : r.error || "Failed" });
      load();
    } catch (e) {
      report({ ok: false, message: e instanceof Error ? e.message : "Failed" });
    }
  }

  const addButton = (
    <Button onClick={() => setDialog("add")}>
      <Plus /> Add host
    </Button>
  );

  return (
    <section className="space-y-4 sm:space-y-6">
      <PageHeader
        title="Hosts"
        description={
          hosts.length
            ? `${hosts.filter((h) => h.host_key).length} with pinned keys · ${hosts.filter((h) => !h.credential_id).length} without credentials`
            : undefined
        }
      >
        <Button
          variant="outline"
          size="icon"
          aria-label="Refresh hosts"
          title="Refresh hosts"
          disabled={loading}
          onClick={load}
        >
          <RefreshCw className={loading ? "motion-safe:animate-spin" : ""} />
        </Button>
        <Button variant="outline" asChild>
          <Link href="/groups/">
            <FolderTree />
            Organize
          </Link>
        </Button>
        {isAdmin && hosts.length > 0 && addButton}
      </PageHeader>
      {error && (
        <p role="alert">
          {error}{" "}
          <button className="underline" onClick={load}>
            Try again
          </button>
        </p>
      )}
      {loading && !hosts.length && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading hosts…
        </p>
      )}
      {!loading && !error && !hosts.length && (
        <div className="flex flex-col-reverse items-center justify-between gap-6 rounded-xl border bg-card px-6 py-10 sm:flex-row sm:px-10 lg:px-12">
          <div className="max-w-sm text-center sm:text-left">
            <h2 className="text-2xl">{isAdmin ? "Connect your first host" : "No hosts yet"}</h2>
            <p className="mt-2 mb-6 text-sm leading-6 text-muted-foreground">
              {!isAdmin
                ? "Hosts will appear here after an administrator adds them."
                : "Enter the server address and username. Add an SSH key or password now, or complete the connection later."}
            </p>
            {isAdmin && addButton}
          </div>
          <Rack className="w-40 shrink-0 sm:w-56 xl:w-72" />
        </div>
      )}
      {hosts.length > 0 && (
        <>
          <div className="profile-switch" role="group" aria-label="Access profile">
            {tabs.map((tab) => (
              <button key={tab.id} aria-pressed={tab.id === profile} onClick={() => setProfile(tab.id)}>
                <tab.icon aria-hidden />
                <span>{tab.label}</span>
                <strong>{tab.count}</strong>
              </button>
            ))}
          </div>
          <div className="space-y-4">
            <div className="inventory-tools scroll-mt-20" ref={page.top}>
              <SearchBox
                label="Search hosts, addresses or tags"
                placeholder="Search name, IP or tag"
                value={search}
                onChange={setSearch}
              />
              <FilterToggle open={filters} count={count} toggle={() => setFilters(!filters)} />
              <select
                aria-label="Sort hosts"
                className="sm:ml-auto"
                value={sort}
                onChange={(e) => setSort(e.target.value)}
              >
                <option value="name">Name A–Z</option>
                <option value="reverse">Name Z–A</option>
                <option value="address">IP address</option>
                <option value="newest">Newest first</option>
              </select>
              <ViewSwitch view={view} onChange={setView} />
            </div>
            {filters && (
              <div className="filter-row">
                <select value={folder} onChange={(e) => setFolder(e.target.value)} aria-label="Filter by folder">
                  <option value="">All folders</option>
                  <option value="none">No folder</option>
                  {paths.map((f) => (
                    <option key={f.id} value={f.id}>
                      {f.path}
                    </option>
                  ))}
                </select>
                <select
                  value={filterGroup}
                  onChange={(e) => setFilterGroup(e.target.value)}
                  aria-label="Filter by group"
                >
                  <option value="">All groups</option>
                  <option value="none">Ungrouped</option>
                  {groups.map((g) => (
                    <option key={g.id} value={g.id}>
                      {g.name}
                    </option>
                  ))}
                </select>
                <select value={filterTag} onChange={(e) => setFilterTag(e.target.value)} aria-label="Filter by tag">
                  <option value="">All tags</option>
                  <option value="none">Untagged</option>
                  {tags.map((t) => (
                    <option key={t.id} value={t.id}>
                      {t.name}
                    </option>
                  ))}
                </select>
                <select
                  aria-label="Filter by credential"
                  value={credential}
                  onChange={(e) => setCredential(e.target.value)}
                >
                  <option value="">All credentials</option>
                  <option value="set">Configured</option>
                  <option value="missing">Missing credential</option>
                </select>
                <select aria-label="Filter by host key" value={hostKey} onChange={(e) => setHostKey(e.target.value)}>
                  <option value="">All host keys</option>
                  <option value="pinned">Pinned</option>
                  <option value="unseen">Unseen</option>
                </select>
              </div>
            )}
            {(count > 0 || search || profile !== "all") && visible.length > 0 && (
              <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                <span role="status">
                  Showing {visible.length} of {hosts.length} hosts
                </span>
                {!filters && (
                  <ActiveFilters
                    items={[
                      [
                        folder === "none" ? "No folder" : paths.find((f) => String(f.id) === folder)?.path,
                        () => setFolder(""),
                      ],
                      [
                        filterGroup === "none" ? "Ungrouped" : groups.find((g) => String(g.id) === filterGroup)?.name,
                        () => setFilterGroup(""),
                      ],
                      [
                        filterTag === "none" ? "Untagged" : tags.find((t) => String(t.id) === filterTag)?.name,
                        () => setFilterTag(""),
                      ],
                      [
                        credential && (credential === "set" ? "Configured" : "Missing credential"),
                        () => setCredential(""),
                      ],
                      [hostKey, () => setHostKey("")],
                    ]}
                  />
                )}
                <ClearFilters onClick={reset} />
              </div>
            )}
            {canOperate && selectedHosts.length > 0 && (
              <div className="sticky top-16 z-1 flex flex-wrap items-center gap-2 rounded-lg border border-input bg-muted p-2 pl-4 text-sm lg:top-2">
                <span className="mr-auto">
                  {selectedHosts.length} selected
                  {checked < selectedHosts.length && ` · ${selectedHosts.length - checked} hidden`}
                </span>
                <Button size="sm" onClick={() => setDialog("command")}>
                  <SquareTerminal /> Run command
                </Button>
                <Button variant="ghost" size="icon-sm" aria-label="Clear selection" onClick={() => setSelected([])}>
                  <X />
                </Button>
              </div>
            )}
            {visible.length === 0 ? (
              <EmptyState icon={SearchX} title="No matching hosts">
                <Button variant="outline" onClick={reset}>
                  Clear filters
                </Button>
              </EmptyState>
            ) : (
              <div className={cards ? "space-y-3" : "inventory overflow-hidden rounded-xl border bg-card"}>
                <div
                  className={cn(
                    "text-xs font-medium text-muted-foreground",
                    cards ? "flex items-center justify-between" : "host-row bg-muted/60",
                  )}
                >
                  <label className="flex items-center gap-3">
                    {canOperate && (
                      <input
                        type="checkbox"
                        aria-label="Select all visible hosts"
                        disabled={!selectable.length}
                        checked={!!selectable.length && checked === selectable.length}
                        ref={(el) => {
                          if (el) el.indeterminate = checked > 0 && checked < selectable.length;
                        }}
                        onChange={(e) =>
                          setSelected(
                            e.target.checked
                              ? [...new Set([...selected, ...selectable.map((h) => h.id)])]
                              : selected.filter((id) => !page.items.some((h) => h.id === id)),
                          )
                        }
                      />
                    )}
                    <span>{cards ? (canOperate ? "Select page" : "") : "Host"}</span>
                  </label>
                  {cards ? (
                    <span>
                      {page.items.length} of {visible.length} hosts
                    </span>
                  ) : (
                    <>
                      <span>Group / folder</span>
                      <span>Tags</span>
                      <span>Profile</span>
                      <span>Host key</span>
                      <span className="sr-only">Actions</span>
                    </>
                  )}
                </div>
                <ul aria-label="Hosts" className={cards ? "card-grid" : ""}>
                  {page.items.map((h) => (
                    <li
                      key={h.id}
                      className={
                        cards
                          ? "resource-card has-checked:border-primary/60 has-checked:bg-primary/5"
                          : "border-t transition-colors hover:bg-muted/70 has-checked:bg-primary/5"
                      }
                    >
                      <div className={cards ? "host-card text-sm" : "host-row text-sm"}>
                        <div className="flex min-w-0 items-center gap-4">
                          {canOperate && (
                            <input
                              type="checkbox"
                              aria-label={`Select ${h.name}`}
                              disabled={!h.credential_id}
                              checked={selected.includes(h.id)}
                              onChange={(e) =>
                                setSelected(
                                  e.target.checked ? [...selected, h.id] : selected.filter((id) => id !== h.id),
                                )
                              }
                            />
                          )}
                          <Link href={`/host/?id=${h.id}`} className="group flex min-w-0 items-center gap-3">
                            <span className={cards ? "resource-icon" : "host-icon resource-icon"}>
                              <Server />
                            </span>
                            <span className="min-w-0">
                              <span title={h.name} className="block truncate text-base font-semibold tracking-tight group-hover:text-primary">
                                {h.name}
                              </span>
                              <span className="mt-0.5 block font-mono text-xs text-muted-foreground [overflow-wrap:anywhere]">
                                {h.username}@{h.address}:{h.port}
                              </span>
                            </span>
                          </Link>
                        </div>
                        <span className="host-group text-[13px] text-secondary-foreground">
                          <span className="sr-only">Group </span>
                          {h.group_name || "Ungrouped"}
                          {h.folder_id && (
                            <span className="mt-1 flex min-w-0 items-center gap-1 text-xs text-muted-foreground">
                              <FolderOpen className="size-3.5" />
                              {paths.find((f) => f.id === h.folder_id)?.path}
                            </span>
                          )}
                        </span>
                        <div className="host-tags flex min-w-0 flex-wrap gap-1">
                          {h.tags.map((t) => (
                            <TagBadge key={t.id} tag={t} />
                          ))}
                          {!h.tags.length && <span className="text-muted-foreground">—</span>}
                        </div>
                        <ProfileLabel profile={h.profile} />
                        <span className="host-key inline-flex items-center gap-1.5 text-[13px] text-muted-foreground">
                          <Fingerprint className="size-4" />
                          <span className="sr-only">Host key </span>
                          {h.host_key ? "Pinned" : "Unseen"}
                        </span>
                        <div
                          className={
                            cards ? "host-actions resource-actions" : "host-actions flex items-center justify-end gap-1"
                          }
                        >
                          {h.credential_id ? (
                            <>
                              {isAdmin && (
                                <Button
                                  variant={cards ? "ghost" : "outline"}
                                  size="sm"
                                  disabled={h.profile !== "trusted"}
                                  className="disabled:pointer-events-auto disabled:cursor-not-allowed"
                                  aria-label={`Open SSH terminal on ${h.name}`}
                                  title={h.profile === "trusted" ? "Open terminal" : "Terminal requires a trusted host"}
                                  onClick={() => setActive({ host: h, tool: "ssh" })}
                                >
                                  <SquareTerminal className="size-4" />
                                  SSH
                                </Button>
                              )}
                              <Button
                                variant={cards ? "ghost" : "outline"}
                                size="sm"
                                aria-label={`Open SFTP on ${h.name}`}
                                onClick={() => setActive({ host: h, tool: "files" })}
                              >
                                <FolderOpen className="size-4" />
                                SFTP
                              </Button>
                              {isAdmin && (
                                <Button
                                  variant="ghost"
                                  size="icon-sm"
                                  title="Test connection"
                                  onClick={() => test(h)}
                                  disabled={testing[h.id]?.busy}
                                  aria-label={`Test connection to ${h.name}`}
                                >
                                  <Activity />
                                </Button>
                              )}
                            </>
                          ) : isAdmin ? (
                            <Button variant="outline" size="sm" onClick={() => setActive({ host: h, tool: "edit" })}>
                              Set credential
                            </Button>
                          ) : (
                            <span className="text-xs text-muted-foreground">No credential</span>
                          )}
                          {isAdmin && (
                            <Button
                              variant="ghost"
                              size="icon-sm"
                              title="Edit host"
                              aria-label={`Edit ${h.name}`}
                              onClick={() => setActive({ host: h, tool: "edit" })}
                            >
                              <Pencil />
                            </Button>
                          )}
                        </div>
                      </div>
                      {testing[h.id] && (
                        <p
                          role="status"
                          className={cn(
                            "px-4 pb-3 text-right text-xs",
                            testing[h.id].busy
                              ? "text-muted-foreground"
                              : testing[h.id].ok
                                ? "text-success"
                                : "text-destructive",
                          )}
                        >
                          {testing[h.id].message}
                        </p>
                      )}
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {page.pager}
          </div>
        </>
      )}
      {active?.tool === "files" && (
        <Dialog title={`SFTP · ${active.host.name}`} className="max-w-6xl" onDismiss={() => setActive(null)}>
          <FileBrowser hostId={active.host.id} isAdmin={canOperate} />
        </Dialog>
      )}
      {isAdmin && active?.tool === "ssh" && (
        <Dialog resizable title={`SSH · ${active.host.name}`} onDismiss={() => setActive(null)}>
          <Terminal hostId={active.host.id} />
        </Dialog>
      )}
      {isAdmin && (dialog === "add" || active?.tool === "edit") && (
        <Dialog
          title={active ? "Edit host" : "Add host"}
          className="max-w-2xl"
          onDismiss={() => {
            setActive(null);
            setDialog(null);
          }}
        >
          <HostForm
            host={active?.host}
            reload={load}
            folders={folders}
            initialFolder={folder}
            credentials={credentials}
            groups={groups}
            tags={tags}
            onCreated={() => {
              setDialog(null);
              setActive(null);
              setTesting({});
              reset();
              load();
            }}
          />
        </Dialog>
      )}
      {canOperate && dialog === "command" && (
        <Dialog title="Run command" className="max-w-2xl" onDismiss={() => setDialog(null)}>
          <p className="mb-4 max-h-32 overflow-auto text-sm text-secondary-foreground">
            {selectedHosts.map((h) => h.name).join(", ")}
          </p>
          <ExecPanel selected={selectedHosts} />
        </Dialog>
      )}
    </section>
  );
}
