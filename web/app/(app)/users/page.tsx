"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Badge } from "@/components/ui/badge";
import { Plus, Users } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState, PageHeader } from "@/components/ui/page";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { describeAccess } from "@/components/access-limits";
import { DirectorySection } from "@/components/directory";
import { api, type Role, type User } from "@/lib/api";
import { useUser } from "@/lib/user-context";

export default function UsersPage() {
  const router = useRouter();
  const isAdmin = useUser().role === "admin";
  const [items, setItems] = useState<User[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [adding, setAdding] = useState(false);
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState<Role>("readonly");
  const [resetting, setResetting] = useState<User | null>(null);
  const [newPassword, setNewPassword] = useState("");

  const load = useCallback(() => {
    api<User[]>("/users")
      .then((list) => {
        setItems(list);
        setError("");
      })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false));
  }, []);
  useEffect(() => {
    if (!isAdmin) router.replace("/hosts/");
    else load();
  }, [isAdmin, load, router]);

  async function patch(u: User, body: { role?: Role; active?: boolean }) {
    try {
      await api(`/users/${u.id}`, { method: "PATCH", body });
      load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed");
    }
  }

  async function reset(e: React.FormEvent) {
    e.preventDefault();
    if (!resetting) return;
    setFormError("");
    setBusy(true);
    try {
      await api(`/users/${resetting.id}/password`, { method: "POST", body: { password: newPassword } });
      setResetting(null);
      setNewPassword("");
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "Failed");
    } finally {
      setBusy(false);
    }
  }

  async function add(e: React.FormEvent) {
    e.preventDefault();
    setFormError("");
    setBusy(true);
    try {
      await api("/users", { method: "POST", body: { email, password, role } });
      setEmail("");
      setPassword("");
      setRole("readonly");
      setAdding(false);
      load();
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "Failed");
    } finally {
      setBusy(false);
    }
  }

  if (!isAdmin) return null;
  return (
    <section className="space-y-6">
      <PageHeader title="Users" description="Console access, roles and directory sign-in">
        <Button onClick={() => setAdding(true)}>
          <Plus /> Add user
        </Button>
      </PageHeader>
      {loading && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading users…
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
              <TableHead>Email</TableHead>
              <TableHead>Role</TableHead>
              <TableHead>Sign-in</TableHead>
              <TableHead>Created</TableHead>
              <TableHead className="w-0" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((u) => (
              <TableRow key={u.id}>
                <TableCell data-label="Email" className="font-semibold">{u.email}</TableCell>
                <TableCell data-label="Role">
                  {u.realm_id === null ? (
                    <select
                      aria-label={`Role of ${u.email}`}
                      value={u.role}
                      onChange={(e) => patch(u, { role: e.target.value as Role })}
                    >
                      <option value="admin" className="bg-background">Admin</option>
                      <option value="operator" className="bg-background">Operator</option>
                      <option value="readonly" className="bg-background">Read-only</option>
                    </select>
                  ) : (
                    <Badge variant={u.role === "admin" ? "default" : "secondary"} title="Decided by the directory groups">
                      {u.role === "readonly" ? "read-only" : u.role}
                    </Badge>
                  )}
                </TableCell>
                <TableCell data-label="Sign-in">
                  <Badge variant="outline">{u.realm_id === null ? "local" : "directory"}</Badge>
                  {u.role !== "admin" && (u.folder_ids || u.sections) && (
                    <span className="ml-2 text-xs text-muted-foreground">
                      {describeAccess({ folder_ids: u.folder_ids ?? null, sections: u.sections ?? null })}
                    </span>
                  )}
                  {!u.active && <Badge variant="destructive" className="ml-2">disabled</Badge>}
                </TableCell>
                <TableCell data-label="Created">{new Date(u.created_at).toLocaleString()}</TableCell>
                <TableCell>
                  <div className="flex gap-1">
                    {u.realm_id === null && (
                      <Button size="sm" variant="ghost" onClick={() => setResetting(u)}>
                        Reset password
                      </Button>
                    )}
                    <Button size="sm" variant="ghost" onClick={() => patch(u, { active: !u.active })}>
                      {u.active ? "Disable" : "Enable"}
                    </Button>
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      ) : (
        !loading && !error && <EmptyState icon={Users} title="No users" />
      )}
      {adding && (
        <Dialog
          title="Add user"
          onDismiss={() => {
            if (busy) return;
            setAdding(false);
            setFormError("");
            setEmail("");
            setPassword("");
            setRole("readonly");
          }}
        >
          <form onSubmit={add} className="grid gap-4">
            <div className="space-y-2">
              <Label htmlFor="email">Email</Label>
              <Input
                data-initial-focus
                id="email"
                type="email"
                required
                value={email}
                onChange={(e) => setEmail(e.target.value)}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="password">Password (12 characters minimum)</Label>
              <Input
                id="password"
                type="password"
                required
                minLength={12}
                autoComplete="new-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="role">Role</Label>
              <select id="role" value={role} onChange={(e) => setRole(e.target.value as Role)} className="w-full">
                <option value="readonly" className="bg-background">
                  Read-only
                </option>
                <option value="operator" className="bg-background">
                  Operator (can ask for changes, cannot approve)
                </option>
                <option value="admin" className="bg-background">
                  Admin
                </option>
              </select>
            </div>
            <div className="space-y-3">
              {formError && <p role="alert">{formError}</p>}
              <Button type="submit" disabled={busy}>
                Create user
              </Button>
            </div>
          </form>
        </Dialog>
      )}
      {resetting && (
        <Dialog
          title={`Reset password · ${resetting.email}`}
          onDismiss={() => {
            if (busy) return;
            setResetting(null);
            setNewPassword("");
            setFormError("");
          }}
        >
          <form onSubmit={reset} className="grid gap-4">
            <div className="space-y-2">
              <Label htmlFor="new-password">New password (12 characters minimum)</Label>
              <Input
                data-initial-focus
                id="new-password"
                type="password"
                required
                minLength={12}
                autoComplete="new-password"
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
              />
            </div>
            <p className="text-xs text-muted-foreground">Sessions already open stay valid until they expire.</p>
            {formError && <p role="alert">{formError}</p>}
            <Button type="submit" disabled={busy}>
              Set password
            </Button>
          </form>
        </Dialog>
      )}
      <DirectorySection />
    </section>
  );
}
