"use client";

import { useState } from "react";
import { Plus } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { TagBadge } from "@/components/host-meta";
import { CreateItem, folderPaths, type ItemKind } from "@/components/organize";
import { api, type Credential, type Folder, type Group, type Host, type Profile, type Tag } from "@/lib/api";

export function HostForm({
  host,
  credentials,
  groups,
  tags,
  folders,
  initialFolder,
  reload,
  onCreated,
}: {
  host?: Host;
  credentials: Credential[];
  groups: Group[];
  tags: Tag[];
  folders: Folder[];
  initialFolder: string;
  reload: () => void;
  onCreated: () => void;
}) {
  const [profile, setProfile] = useState<Profile>(host?.profile ?? "restricted");
  const [credential, setCredential] = useState(host?.credential_id || 0);
  const [folder, setFolder] = useState(host ? (host.folder_id ?? 0) : Number(initialFolder) || 0);
  const [group, setGroup] = useState(host?.group_id ?? 0);
  const [tagIDs, setTagIDs] = useState(host?.tags.map((t) => t.id) ?? []);
  const [adding, setAdding] = useState<ItemKind | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const selectedCred = credentials.find((c) => c.id === credential);
  const credUsername = selectedCred?.username?.trim() || "";

  async function submit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const fields = new FormData(e.currentTarget);
    setError("");
    setBusy(true);
    try {
      await api(host ? `/hosts/${host.id}` : "/hosts", {
        method: host ? "PUT" : "POST",
        body: {
          name: fields.get("name"),
          address: fields.get("address"),
          port: Number(fields.get("port")),
          username: credUsername || fields.get("username"),
          credential_id: credential,
          password: credential ? "" : fields.get("password"),
          group_id: group || null,
          folder_id: folder || null,
          profile,
          tag_ids: tagIDs,
        },
      });
      onCreated();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not save host");
    } finally {
      setBusy(false);
    }
  }

  function create(kind: ItemKind) {
    return (
      <Button
        type="button"
        aria-label={`New ${kind}`}
        title={`New ${kind}`}
        size="icon"
        variant="outline"
        onClick={() => setAdding(kind)}
      >
        <Plus />
      </Button>
    );
  }
  function saved(id: number) {
    if (adding === "group") setGroup(id);
    if (adding === "credential") setCredential(id);
    if (adding === "folder") setFolder(id);
    if (adding === "tag") setTagIDs([...tagIDs, id]);
    reload();
  }
  return (
    <>
      <form onSubmit={submit} className="grid grid-cols-1 gap-3 sm:grid-cols-2 sm:gap-4">
        <div className="space-y-2">
          <Label htmlFor="h-name">Name</Label>
          <Input
            data-initial-focus
            id="h-name"
            name="name"
            required
            maxLength={100}
            defaultValue={host?.name}
            placeholder="web-prod-01"
          />
        </div>
        <div className="grid grid-cols-[1fr_5.5rem] gap-3">
          <div className="space-y-2">
            <Label htmlFor="h-addr">Address</Label>
            <Input id="h-addr" name="address" required defaultValue={host?.address} placeholder="IP or hostname" />
          </div>
          <div className="space-y-2">
            <Label htmlFor="h-port">SSH port</Label>
            <Input id="h-port" name="port" type="number" min={1} max={65535} required defaultValue={host?.port ?? 22} />
          </div>
        </div>
        <div className={credUsername ? "space-y-2 sm:col-span-2" : "space-y-2"}>
          <Label htmlFor="h-cred">SSH credential</Label>
          <div className="flex gap-2">
            <select
              id="h-cred"
              className="flex-1"
              value={credential}
              onChange={(e) => setCredential(Number(e.target.value))}
            >
              <option value={0}>Type a password now / set up later</option>
              {credentials.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name} ({c.username ? `${c.username} · ` : ""}
                  {c.kind === "ssh_key" ? "key" : "password"})
                </option>
              ))}
            </select>
            {create("credential")}
          </div>
          {credUsername && (
            <p className="text-xs text-muted-foreground">
              SSH username <span className="font-mono text-foreground">{credUsername}</span> comes from this credential.
            </p>
          )}
          {!credential && (
            <>
              <Input
                id="h-pass"
                name="password"
                type="password"
                autoComplete="new-password"
                aria-label="SSH password"
                placeholder="SSH password (stored encrypted)"
              />
              <p className="text-xs text-muted-foreground">
                Leave empty to set it up later, or use + to add an SSH key.
              </p>
            </>
          )}
        </div>
        {!credUsername && (
          <div className="space-y-2">
            <Label htmlFor="h-user">Username</Label>
            <Input
              id="h-user"
              name="username"
              required
              autoComplete="off"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              defaultValue={host?.username}
            />
            {credential > 0 && (
              <p className="text-xs text-muted-foreground">
                This saved credential has no username stored; enter it here.
              </p>
            )}
          </div>
        )}
        <div className="space-y-2">
          <Label htmlFor="h-folder">Folder</Label>
          <div className="flex gap-2">
            <select id="h-folder" className="flex-1" value={folder} onChange={(e) => setFolder(Number(e.target.value))}>
              <option value={0}>No folder</option>
              {folderPaths(folders).map((f) => (
                <option key={f.id} value={f.id}>
                  {f.path}
                </option>
              ))}
            </select>
            {create("folder")}
          </div>
        </div>
        <div className="space-y-2">
          <Label htmlFor="h-group">Group</Label>
          <div className="flex gap-2">
            <select id="h-group" className="flex-1" value={group} onChange={(e) => setGroup(Number(e.target.value))}>
              <option value={0}>No group</option>
              {groups.map((g) => (
                <option key={g.id} value={g.id}>
                  {g.name}
                </option>
              ))}
            </select>
            {create("group")}
          </div>
        </div>
        <div className="space-y-2">
          <Label htmlFor="h-profile">Access profile</Label>
          <select
            id="h-profile"
            className="w-full"
            value={profile}
            onChange={(e) => setProfile(e.target.value as Profile)}
            aria-describedby="profile-help"
          >
            <option value="restricted">Restricted</option>
            <option value="trusted">Trusted</option>
          </select>
          <p id="profile-help" className="text-xs text-muted-foreground">
            {profile === "restricted"
              ? "AI/MCP and operator changes require approval. No interactive shell."
              : "Enables interactive SSH and Docker shells for admins. AI/MCP runs changes and routine sudo immediately; only sensitive/destructive commands require approval."}
          </p>
        </div>
        <fieldset className="min-w-0">
          <legend className="mb-2 text-sm font-medium">Tags</legend>
          <div className="flex flex-wrap items-center gap-3">
            {tags.map((t) => (
              <label key={t.id} className="flex min-w-0 max-w-full cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={tagIDs.includes(t.id)}
                  onChange={(e) => setTagIDs(e.target.checked ? [...tagIDs, t.id] : tagIDs.filter((id) => id !== t.id))}
                />
                <TagBadge tag={t} />
              </label>
            ))}
            <Button type="button" size="sm" variant="outline" onClick={() => setAdding("tag")}>
              <Plus />
              New tag
            </Button>
          </div>
        </fieldset>
        {error && (
          <p role="alert" className="sm:col-span-2">
            {error}
          </p>
        )}
        <div className="sticky bottom-0 flex justify-end border-t bg-card pt-4 sm:col-span-2">
          <Button type="submit" disabled={busy}>
            {busy ? "Saving…" : host ? "Save changes" : "Add host"}
          </Button>
        </div>
      </form>
      {adding && (
        <CreateItem
          kind={adding}
          folders={folders}
          parent={String(folder || "")}
          onSaved={saved}
          close={() => setAdding(null)}
        />
      )}
    </>
  );
}
