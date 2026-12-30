"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { ArrowUp, File, Folder, FolderPlus, Pencil, Upload } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Input } from "@/components/ui/input";
import { api, type FileEntry } from "@/lib/api";

const size = (n: number) =>
  n < 1024 ? `${n} B` : n < 1 << 20 ? `${(n / 1024).toFixed(1)} KB` : `${(n / (1 << 20)).toFixed(1)} MB`;
const q = (p: string) => `?path=${encodeURIComponent(p)}`;

// Esplora un host via SFTP. Eliminare e sovrascrivere richiedono approvazione (pagina Approvals).
export function FileBrowser({ hostId, isAdmin }: { hostId: number; isAdmin: boolean }) {
  const base = `/hosts/${hostId}/files`;
  const [path, setPath] = useState("/");
  const [input, setInput] = useState("/");
  const [items, setItems] = useState<FileEntry[]>([]);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [preview, setPreview] = useState<{ path: string; content: string; truncated: boolean } | null>(null);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState("");
  const [editSaving, setEditSaving] = useState(false);
  const [editMsg, setEditMsg] = useState("");
  const [pathEditor, setPathEditor] = useState<{ from?: string } | null>(null);
  const [saving, setSaving] = useState(false);
  const [loading, setLoading] = useState(true);
  const latest = useRef(0);
  const fileInput = useRef<HTMLInputElement>(null);

  const load = useCallback(
    (p: string) => {
      const request = ++latest.current;
      setLoading(true);
      setError("");
      api<FileEntry[]>(`${base}${q(p)}`)
        .then((es) => {
          if (request !== latest.current) return;
          setItems(es);
          setPath(p);
          setInput(p);
          setPreview(null);
        })
        .catch((e) => {
          if (request === latest.current) setError(e.message);
        })
        .finally(() => {
          if (request === latest.current) setLoading(false);
        });
    },
    [base],
  );
  useEffect(() => {
    load("/");
  }, [load]);

  async function act(op: string, body: object, done: string) {
    setError("");
    setNote("");
    try {
      const r = await api<{ status: string }>(`${base}/${op}`, { method: "POST", body });
      setNote(r.status === "pending_approval" ? "Waiting for approval. Open the Approvals page." : done);
      setPathEditor(null);
      load(path);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed");
    }
  }

  async function savePath(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const value = String(new FormData(e.currentTarget).get("value") || "");
    if (!pathEditor?.from && (!value.trim() || [".", ".."].includes(value) || value.includes("/"))) {
      setError("Enter a folder name without slashes.");
      return;
    }
    setSaving(true);
    try {
      if (pathEditor?.from) await act("rename", { path: pathEditor.from, to: value }, "Renamed");
      else await act("mkdir", { path: (path === "/" ? "" : path) + "/" + value }, "Created " + value);
    } finally {
      setSaving(false);
    }
  }

  async function upload(f: File, overwrite = false) {
    setError("");
    setNote("");
    const res = await fetch(
      `/api${base}/upload${q((path === "/" ? "" : path) + "/" + f.name)}${overwrite ? "&overwrite=1" : ""}`,
      { method: "PUT", body: f, credentials: "same-origin" },
    );
    if (res.ok) {
      const r = await res.json().catch(() => null);
      setNote(
        r?.status === "pending_approval" ? "Waiting for approval. Open the Approvals page." : `Uploaded ${f.name}`,
      );
      load(path);
    } else if (
      res.status === 409 &&
      !overwrite &&
      confirm(
        isAdmin
          ? `${f.name} already exists. Replace it?`
          : `${f.name} already exists. Replace it? The replacement waits for approval.`,
      )
    ) {
      return upload(f, true);
    } else if (res.status !== 409 || overwrite) {
      setError((await res.json().catch(() => null))?.error ?? `Upload failed (${res.status})`);
    }
    if (fileInput.current) fileInput.current.value = "";
  }

  async function open(p: string) {
    setError("");
    api<{ path: string; content: string; truncated: boolean }>(`${base}/content${q(p)}`)
      .then(setPreview)
      .catch((e) => setError(e.message));
  }

  const parent = path.replace(/\/[^/]+\/?$/, "") || "/";
  return (
    <div className="space-y-3">
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          load(input);
        }}
      >
        <Button type="button" variant="outline" size="sm" disabled={path === "/"} onClick={() => load(parent)}>
          <ArrowUp />
          Up
        </Button>
        <Input
          value={input}
          onChange={(e) => setInput(e.target.value)}
          className="flex-1 basis-24 font-mono sm:max-w-md"
          aria-label="Path"
        />
        <Button type="submit" size="sm">
          Go
        </Button>
        {isAdmin && (
          <>
            <div className="flex w-full flex-wrap gap-2 md:w-auto">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={loading}
                onClick={() => {
                  setError("");
                  setPathEditor({});
                }}
              >
                <FolderPlus />
                New folder
              </Button>
              <Button type="button" variant="outline" size="sm" onClick={() => fileInput.current?.click()}>
                <Upload />
                Upload file
              </Button>
            </div>
            <input
              ref={fileInput}
              type="file"
              hidden
              onChange={(e) => e.target.files?.[0] && upload(e.target.files[0])}
            />
          </>
        )}
      </form>
      {pathEditor && (
        <Dialog
          title={pathEditor.from ? "Rename" : "New SFTP folder"}
          onDismiss={() => {
            if (!saving) {
              setPathEditor(null);
              setError("");
            }
          }}
        >
          <form className="space-y-4" onSubmit={savePath}>
            <p className="text-sm text-muted-foreground">{pathEditor.from || path}</p>
            <div className="space-y-2">
              <Label htmlFor="sftp-name">{pathEditor.from ? "New absolute path" : "Folder name"}</Label>
              <Input
                id="sftp-name"
                name="value"
                defaultValue={pathEditor.from}
                data-initial-focus
                required
                maxLength={4096}
              />
            </div>
            {error && <p role="alert">{error}</p>}
            <div className="flex justify-end">
              <Button type="submit" disabled={saving}>
                {saving ? "Saving…" : pathEditor.from ? "Rename" : "Create folder"}
              </Button>
            </div>
          </form>
        </Dialog>
      )}
      {error && !pathEditor && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      {note && <p className="text-sm text-muted-foreground">{note}</p>}
      <div className="data-grid overflow-auto border-y bg-sidebar/40">
        <table className="w-full text-sm">
          <tbody>
            {loading && (
              <tr>
                <td className="p-3 text-muted-foreground" role="status">
                  Loading folder…
                </td>
              </tr>
            )}
            {!loading && !error && items.length === 0 && (
              <tr>
                <td className="p-3 text-muted-foreground">Empty folder.</td>
              </tr>
            )}
            {!loading &&
              items.map((f) => (
                <tr key={f.path} className="border-b transition-colors last:border-0 hover:bg-muted">
                  <td className="p-2">
                    <button
                      className="inline-flex items-center gap-2 text-left font-mono [overflow-wrap:anywhere] hover:underline"
                      onClick={() => (f.is_dir ? load(f.path) : open(f.path))}
                    >
                      {f.is_dir ? <Folder className="text-primary" /> : <File className="text-muted-foreground" />}
                      {f.name}
                      {f.is_dir ? "/" : ""}
                    </button>
                  </td>
                  <td className="p-2 text-xs text-muted-foreground">{f.is_dir ? "" : size(f.size)}</td>
                  <td className="p-2 text-xs text-muted-foreground">{new Date(f.modified).toLocaleString()}</td>
                  <td className="flex flex-wrap items-center justify-end gap-1 p-2">
                    {!f.is_dir && (
                      <a
                        className="rounded-md px-2 py-2 text-sm font-medium hover:bg-accent hover:text-primary"
                        href={`/api${base}/download${q(f.path)}`}
                      >
                        Download
                      </a>
                    )}
                    {isAdmin && (
                      <>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => {
                            setError("");
                            setPathEditor({ from: f.path });
                          }}
                        >
                          Rename
                        </Button>
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() =>
                            confirm(
                              f.is_dir
                                ? isAdmin
                                  ? `Delete the folder ${f.path} and everything inside it?`
                                  : `Delete the folder ${f.path} and everything inside it? It will wait for approval.`
                                : isAdmin
                                  ? `Delete ${f.path}?`
                                  : `Delete ${f.path}? It will wait for approval.`,
                            ) && act("delete", { path: f.path, recursive: f.is_dir }, "Deleted")
                          }
                        >
                          Delete
                        </Button>
                      </>
                    )}
                  </td>
                </tr>
              ))}
          </tbody>
        </table>
      </div>
      {preview && (
        <Dialog
          title={preview.path}
          className="max-w-4xl"
          onDismiss={() => {
            if (editSaving) return;
            setPreview(null);
            setEditing(false);
            setEditMsg("");
          }}
        >
          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              {preview.truncated ? (
                <p className="text-xs text-muted-foreground">Showing the first 256 KB (too large for inline editing)</p>
              ) : (
                <p className="text-xs text-muted-foreground">
                  {editing
                    ? isAdmin
                      ? "Saving overwrites the file atomically."
                      : "Saving overwrites the file via the approval queue (atomic replace)."
                    : "Text preview"}
                </p>
              )}
              {isAdmin && !preview.truncated && !editing && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    setDraft(preview.content);
                    setEditMsg("");
                    setEditing(true);
                  }}
                >
                  <Pencil className="size-3.5" /> Edit inline
                </Button>
              )}
            </div>
            {editing ? (
              <div className="space-y-3">
                <textarea
                  aria-label="File content"
                  rows={16}
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                  spellCheck={false}
                  className="w-full rounded-md border bg-sidebar p-3 font-mono text-xs leading-relaxed"
                />
                {editMsg && <p className="text-sm text-secondary-foreground">{editMsg}</p>}
                <div className="flex flex-wrap items-center justify-end gap-2">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={editSaving}
                    onClick={() => {
                      setEditing(false);
                      setEditMsg("");
                    }}
                  >
                    Cancel
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    disabled={editSaving || draft === preview.content}
                    onClick={async () => {
                      setEditSaving(true);
                      setEditMsg("");
                      try {
                        const res = await fetch(`/api${base}/upload${q(preview.path)}&overwrite=1`, {
                          method: "PUT",
                          credentials: "same-origin",
                          body: draft,
                        });
                        const data = await res.json().catch(() => null);
                        if (!res.ok) {
                          setEditMsg(data?.error ?? `Save failed (${res.status})`);
                        } else if (data?.status === "pending_approval") {
                          setNote(`Saved changes queued for approval (#${data.approval_id}).`);
                          setPreview(null);
                          setEditing(false);
                        } else {
                          setPreview({ ...preview, content: draft });
                          setEditing(false);
                          setNote("File saved.");
                          load(path);
                        }
                      } catch (e) {
                        setEditMsg(e instanceof Error ? e.message : "Save failed");
                      } finally {
                        setEditSaving(false);
                      }
                    }}
                  >
                    {editSaving ? "Submitting…" : "Save changes"}
                  </Button>
                </div>
              </div>
            ) : (
              <pre className="max-h-96 overflow-auto whitespace-pre-wrap rounded bg-muted p-2 font-mono text-xs">
                {preview.content}
              </pre>
            )}
            {note.includes("approval") && (
              <Link href="/approvals/" className="text-xs text-primary underline">
                Open Approvals
              </Link>
            )}
          </div>
        </Dialog>
      )}
    </div>
  );
}
