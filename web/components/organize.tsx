"use client";

import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, type Folder } from "@/lib/api";

export type ItemKind = "folder" | "group" | "tag" | "credential";
export function folderPaths(items: Folder[]) {
  const byId = new Map(items.map((f) => [f.id, f]));
  return items
    .map((f) => {
      const parts = [f.name],
        ancestors = [f.id];
      let parent = f.parent_id;
      while (parent && !ancestors.includes(parent)) {
        const current = byId.get(parent);
        if (!current) break;
        parts.unshift(current.name);
        ancestors.push(parent);
        parent = current.parent_id;
      }
      return { ...f, path: parts.join(" / "), ancestors };
    })
    .sort((a, b) => a.path.localeCompare(b.path));
}

export function CreateItem({
  kind,
  folders,
  parent,
  onSaved,
  close,
}: {
  kind: ItemKind;
  folders: Folder[];
  parent?: string;
  onSaved: (id: number) => void;
  close: () => void;
}) {
  const [type, setType] = useState("password");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  async function save(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setBusy(true);
    setError("");
    try {
      const body = {
        name: form.get("name"),
        ...(kind === "folder" ? { parent_id: Number(form.get("parent")) || null } : {}),
        ...(kind === "tag" ? { color: form.get("color") } : {}),
        ...(kind === "credential" ? { kind: type, username: form.get("username"), secret: form.get("secret") } : {}),
      };
      const item = await api<{ id: number }>(`/${kind}s`, { method: "POST", body });
      onSaved(item.id);
      close();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Cannot save item");
    } finally {
      setBusy(false);
    }
  }
  return (
    <Dialog
      title={`New ${kind}`}
      onDismiss={() => {
        if (!busy) close();
      }}
      className="max-w-md"
    >
      <form onSubmit={save} className="grid grid-cols-1 gap-4">
        <div className="space-y-2">
          <Label htmlFor="item-name">Name</Label>
          <Input data-initial-focus id="item-name" name="name" required maxLength={kind === "tag" ? 50 : 100} />
        </div>
        {kind === "folder" && (
          <div className="space-y-2">
            <Label htmlFor="item-parent">Parent folder</Label>
            <select id="item-parent" name="parent" className="w-full" defaultValue={parent}>
              <option value="">Top level</option>
              {folderPaths(folders).map((f) => (
                <option key={f.id} value={f.id}>
                  {f.path}
                </option>
              ))}
            </select>
          </div>
        )}
        {kind === "tag" && (
          <Label>
            Tag color
            <input
              type="color"
              name="color"
              className="h-10 w-16 cursor-pointer rounded-md border p-1"
              defaultValue="#6da4ed"
            />
          </Label>
        )}
        {kind === "credential" && (
          <>
            <div className="space-y-2">
              <Label htmlFor="item-kind">Type</Label>
              <select id="item-kind" className="w-full" value={type} onChange={(e) => setType(e.target.value)}>
                <option value="password">Password</option>
                <option value="ssh_key">SSH private key</option>
              </select>
            </div>
            <div className="space-y-2">
              <Label htmlFor="item-user">SSH username</Label>
              <Input
                id="item-user"
                name="username"
                required
                autoComplete="off"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="root, ubuntu, ops"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="item-secret">
                {type === "password" ? "Password" : "SSH private key without passphrase"}
              </Label>
              {type === "password" ? (
                <Input type="password" id="item-secret" name="secret" required autoComplete="new-password" />
              ) : (
                <textarea
                  id="item-secret"
                  rows={6}
                  name="secret"
                  className="font-mono"
                  autoComplete="off"
                  spellCheck={false}
                  required
                />
              )}
              <p className="text-xs text-muted-foreground">
                Saved in Credentials immediately, encrypted and reusable across hosts
              </p>
            </div>
          </>
        )}
        {error && <p role="alert">{error}</p>}
        <Button type="submit" className="justify-self-end" disabled={busy}>
          {busy ? "Saving…" : `Save ${kind}`}
        </Button>
      </form>
    </Dialog>
  );
}
