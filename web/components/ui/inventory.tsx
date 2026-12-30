"use client";

import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { ChevronLeft, ChevronRight, Ellipsis, LayoutGrid, List, Search, SlidersHorizontal, X } from "lucide-react";
import { useUser } from "@/lib/user-context";
import { cn } from "@/lib/utils";
import { Button } from "./button";
import { Input } from "./input";

// Mounted only after the current user is known. Store presentation choices, never queries or inventory data.
export function useChoice<T extends string>(key: string, values: readonly T[], fallback: T, initial?: string | null) {
  const storage = `opsgate.${useUser().id}.${key}`;
  const [value, setValue] = useState<T>(() => {
    if (initial && values.includes(initial as T)) return initial as T;
    try {
      const saved = localStorage.getItem(storage) as T;
      if (values.includes(saved)) return saved;
    } catch {}
    return fallback;
  });
  function choose(next: string) {
    if (!values.includes(next as T)) return;
    setValue(next as T);
    try {
      localStorage.setItem(storage, next);
    } catch {}
  }
  return [value, choose] as const;
}

export function useView(key: string) {
  return useChoice(key + ".view", ["cards", "list"] as const, "cards");
}

export function ViewSwitch({ view, onChange }: { view: string; onChange: (v: string) => void }) {
  return (
    <div role="group" aria-label="View" className="flex shrink-0 rounded-md border border-input bg-sidebar/60 p-[3px]">
      {(["cards", "list"] as const).map((id) => {
        const label = id === "cards" ? "Card view" : "List view";
        return (
          <button
            key={id}
            type="button"
            aria-label={label}
            title={label}
            aria-pressed={view === id}
            onClick={() => onChange(id)}
            className="grid h-9 w-10 place-items-center rounded-[5px] text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-primary/15 aria-pressed:text-primary sm:h-8 sm:w-9"
          >
            {id === "cards" ? <LayoutGrid /> : <List />}
          </button>
        );
      })}
    </div>
  );
}

export function SearchBox({
  label,
  value,
  onChange,
  placeholder = label,
}: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
}) {
  return (
    <div className="relative min-w-0 flex-1 basis-full sm:max-w-96 sm:basis-48">
      <Search className="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-muted-foreground" />
      <Input
        type="search"
        aria-label={label}
        placeholder={placeholder}
        className="pl-10"
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
    </div>
  );
}

export function FilterToggle({ open, count, toggle }: { open: boolean; count: number; toggle: () => void }) {
  return (
    <Button
      variant="outline"
      aria-expanded={open}
      onClick={toggle}
      className={cn("gap-2 px-3", (open || count) && "border-primary/40 text-primary")}
    >
      <SlidersHorizontal /> <span className="max-[400px]:sr-only">Filters</span>{" "}
      {count > 0 && <span className="text-xs">{count}</span>}
    </Button>
  );
}

export function ActiveFilters({ items }: { items: [string | undefined, () => void][] }) {
  return items.map(
    ([name, remove], index) =>
      name && (
        <button
          key={index}
          type="button"
          onClick={remove}
          aria-label={`Remove filter: ${name}`}
          className="inline-flex max-w-full items-center gap-1 rounded-md border bg-card px-2 py-1 text-xs transition-colors hover:border-foreground/30 hover:text-foreground"
        >
          <span className="truncate">{name}</span>
          <X className="size-3.5" />
        </button>
      ),
  );
}

export function ClearFilters({ onClick }: { onClick: () => void }) {
  return (
    <Button size="sm" variant="ghost" onClick={onClick}>
      <X className="size-4" />
      Clear filters
    </Button>
  );
}

export function Status({ value }: { value: string }) {
  const state = value.toLowerCase();
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-2 text-xs font-medium capitalize",
        ["running", "online", "available", "active"].includes(state)
          ? "text-success"
          : ["offline", "failed", "dead", "error", "unavailable"].includes(state)
            ? "text-destructive"
            : "text-muted-foreground",
      )}
    >
      <span className="size-1.5 rounded-full bg-current" />
      {value}
    </span>
  );
}

// Native popovers dismiss on Escape and outside clicks and escape clipping in narrow tables.
export function Actions({ name, children }: { name: string; children: ReactNode }) {
  const id = useId();
  const popover = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (!open) return;
    const dismiss = (event: Event) => {
      if (event.target instanceof Node && popover.current?.contains(event.target)) return;
      popover.current?.hidePopover();
    };
    window.addEventListener("scroll", dismiss, true);
    window.addEventListener("resize", dismiss);
    return () => {
      window.removeEventListener("scroll", dismiss, true);
      window.removeEventListener("resize", dismiss);
    };
  }, [open]);
  return (
    <>
      <Button
        ref={trigger}
        popoverTarget={id}
        type="button"
        size="icon-sm"
        variant="ghost"
        aria-label={`Actions for ${name}`}
        title="More actions"
      >
        <Ellipsis />
      </Button>
      <div
        id={id}
        ref={popover}
        popover="auto"
        className="fixed inset-auto m-0 w-48 max-w-[95vw] overflow-y-auto rounded-lg border border-input bg-card p-1 text-foreground shadow-xl [&_button]:w-full [&_button]:justify-start"
        onToggle={(e) => {
          const panel = e.currentTarget;
          const visible = panel.matches(":popover-open");
          setOpen(visible);
          if (!visible) return;
          const anchor = trigger.current!.getBoundingClientRect();
          const above = anchor.top - 12;
          const below = window.innerHeight - anchor.bottom - 12;
          const flip = below < panel.scrollHeight && above > below;
          panel.style.maxHeight = Math.max(100, flip ? above : below) + "px";
          panel.style.left = Math.max(8, anchor.right - panel.offsetWidth) + "px";
          panel.style.top = (flip ? anchor.top - panel.offsetHeight - 4 : anchor.bottom + 4) + "px";
        }}
        onClickCapture={(e) => {
          if ((e.target as Element).closest("button")) {
            popover.current?.hidePopover();
            trigger.current?.focus();
          }
        }}
      >
        {children}
      </div>
    </>
  );
}

const sizes = ["12", "24", "48", "96"] as const;
export function usePagination<T>(key: string, items: T[], filters: unknown[]) {
  const [limit, setLimit] = useChoice(key + ".limit", sizes, "12");
  const [page, setPage] = useState(0);
  const signature = JSON.stringify([limit, ...filters]);
  const [last, setLast] = useState(signature);
  if (signature !== last) {
    setLast(signature);
    setPage(0);
  }
  const total = items.length;
  const pages = Math.ceil(total / Number(limit));
  const index = Math.max(0, Math.min(page, pages - 1));
  const start = index * Number(limit);
  const end = Math.min(start + Number(limit), total);
  const top = useRef<HTMLDivElement>(null);
  function move(to: number) {
    setPage(to);
    top.current?.scrollIntoView({ block: "start" });
  }
  const pager = total > 12 && (
    <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-4 text-sm text-muted-foreground">
      <label className="flex items-center gap-2">
        <select
          value={limit}
          aria-label="Items per page"
          className="h-9"
          onChange={(e) => {
            setLimit(e.target.value);
            move(0);
          }}
        >
          {sizes.map((size) => (
            <option key={size}>{size}</option>
          ))}
        </select>
        <span className="hidden sm:inline">per page</span>
      </label>
      <div className="flex items-center gap-2">
        <span role="status">
          {start + 1}–{end} of {total}
        </span>
        <Button
          size="icon-sm"
          variant="outline"
          aria-label="Previous page"
          disabled={!index}
          onClick={() => move(index - 1)}
        >
          <ChevronLeft />
        </Button>
        <Button
          size="icon-sm"
          variant="outline"
          aria-label="Next page"
          disabled={index + 1 >= pages}
          onClick={() => move(index + 1)}
        >
          <ChevronRight />
        </Button>
      </div>
    </div>
  );
  return { items: items.slice(start, end), top, pager };
}
