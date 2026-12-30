"use client";

import { useCallback, useEffect, useState } from "react";
import { Pencil, Plus, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, type MonitorDatabase } from "@/lib/api";

const ENGINES = { postgres: { label: "PostgreSQL", port: 5432 }, mysql: { label: "MySQL or MariaDB", port: 3306 } };

function DatabaseDialog({ targetId, initial, secure, onSaved, onDismiss }: {
  targetId: number;
  initial: MonitorDatabase | null;
  secure: boolean;
  onSaved: () => void;
  onDismiss: () => void;
}) {
  const [engine, setEngine] = useState(initial?.engine ?? "postgres");
  const [tls, setTls] = useState(initial?.tls ?? false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  async function submit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const text = (name: string) => String(new FormData(e.currentTarget).get(name) ?? "");
    const body = {
      name: text("name") || initial?.name, engine, host: text("host"), port: Number(text("port")) || 0,
      username: text("username"), password: text("password"), dbname: text("dbname"), tls,
    };
    setSaving(true);
    setError("");
    try {
      await api(`/monitoring/targets/${targetId}/databases${initial ? `/${initial.id}` : ""}`, { method: initial ? "PUT" : "POST", body });
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save the database");
      setSaving(false);
    }
  }

  return (
    <Dialog title={initial ? `Edit database ${initial.name}` : "Add database"} onDismiss={onDismiss}>
      <form onSubmit={submit} className="space-y-4">
        {!initial && (
          <div className="space-y-1">
            <Label htmlFor="db-name">Name</Label>
            <Input id="db-name" name="name" required maxLength={60} pattern="[A-Za-z0-9][A-Za-z0-9._\-]*" placeholder="orders" />
          </div>
        )}
        <div className="space-y-1">
          <Label htmlFor="db-engine">Type</Label>
          <select
            id="db-engine"
            className="h-10 w-full rounded-md border bg-background px-3 text-sm"
            value={engine}
            onChange={(e) => setEngine(e.target.value as MonitorDatabase["engine"])}
          >
            {Object.entries(ENGINES).map(([id, { label }]) => (
              <option key={id} value={id}>{label}</option>
            ))}
          </select>
        </div>
        <div className="grid gap-4 sm:grid-cols-[1fr_8rem]">
          <div className="space-y-1">
            <Label htmlFor="db-host">Address, as seen from the host</Label>
            <Input id="db-host" name="host" placeholder="127.0.0.1" defaultValue={initial?.host} aria-describedby="db-host-help" />
          </div>
          <div className="space-y-1">
            <Label htmlFor="db-port">Port</Label>
            <Input id="db-port" name="port" type="number" min={1} max={65535} placeholder={String(ENGINES[engine].port)} defaultValue={initial?.port} />
          </div>
        </div>
        <p id="db-host-help" className="text-xs leading-5 text-muted-foreground">
          For a database in a container use the port published on the host. A path is a Unix socket.
        </p>
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="db-user">User</Label>
            <Input id="db-user" name="username" required autoComplete="off" defaultValue={initial?.username} aria-describedby="db-user-help" />
          </div>
          <div className="space-y-1">
            <Label htmlFor="db-pass">Password (encrypted)</Label>
            <Input
              id="db-pass"
              name="password"
              type="password"
              autoComplete="new-password"
              disabled={!secure}
              placeholder={initial?.password_set ? "Unchanged" : ""}
            />
          </div>
        </div>
        <p id="db-user-help" className="text-xs leading-5 text-muted-foreground">
          Use a user made for monitoring, with no rights on your data: reading the state needs none.
        </p>
        <div className="space-y-1">
          <Label htmlFor="db-db">Database to connect to (optional)</Label>
          <Input id="db-db" name="dbname" placeholder={engine === "postgres" ? "postgres" : ""} defaultValue={initial?.dbname} />
        </div>
        <label className="flex items-start gap-2 text-sm">
          <input type="checkbox" className="mt-0.5" checked={tls} onChange={(e) => setTls(e.target.checked)} />
          <span>
            Require TLS with a valid certificate
            <span className="block text-xs leading-5 text-muted-foreground">
              Turn it on for a database on another machine. Otherwise TLS is used only when the database offers it.
            </span>
          </span>
        </label>
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onDismiss}>Cancel</Button>
          <Button type="submit" disabled={saving}>{initial ? "Save" : "Add database"}</Button>
        </div>
      </form>
    </Dialog>
  );
}

/** The databases that the agent of a host asks for their state. Only administrators see it. */
export function DatabasesPanel({ targetId, oldAgent, onChanged }: { targetId: number; oldAgent: boolean; onChanged: () => void }) {
  const [data, setData] = useState<{ databases: MonitorDatabase[]; secure: boolean } | null>(null);
  const [editing, setEditing] = useState<MonitorDatabase | null | undefined>(undefined);
  const [error, setError] = useState("");

  const load = useCallback(
    () =>
      api<{ databases: MonitorDatabase[]; secure: boolean }>(`/monitoring/targets/${targetId}/databases`).then(setData, (err) =>
        setError(err instanceof Error ? err.message : "Could not load the databases"),
      ),
    [targetId],
  );
  useEffect(() => {
    load();
  }, [load]);

  async function remove(d: MonitorDatabase) {
    if (!window.confirm(`Stop monitoring database "${d.name}"?`)) return;
    setError("");
    try {
      await api(`/monitoring/targets/${targetId}/databases/${d.id}`, { method: "DELETE" });
      await load();
      onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not remove the database");
    }
  }

  return (
    <section aria-label="Databases" className="space-y-3 border-t pt-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-sm font-semibold">Databases</h2>
        <Button type="button" size="sm" variant="outline" disabled={!data} onClick={() => setEditing(null)}>
          <Plus /> Add database
        </Button>
      </div>
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      {data && !data.secure && (
        <p className="text-sm text-amber-300">
          The agent of this host reaches OpsGate over plain http, so database passwords are not sent to it. Give the host the
          https address of OpsGate, then run a new install command.
        </p>
      )}
      {oldAgent && !!data?.databases.length && (
        <p className="text-sm text-amber-300">The agent of this host is too old to read databases: run a new install command.</p>
      )}
      {data?.databases.length === 0 && (
        <p className="text-sm text-secondary-foreground">
          Add a PostgreSQL, MySQL or MariaDB server to watch its availability, connections and replication.
        </p>
      )}
      {!!data?.databases.length && (
        <Table aria-label="Databases">
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Type</TableHead>
              <TableHead>Address</TableHead>
              <TableHead>User</TableHead>
              <TableHead>Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {data.databases.map((d) => (
              <TableRow key={d.id}>
                <TableCell data-label="Name" className="font-medium">{d.name}</TableCell>
                <TableCell data-label="Type">{ENGINES[d.engine].label}</TableCell>
                <TableCell data-label="Address" className="font-mono text-xs break-all">
                  {d.host.startsWith("/") ? d.host : `${d.host}:${d.port}`}
                </TableCell>
                <TableCell data-label="User">{d.username}</TableCell>
                <TableCell data-label="Actions">
                  <span className="flex gap-1">
                    <Button type="button" size="sm" variant="ghost" aria-label={`Edit database ${d.name}`} onClick={() => setEditing(d)}>
                      <Pencil />
                    </Button>
                    <Button type="button" size="sm" variant="ghost" aria-label={`Remove database ${d.name}`} onClick={() => remove(d)}>
                      <Trash2 />
                    </Button>
                  </span>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      {editing !== undefined && data && (
        <DatabaseDialog
          targetId={targetId}
          initial={editing}
          secure={data.secure}
          onDismiss={() => setEditing(undefined)}
          onSaved={() => {
            setEditing(undefined);
            load();
            onChanged();
          }}
        />
      )}
    </section>
  );
}
