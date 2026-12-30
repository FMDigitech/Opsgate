import { LockKeyhole, ShieldCheck } from "lucide-react";
import type { Profile, Tag } from "@/lib/api";

export function TagBadge({ tag }: { tag: Tag }) {
  return (
    <span className="inline-flex min-w-0 max-w-full items-center gap-1.5 rounded-md border bg-muted px-2 py-1 text-xs text-secondary-foreground">
      <span className="size-2 shrink-0 rounded-full" style={{ backgroundColor: tag.color }} />
      <span className="truncate" title={tag.name}>
        {tag.name}
      </span>
    </span>
  );
}

export function ProfileLabel({ profile }: { profile: Profile }) {
  return profile === "trusted" ? (
    <span className="inline-flex items-center gap-1.5 text-[13px] text-success">
      <ShieldCheck className="size-4" />
      Trusted
    </span>
  ) : (
    <span className="inline-flex items-center gap-1.5 text-[13px] text-secondary-foreground">
      <LockKeyhole className="size-4" />
      Restricted
    </span>
  );
}
