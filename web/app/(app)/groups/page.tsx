"use client";

import { useCallback, useEffect, useState } from "react";
import { FolderClosed, Plus, Trash2 } from "lucide-react";
import { PageHeader } from "@/components/ui/page";
import { TagBadge } from "@/components/host-meta";
import { CreateItem, folderPaths, type ItemKind } from "@/components/organize";
import { Button } from "@/components/ui/button";
import { api, type Folder, type Group, type Tag } from "@/lib/api";
import { useUser } from "@/lib/user-context";

export default function GroupsPage() {
  const isAdmin = useUser().role === "admin";
  const [items, setItems] = useState<{ folder: Folder[]; group: Group[]; tag: Tag[] }>({
    folder: [],
    group: [],
    tag: [],
  });
  const [adding, setAdding] = useState<ItemKind | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(() => {
    setError("");
    Promise.all([api<Folder[]>("/folders"), api<Group[]>("/groups"), api<Tag[]>("/tags")])
      .then(([folder, group, tag]) => setItems({ folder, group, tag }))
      .catch((e) => setError(e.message));
  }, []);
  useEffect(load, [load]);
  async function remove(kind: ItemKind, item: Group) {
    if (!confirm(`Delete ${kind} “${item.name}”? Hosts will stay in the inventory.`)) return;
    try {
      await api(`/${kind}s/${item.id}`, { method: "DELETE" });
      load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Delete failed");
    }
  }
  const sections = [
    { kind: "folder", title: "Folders", items: folderPaths(items.folder) },
    { kind: "group", title: "Groups", items: items.group },
    { kind: "tag", title: "Tags", items: items.tag },
  ] as const;
  return (
    <section className="space-y-6">
      <PageHeader
        title="Folders, groups & tags"
        description="Organize hosts in nested folders, assign one group per host and combine multiple tags"
      />
      {error && <p role="alert">{error}</p>}
      <div className="grid items-start gap-7 xl:grid-cols-3">
        {sections.map((s) => (
          <div key={s.kind} className="min-w-0">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b pb-4">
              <h2>
                {s.title} <span className="ml-1 font-mono text-base text-primary">{s.items.length}</span>
              </h2>
              {isAdmin && (
                <Button size="sm" variant="outline" onClick={() => setAdding(s.kind)}>
                  <Plus />
                  New {s.kind}
                </Button>
              )}
            </div>
            <ul className="divide-y">
              {s.items.map((item) => (
                <li key={item.id} className="flex min-h-14 items-center gap-3 py-1 text-sm">
                  {"path" in item ? (
                    <>
                      <FolderClosed className="text-primary" />
                      <span>{item.path}</span>
                    </>
                  ) : "color" in item ? (
                    <TagBadge tag={item} />
                  ) : (
                    <span>{item.name}</span>
                  )}
                  {isAdmin && (
                    <Button
                      className="ml-auto hover:text-destructive"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={`Delete ${item.name}`}
                      onClick={() => remove(s.kind, item)}
                    >
                      <Trash2 />
                    </Button>
                  )}
                </li>
              ))}
              {!s.items.length && <li className="border-t py-4 text-sm text-muted-foreground">No {s.kind}s yet</li>}
            </ul>
          </div>
        ))}
      </div>
      {adding && <CreateItem kind={adding} folders={items.folder} close={() => setAdding(null)} onSaved={load} />}
    </section>
  );
}
