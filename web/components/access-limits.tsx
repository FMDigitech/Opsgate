"use client";

import { SECTIONS, type Access, type Folder, type Section } from "@/lib/api";
import { folderPaths } from "@/components/organize";

const count = (n: number, one: string) => `${n} ${n === 1 ? one : one + "s"}`;

// "2 folders · 3 sections", in the words of the API: null = everything, empty = nothing.
export function describeAccess({ folder_ids, sections }: Access) {
  const where = folder_ids ? (folder_ids.length ? count(folder_ids.length, "folder") : "no hosts") : "all hosts";
  const what = sections
    ? sections.length
      ? count(sections.length, "section")
      : "overview only"
    : folder_ids
      ? "all sections except Kubernetes and Proxmox"
      : "all sections";
  return `${where} · ${what}`;
}

function Choices<T extends string | number>({
  legend,
  allLabel,
  options,
  value,
  onChange,
  empty,
}: {
  legend: string;
  allLabel: string;
  options: [T, string][];
  value: T[] | null;
  onChange: (v: T[] | null) => void;
  empty: string;
}) {
  return (
    <fieldset className="min-w-0 space-y-2">
      <legend className="mb-2 font-medium">{legend}</legend>
      <label className="flex items-center gap-2">
        <input type="checkbox" checked={!value} onChange={(e) => onChange(e.target.checked ? null : [])} />
        {allLabel}
      </label>
      {value && (
        <div className="max-h-48 space-y-1.5 overflow-auto border-l pl-3">
          {options.length === 0 && <p className="text-muted-foreground">{empty}</p>}
          {options.map(([id, label]) => (
            <label key={id} className="flex items-center gap-2">
              <input
                type="checkbox"
                checked={value.includes(id)}
                onChange={(e) => onChange(e.target.checked ? [...value, id] : value.filter((v) => v !== id))}
              />
              <span className="min-w-0 [overflow-wrap:anywhere]">{label}</span>
            </label>
          ))}
        </div>
      )}
    </fieldset>
  );
}

// What the members of one directory group can reach.
export function AccessLimits({
  value,
  folders,
  onChange,
}: {
  value: Access;
  folders: Folder[];
  onChange: (v: Access) => void;
}) {
  return (
    <details className="text-sm">
      <summary className="cursor-pointer text-muted-foreground">Can reach: {describeAccess(value)}</summary>
      <div className="mt-3 grid gap-4 sm:grid-cols-2">
        <Choices
          legend="Host folders"
          allLabel="All hosts"
          options={folderPaths(folders).map((f) => [f.id, f.path])}
          value={value.folder_ids}
          onChange={(folder_ids) => onChange({ ...value, folder_ids })}
          empty="No folders yet: create them in Folders, groups & tags."
        />
        <Choices
          legend="Sections"
          allLabel="All sections"
          options={Object.entries(SECTIONS) as [Section, string][]}
          value={value.sections}
          onChange={(sections) => onChange({ ...value, sections })}
          empty=""
        />
      </div>
      {value.folder_ids && (
        <p className="mt-3 text-xs text-muted-foreground">
          A folder includes the ones below it. Kubernetes and Proxmox belong to no folder: tick them under Sections to
          give access to all of their clusters and servers.
        </p>
      )}
    </details>
  );
}
