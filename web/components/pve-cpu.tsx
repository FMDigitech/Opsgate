"use client";

import { CPU_FLAGS, CPU_GROUPS } from "@/components/pve-draft";

// The CPU type options as groups. A type the form does not know (set in Proxmox) stays selectable as it is.
export function CpuOptions({ current }: { current?: string }) {
  const known = !current || CPU_GROUPS.some(([, list]) => list.includes(current));
  return (
    <>
      {!known && <option>{current}</option>}
      {CPU_GROUPS.map(([group, list]) => (
        <optgroup key={group} label={group}>
          {list.map((c) => (
            <option key={c}>{c}</option>
          ))}
        </optgroup>
      ))}
    </>
  );
}

// Each CPU flag is left at the default, switched on (+) or off (-). value is the list sent to the API: "+aes", "-md-clear".
export function CpuFlags({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  const state = (f: string) => (value.includes("+" + f) ? "+" : value.includes("-" + f) ? "-" : "");
  const change = (f: string, v: string) => onChange([...value.filter((x) => x.slice(1) !== f), ...(v ? [v + f] : [])]);
  return (
    <fieldset className="col-span-2 space-y-2">
      <legend className="text-sm font-medium">CPU flags</legend>
      <div className="grid grid-cols-2 gap-x-4 gap-y-2">
        {CPU_FLAGS.map((f) => (
          <label key={f} className="flex items-center justify-between gap-2 text-sm">
            <span className="font-mono text-xs">{f}</span>
            <select className="w-28" aria-label={`CPU flag ${f}`} value={state(f)} onChange={(e) => change(f, e.target.value)}>
              <option value="">default</option>
              <option value="+">on</option>
              <option value="-">off</option>
            </select>
          </label>
        ))}
      </div>
      <p className="text-xs text-muted-foreground">Extra features of the processor, such as protection against CPU bugs. Leave them at default unless you know why.</p>
    </fieldset>
  );
}
