"use client";

import { useCallback, useEffect, useState, type FormEvent } from "react";
import { FolderTree, Plus, Trash2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState } from "@/components/ui/page";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { AccessLimits, describeAccess } from "@/components/access-limits";
import { GroupTutorial } from "@/components/group-tutorial";
import {
  api,
  type Folder,
  type Realm,
  type RealmDetection,
  type RealmGroup,
  type RealmLookup,
  type RealmMapping,
  type Role,
} from "@/lib/api";

const ROLE_LABEL: Record<Role, string> = {
  admin: "Admin",
  operator: "Operator",
  readonly: "Read-only",
};

function RoleSelect(props: {
  value: Role;
  onChange: (r: Role) => void;
  id?: string;
}) {
  return (
    <select
      id={props.id}
      value={props.value}
      onChange={(e) => props.onChange(e.target.value as Role)}
      className="w-full"
    >
      {(Object.keys(ROLE_LABEL) as Role[]).map((r) => (
        <option key={r} value={r} className="bg-background">
          {ROLE_LABEL[r]}
        </option>
      ))}
    </select>
  );
}

// People sign in with their company account; the groups they are in give them a role here. Nothing is written to the directory.
export function DirectorySection() {
  const [realms, setRealms] = useState<Realm[]>();
  const [error, setError] = useState("");
  const [adding, setAdding] = useState(false);
  const [mapping, setMapping] = useState<number | null>(null);
  const load = useCallback(() => {
    api<Realm[]>("/realms")
      .then((r) => {
        setRealms(r);
        setError("");
      })
      .catch((e) => setError(e.message));
  }, []);
  useEffect(load, [load]);

  async function act(p: () => Promise<unknown>) {
    try {
      await p();
      load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed");
    }
  }
  const current = realms?.find((r) => r.id === mapping);
  return (
    <section className="space-y-4 border-t pt-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-xl">Directory sign-in</h2>
          <p className="text-sm text-muted-foreground">
            Active Directory or LDAP: people sign in with their company account
            and the groups they belong to give them a role. Local accounts keep
            working.
          </p>
        </div>
        <Button variant="outline" onClick={() => setAdding(true)}>
          <Plus /> Add directory
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      {realms?.length === 0 && (
        <EmptyState icon={FolderTree} title="No directory connected" />
      )}
      {realms?.map((r) => (
        <article
          key={r.id}
          className="space-y-3 rounded-xl border bg-card p-4 text-sm"
        >
          <div className="flex flex-wrap items-center gap-2">
            <FolderTree className="text-muted-foreground" />
            <h3 className="font-semibold">{r.name}</h3>
            <Badge variant={r.enabled ? "default" : "secondary"}>
              {r.enabled ? "enabled" : "disabled"}
            </Badge>
            <span className="font-mono text-xs text-muted-foreground">
              {r.url}
            </span>
            <span className="ml-auto text-xs text-muted-foreground">
              {r.users} {r.users === 1 ? "person" : "people"} signed in ·{" "}
              {r.mappings.length}{" "}
              {r.mappings.length === 1 ? "group" : "groups"} mapped
            </span>
          </div>
          {r.mappings.length === 0 && r.enabled && (
            <p className="text-warning">
              No group is mapped yet: nobody can sign in with this directory.
            </p>
          )}
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="outline" onClick={() => setMapping(r.id)}>
              Groups and roles
            </Button>
            <Button
              size="sm"
              variant="ghost"
              onClick={() =>
                act(() =>
                  api(`/realms/${r.id}`, {
                    method: "PATCH",
                    body: { enabled: !r.enabled },
                  }),
                )
              }
            >
              {r.enabled ? "Disable" : "Enable"}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              aria-label={`Delete ${r.name}`}
              disabled={r.users > 0}
              title={
                r.users > 0
                  ? "People have signed in with it: disable it instead"
                  : "Delete"
              }
              onClick={() =>
                confirm(`Delete the directory ${r.name}?`) &&
                act(() => api(`/realms/${r.id}`, { method: "DELETE" }))
              }
            >
              <Trash2 className="size-4" />
            </Button>
          </div>
        </article>
      ))}
      {adding && (
        <AddDialog
          close={() => setAdding(false)}
          done={(id) => {
            setAdding(false);
            setMapping(id); // without a mapped group nobody can sign in: go straight there
            load();
          }}
        />
      )}
      {current && (
        <MappingsDialog
          realm={current}
          close={() => setMapping(null)}
          done={() => {
            setMapping(null);
            load();
          }}
        />
      )}
    </section>
  );
}

// One question first (which server?); OpsGate reads the rest from it, and what it found stays editable.
function AddDialog({
  close,
  done,
}: {
  close: () => void;
  done: (id: number) => void;
}) {
  const [step, setStep] = useState<"server" | "found" | "manual">("server");
  const [found, setFound] = useState<RealmDetection>();
  const [v, setV] = useState({ url: "", kind: "ad", name: "", base_dn: "" });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const kerberos = v.url.trim().startsWith("krb5://");
  async function detect() {
    const d = await api<RealmDetection>("/realms/detect", {
      method: "POST",
      body: { host: v.url },
    });
    setFound(d);
    setV({
      url: d.url,
      kind: d.kind,
      name: d.domain.split(".")[0],
      base_dn: d.base_dns[0] ?? "",
    });
    setStep("found");
  }
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    setBusy(true);
    setError("");
    try {
      if (step === "server") {
        await detect();
        return;
      }
      const realm = await api<Realm>("/realms", {
        method: "POST",
        body: {
          ...v,
          bind_dn: f.get("bind_dn"),
          bind_password: f.get("bind_password"),
          fingerprint: f.get("fingerprint") ?? "",
          nested: f.get("nested") === "on",
        },
      });
      done(realm.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed");
    } finally {
      setBusy(false);
    }
  }
  return (
    <Dialog title="Add directory" onDismiss={() => !busy && close()}>
      <form onSubmit={submit} className="grid gap-4">
        <p className="text-sm text-muted-foreground">
          OpsGate signs in with a read-only service account, finds the person
          and checks their password by signing in as them. The connection is
          always encrypted: with the server certificate, which is pinned, or
          with Kerberos when Active Directory has none.
        </p>
        <div className="space-y-2">
          <Label htmlFor="d-url">Server or domain</Label>
          <Input
            data-initial-focus
            id="d-url"
            required
            disabled={busy}
            value={v.url}
            placeholder={
              step === "manual"
                ? "ldaps://dc1.corp.example.com"
                : "dc1.corp.example.com or corp.example.com"
            }
            autoComplete="off"
            onChange={(e) => {
              setV({ ...v, url: e.target.value });
              if (step === "found") setStep("server"); // what was found belongs to the previous server
            }}
          />
        </div>
        {step === "found" && found && (
          <div role="status" className="rounded-lg border p-3 text-sm">
            <p>
              Found{" "}
              <strong>
                {found.kind === "ad" ? "Active Directory" : "LDAP server"}
                {found.domain && ` · ${found.domain}`}
              </strong>
            </p>
            {found.fingerprint ? (
              <p className="break-all font-mono text-xs text-muted-foreground">
                Certificate SHA-256 {found.fingerprint}
              </p>
            ) : (
              <p className="text-xs text-muted-foreground">
                No certificate on the server: the connection will be encrypted
                with Kerberos.
              </p>
            )}
          </div>
        )}
        {step !== "server" && (
          <>
            <div className="space-y-2">
              <Label htmlFor="d-bind">
                {kerberos
                  ? "Service account (name or user@domain)"
                  : v.kind === "ad"
                    ? "Service account (name, user@domain or DN)"
                    : "Service account (DN)"}
              </Label>
              <Input
                id="d-bind"
                name="bind_dn"
                required
                placeholder={
                  v.kind === "ad" ? "svc-opsgate" : "uid=svc-opsgate,dc=example,dc=com"
                }
                autoComplete="off"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="d-pass">Service account password</Label>
              <Input
                id="d-pass"
                name="bind_password"
                type="password"
                required
                autoComplete="new-password"
              />
            </div>
            <details
              className="text-sm"
              open={step === "manual" || !found?.domain}
            >
              <summary className="cursor-pointer">Settings</summary>
              <div className="mt-3 grid gap-4">
                <div className="space-y-2">
                  <Label htmlFor="d-kind">Type</Label>
                  <select
                    id="d-kind"
                    value={v.kind}
                    onChange={(e) => setV({ ...v, kind: e.target.value })}
                    className="w-full"
                  >
                    <option value="ad" className="bg-background">
                      Active Directory
                    </option>
                    <option value="ldap" className="bg-background">
                      Other LDAP (OpenLDAP, FreeIPA…)
                    </option>
                  </select>
                </div>
                <div className="space-y-2">
                  <Label htmlFor="d-name">Name</Label>
                  <Input
                    id="d-name"
                    value={v.name}
                    onChange={(e) => setV({ ...v, name: e.target.value })}
                    placeholder="corp"
                    autoComplete="off"
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="d-base">Search base (DN)</Label>
                  <Input
                    id="d-base"
                    list="d-bases"
                    value={v.base_dn}
                    onChange={(e) => setV({ ...v, base_dn: e.target.value })}
                    placeholder="DC=corp,DC=example,DC=com"
                    autoComplete="off"
                  />
                  <datalist id="d-bases">
                    {found?.base_dns.map((dn) => <option key={dn} value={dn} />)}
                  </datalist>
                </div>
                {!kerberos && (
                  <div className="space-y-2">
                    <Label htmlFor="d-fp">
                      Certificate fingerprint (optional SHA-256)
                    </Label>
                    <Input
                      id="d-fp"
                      name="fingerprint"
                      placeholder="Empty: pin the certificate the server shows now"
                      autoComplete="off"
                    />
                  </div>
                )}
                {v.kind === "ad" && (
                  <label className="flex items-center gap-2 text-sm">
                    <input type="checkbox" name="nested" /> Count groups inside
                    groups (nested membership)
                  </label>
                )}
              </div>
            </details>
          </>
        )}
        {error && <p role="alert">{error}</p>}
        <Button type="submit" disabled={busy}>
          {step === "server"
            ? busy
              ? "Looking…"
              : "Detect"
            : busy
              ? "Connecting…"
              : "Connect directory"}
        </Button>
        {step === "server" && (
          <Button
            type="button"
            variant="ghost"
            disabled={busy}
            onClick={() => {
              setError("");
              setFound(undefined);
              setStep("manual");
            }}
          >
            Enter the settings by hand
          </Button>
        )}
      </form>
    </Dialog>
  );
}

// Which group gives which role, and what its members reach. The highest role of all a person's groups wins, with the
// limits of the groups that give it. No group, no access.
function MappingsDialog({
  realm,
  close,
  done,
}: {
  realm: Realm;
  close: () => void;
  done: () => void;
}) {
  const [rows, setRows] = useState<RealmMapping[]>(realm.mappings);
  const [folders, setFolders] = useState<Folder[]>([]);
  const [q, setQ] = useState("");
  const [found, setFound] = useState<RealmGroup[]>();
  const [login, setLogin] = useState("");
  const [who, setWho] = useState<RealmLookup | string>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const base = `/realms/${realm.id}`;
  useEffect(() => {
    api<Folder[]>("/folders")
      .then(setFolders)
      .catch((e) => setError(e.message));
  }, []);
  async function search() {
    setError("");
    try {
      setFound(await api<RealmGroup[]>(`${base}/groups?q=${encodeURIComponent(q)}`));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Search failed");
    }
  }
  async function save() {
    setBusy(true);
    setError("");
    try {
      await api(`${base}/mappings`, {
        method: "PUT",
        body: { mappings: rows },
      });
      done();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed");
    } finally {
      setBusy(false);
    }
  }
  async function test() {
    setWho(undefined);
    try {
      setWho(await api<RealmLookup>(`${base}/lookup`, { method: "POST", body: { login } }));
    } catch (e) {
      setWho(e instanceof Error ? e.message : "Lookup failed");
    }
  }
  const add = (dn: string) =>
    setRows((r) =>
      r.some((m) => m.group_dn.toLowerCase() === dn.toLowerCase())
        ? r
        : [...r, { group_dn: dn, role: "readonly", folder_ids: null, sections: null }],
    );
  return (
    <Dialog
      title={`Groups and roles · ${realm.name}`}
      className="max-w-3xl"
      onDismiss={() => !busy && close()}
    >
      <div className="space-y-5">
        <GroupTutorial open={realm.mappings.length === 0} />
        <div className="space-y-2">
          <Label htmlFor="g-q">Find a group</Label>
          <div className="flex gap-2">
            <Input
              data-initial-focus
              id="g-q"
              value={q}
              placeholder="Part of the group name"
              onChange={(e) => setQ(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  search();
                }
              }}
            />
            <Button type="button" variant="outline" onClick={search}>
              Search
            </Button>
          </div>
          {found && (
            <ul className="max-h-40 overflow-auto rounded-lg border text-sm">
              {found.length === 0 && (
                <li className="p-2 text-muted-foreground">No group found</li>
              )}
              {found.map((g) => (
                <li key={g.dn}>
                  <button
                    type="button"
                    className="block w-full px-3 py-1.5 text-left hover:bg-muted"
                    onClick={() => add(g.dn)}
                  >
                    <strong>{g.name}</strong>{" "}
                    <span className="font-mono text-xs text-muted-foreground">
                      {g.dn}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="space-y-2">
          <h3 className="text-sm font-medium">Mapped groups</h3>
          {rows.length === 0 && (
            <p className="text-sm text-muted-foreground">
              None yet. Pick a group above and choose its role.
            </p>
          )}
          {rows.map((m, i) => (
            <div key={m.group_dn} className="space-y-2 border-b pb-3 last:border-0">
              <div className="flex items-center gap-2">
                <span
                  className="min-w-0 flex-1 truncate font-mono text-xs"
                  title={m.group_dn}
                >
                  {m.group_dn}
                </span>
                <div className="w-36">
                  <RoleSelect
                    value={m.role}
                    onChange={(role) =>
                      setRows((r) =>
                        r.map((x, j) =>
                          j === i ? { ...x, role, ...(role === "admin" && { folder_ids: null, sections: null }) } : x,
                        ),
                      )
                    }
                  />
                </div>
                <Button
                  type="button"
                  size="icon-sm"
                  variant="ghost"
                  aria-label="Remove mapping"
                  onClick={() => setRows((r) => r.filter((_, j) => j !== i))}
                >
                  <Trash2 className="size-4" />
                </Button>
              </div>
              {m.role !== "admin" && (
                <AccessLimits
                  value={m}
                  folders={folders}
                  onChange={(access) => setRows((r) => r.map((x, j) => (j === i ? { ...x, ...access } : x)))}
                />
              )}
            </div>
          ))}
          {rows.length > 0 && (
            <p className="text-xs text-muted-foreground">
              Administrators have no limits. Who is in several groups gets the highest role, with the limits of the
              groups that give it. Saving applies to people who are already signed in.
            </p>
          )}
        </div>
        <div className="space-y-2">
          <Label htmlFor="g-login">Check a person (no password needed)</Label>
          <div className="flex gap-2">
            <Input
              id="g-login"
              value={login}
              placeholder="sAMAccountName, UPN or email"
              onChange={(e) => setLogin(e.target.value)}
            />
            <Button
              type="button"
              variant="outline"
              disabled={!login}
              onClick={test}
            >
              Check
            </Button>
          </div>
          <p className="text-xs text-muted-foreground">
            Uses the saved mappings: save first if you changed them.
          </p>
          {typeof who === "string" && <p role="alert">{who}</p>}
          {who && typeof who !== "string" && (
            <p className="text-sm" role="status">
              {who.login}:{" "}
              {who.mapped
                ? `would sign in as ${ROLE_LABEL[who.role as Role]}, ${describeAccess(who)}`
                : "is in no mapped group, so cannot sign in"}{" "}
              ({who.groups.length} {who.groups.length === 1 ? "group" : "groups"})
            </p>
          )}
        </div>
        {error && <p role="alert">{error}</p>}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" disabled={busy} onClick={close}>
            Cancel
          </Button>
          <Button type="button" disabled={busy} onClick={save}>
            {busy ? "Saving…" : "Save"}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
