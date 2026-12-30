"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { Plus, KeyRound } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState, PageHeader } from "@/components/ui/page";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, type Credential } from "@/lib/api";
import { useUser } from "@/lib/user-context";

export default function CredentialsPage() {
  const isAdmin = useUser().role === "admin";
  const [items, setItems] = useState<Credential[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [adding, setAdding] = useState(false);
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState("");
  const [kind, setKind] = useState<Credential["kind"]>("password");
  const [username, setUsername] = useState("");
  const [secret, setSecret] = useState("");
  const [passphrase, setPassphrase] = useState("");

  const load = useCallback(() => {
    api<Credential[]>("/credentials")
      .then((list) => {
        setItems(list);
        setError("");
      })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false));
  }, []);
  useEffect(load, [load]);

  async function add(e: React.FormEvent) {
    e.preventDefault();
    setFormError("");
    setBusy(true);
    try {
      await api("/credentials", {
        method: "POST",
        body: { name, kind, username, secret, ...(kind === "ssh_key" && passphrase ? { passphrase } : {}) },
      });
      setName("");
      setKind("password");
      setUsername("");
      setSecret(""); // il segreto non resta in memoria nella pagina
      setPassphrase("");
      setSaved(true);
      setAdding(false);
      load();
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "Failed");
    } finally {
      setBusy(false);
    }
  }

  async function remove(c: Credential) {
    if (!confirm(`Delete credential "${c.name}"?`)) return;
    setSaved(false);
    try {
      await api(`/credentials/${c.id}`, { method: "DELETE" });
      load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed");
    }
  }

  return (
    <section className="space-y-6">
      <PageHeader title="Credentials" description="SSH keys and passwords used to connect to hosts">
        {isAdmin && (
          <Button onClick={() => setAdding(true)}>
            <Plus /> Add credential
          </Button>
        )}
      </PageHeader>
      {saved && (
        <p role="status" className="text-sm text-secondary-foreground">
          Credential saved.{" "}
          <Link className="text-primary underline" href="/hosts/">
            Go to Hosts
          </Link>{" "}
          to connect a server.
        </p>
      )}
      {loading && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading credentials…
        </p>
      )}
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      {items.length > 0 ? (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Username</TableHead>
              <TableHead>Type</TableHead>
              <TableHead>Hosts</TableHead>
              <TableHead>Created</TableHead>
              {isAdmin && (
                <TableHead>
                  <span className="sr-only">Actions</span>
                </TableHead>
              )}
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((c) => (
              <TableRow key={c.id}>
                <TableCell data-label="Name" className="font-semibold">{c.name}</TableCell>
                <TableCell data-label="Username" className="font-mono text-[13px]">
                  {c.username || "—"}
                </TableCell>
                <TableCell data-label="Type">
                  <span className="inline-flex items-center gap-1.5">
                    {c.kind === "ssh_key" ? "SSH key" : "Password"}
                    {c.has_passphrase && <Badge variant="secondary">Passphrase</Badge>}
                  </span>
                </TableCell>
                <TableCell data-label="Hosts">{c.host_count ?? 0}</TableCell>
                <TableCell data-label="Created">{new Date(c.created_at).toLocaleString()}</TableCell>
                {isAdmin && (
                  <TableCell className="text-right">
                    <Button variant="ghost" size="sm" onClick={() => remove(c)}>
                      Delete
                    </Button>
                  </TableCell>
                )}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      ) : (
        !loading && !error && <EmptyState icon={KeyRound} title="No credentials saved" />
      )}
      {isAdmin && adding && (
        <Dialog
          title="Add credential"
          onDismiss={() => {
            if (busy) return;
            setAdding(false);
            setFormError("");
            setName("");
            setKind("password");
            setUsername("");
            setSecret("");
            setPassphrase("");
          }}
        >
          <form onSubmit={add} className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="name">Name</Label>
              <Input
                data-initial-focus
                id="name"
                required
                maxLength={100}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="kind">Type</Label>
              <select
                id="kind"
                value={kind}
                onChange={(e) => {
                  setSecret("");
                  setPassphrase("");
                  setKind(e.target.value as Credential["kind"]);
                }}
                className="w-full"
              >
                <option value="password" className="bg-background">
                  Password
                </option>
                <option value="ssh_key" className="bg-background">
                  SSH private key
                </option>
              </select>
            </div>
            <div className="space-y-2 sm:col-span-2">
              <Label htmlFor="cred-user">SSH username</Label>
              <Input
                id="cred-user"
                required
                autoComplete="off"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="root, ubuntu, ops"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
              />
            </div>
            <div className="space-y-2 sm:col-span-2">
              <Label htmlFor="secret">{kind === "ssh_key" ? "Private key (PEM)" : "Password"}</Label>
              {kind === "ssh_key" ? (
                <textarea
                  id="secret"
                  required
                  rows={6}
                  value={secret}
                  onChange={(e) => setSecret(e.target.value)}
                  className="font-mono"
                  autoComplete="off"
                  spellCheck={false}
                />
              ) : (
                <Input
                  id="secret"
                  type="password"
                  required
                  autoComplete="new-password"
                  value={secret}
                  onChange={(e) => setSecret(e.target.value)}
                />
              )}
              <p className="text-xs text-muted-foreground">
                Stored encrypted. It cannot be read back from the interface.
              </p>
            </div>
            {kind === "ssh_key" && (
              <div className="space-y-2 sm:col-span-2">
                <Label htmlFor="passphrase">Key passphrase (optional)</Label>
                <Input
                  id="passphrase"
                  type="password"
                  autoComplete="new-password"
                  placeholder="Leave empty for unencrypted keys"
                  value={passphrase}
                  onChange={(e) => setPassphrase(e.target.value)}
                />
              </div>
            )}
            <div className="space-y-3 sm:col-span-2">
              {formError && <p role="alert">{formError}</p>}
              <Button type="submit" disabled={busy}>
                Save
              </Button>
            </div>
          </form>
        </Dialog>
      )}
    </section>
  );
}
