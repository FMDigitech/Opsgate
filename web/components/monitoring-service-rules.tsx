"use client";

import { useState } from "react";
import { Plus, Trash2, Wrench } from "lucide-react";
import { parseLevel, SERVICE_KINDS } from "@/components/monitoring-services";
import { Section } from "@/components/monitoring-settings";
import { Button } from "@/components/ui/button";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, type MonitorServiceRule } from "@/lib/api";

const selectCls = "h-10 w-full rounded-md border bg-background px-3 text-sm";

// The kinds with several services on a host, told apart by name.
const EXAMPLES: Record<string, string> = {
  disk: "/var/lib/docker/*",
  inode: "/boot/*",
  io: "sr0",
  net: "wg*",
  unit: "nginx.service",
  port: "8080",
  container: "postgres*",
  raid: "md0",
  smart: "sda",
  temp: "nvme*",
  db: "orders",
  dbconn: "orders",
  dblag: "orders",
};

function levels({ kind, warn, crit }: MonitorServiceRule) {
  return `${warn ?? "off"} / ${crit ?? "off"} ${SERVICE_KINDS[kind]?.unit ?? ""}`.trim();
}

function ServiceRuleDialog({ initial, onSaved, onDismiss }: { initial: MonitorServiceRule | null; onSaved: () => void; onDismiss: () => void }) {
  const [action, setAction] = useState(initial?.action ?? "disable");
  const [kind, setKind] = useState(initial?.kind ?? "disk");
  const [item, setItem] = useState(initial?.item ?? "");
  const [host, setHost] = useState(initial?.host ?? "*");
  const [warn, setWarn] = useState(String(initial?.warn ?? ""));
  const [crit, setCrit] = useState(String(initial?.crit ?? ""));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const kinds = Object.entries(SERVICE_KINDS).filter(([, k]) => action === "disable" || k.unit !== undefined);
  const named = kind in EXAMPLES;

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const [w, c] = [parseLevel(warn), parseLevel(crit)];
    if (action === "levels" && (w === undefined || c === undefined)) return setError("Levels must be numbers, or blank");
    setSaving(true);
    setError("");
    try {
      await api(`/monitoring/service-rules${initial ? `/${initial.id}` : ""}`, {
        method: initial ? "PUT" : "POST",
        body: { action, kind, item: named ? item.trim() : "*", host: host.trim(), warn: w ?? null, crit: c ?? null },
      });
      onSaved();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save the rule");
      setSaving(false);
    }
  }

  return (
    <Dialog title={initial ? "Edit service rule" : "Add service rule"} onDismiss={onDismiss}>
      <form onSubmit={submit} className="space-y-4">
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <div className="grid gap-3 sm:grid-cols-2">
          <div className="space-y-1">
            <Label htmlFor="sr-action">What to do</Label>
            <select
              id="sr-action"
              data-initial-focus
              className={selectCls}
              value={action}
              onChange={(e) => {
                const next = e.target.value as MonitorServiceRule["action"];
                setAction(next);
                if (next === "levels" && SERVICE_KINDS[kind].unit === undefined) setKind("disk");
              }}
            >
              <option value="disable">Disable and hide</option>
              <option value="levels">Set levels</option>
            </select>
          </div>
          <div className="space-y-1">
            <Label htmlFor="sr-kind">Services</Label>
            <select id="sr-kind" className={selectCls} value={kind} onChange={(e) => setKind(e.target.value)}>
              {kinds.map(([key, k]) => (
                <option key={key} value={key}>{k.label}</option>
              ))}
            </select>
          </div>
          {named && (
            <div className="space-y-1">
              <Label htmlFor="sr-item">Name</Label>
              <Input id="sr-item" required placeholder={EXAMPLES[kind]} value={item} onChange={(e) => setItem(e.target.value)} />
            </div>
          )}
          <div className="space-y-1">
            <Label htmlFor="sr-host">Hosts</Label>
            <Input id="sr-host" required placeholder="*" value={host} onChange={(e) => setHost(e.target.value)} />
          </div>
          {action === "levels" && (
            <>
              <div className="space-y-1">
                <Label htmlFor="sr-warn">Warning from ({SERVICE_KINDS[kind].unit || "value"})</Label>
                <Input id="sr-warn" inputMode="decimal" placeholder="off" value={warn} onChange={(e) => setWarn(e.target.value)} />
              </div>
              <div className="space-y-1">
                <Label htmlFor="sr-crit">Critical from ({SERVICE_KINDS[kind].unit || "value"})</Label>
                <Input id="sr-crit" inputMode="decimal" placeholder="off" value={crit} onChange={(e) => setCrit(e.target.value)} />
              </div>
            </>
          )}
        </div>
        <p className="text-sm text-muted-foreground">
          * stands for anything: <code>*</code> alone means all, <code>web-*</code> every host whose name starts with web-.
        </p>
        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" variant="outline" onClick={onDismiss}>Cancel</Button>
          <Button type="submit" disabled={saving}>{saving ? "Saving…" : initial ? "Save changes" : "Add rule"}</Button>
        </div>
      </form>
    </Dialog>
  );
}

export function ServiceRules({
  items: rules,
  isAdmin,
  onSaved,
  remove,
}: {
  items: MonitorServiceRule[];
  isAdmin: boolean;
  onSaved: () => void;
  remove: (path: string, label: string) => void;
}) {
  const [editing, setEditing] = useState<MonitorServiceRule | null | undefined>(undefined);
  return (
    <Section
      title="Service rules"
      description="Disable services, or change their levels, on many hosts at once. The first rule that matches wins. Levels set on a single host win over the rules."
      action={
        isAdmin && (
          <Button type="button" variant="outline" onClick={() => setEditing(null)}>
            <Plus /> Add service rule
          </Button>
        )
      }
    >
      {rules.length > 0 && (
        <Table aria-label="Service rules">
          <TableHeader>
            <TableRow>
              <TableHead>Services</TableHead>
              <TableHead>Name</TableHead>
              <TableHead>Hosts</TableHead>
              <TableHead>Effect</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rules.map((r) => {
              const label = `${SERVICE_KINDS[r.kind]?.label ?? r.kind} ${r.item}`;
              return (
                <TableRow key={r.id}>
                  <TableCell data-label="Services" className="font-medium">{SERVICE_KINDS[r.kind]?.label ?? r.kind}</TableCell>
                  <TableCell data-label="Name" className="font-mono text-xs break-all whitespace-normal">{r.item === "*" ? "all" : r.item}</TableCell>
                  <TableCell data-label="Hosts" className="font-mono text-xs break-all whitespace-normal">{r.host === "*" ? "all" : r.host}</TableCell>
                  <TableCell data-label="Effect">{r.action === "disable" ? "Disabled" : levels(r)}</TableCell>
                  <TableCell className="text-right">
                    {isAdmin && (
                      <div className="inline-flex items-center gap-1">
                        <Button type="button" size="icon-sm" variant="ghost" title="Edit rule" aria-label={`Edit rule ${label}`} onClick={() => setEditing(r)}>
                          <Wrench className="size-3.5" />
                        </Button>
                        <Button
                          type="button"
                          size="icon-sm"
                          variant="ghost"
                          title="Delete rule"
                          aria-label={`Delete rule ${label}`}
                          onClick={() => remove(`/monitoring/service-rules/${r.id}`, `the rule for "${label}"`)}
                        >
                          <Trash2 className="size-3.5" />
                        </Button>
                      </div>
                    )}
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      )}
      {editing !== undefined && (
        <ServiceRuleDialog
          initial={editing}
          onDismiss={() => setEditing(undefined)}
          onSaved={() => {
            setEditing(undefined);
            onSaved();
          }}
        />
      )}
    </Section>
  );
}
