import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

export function Input({ className, ...props }: ComponentProps<"input">) {
  return (
    <input
      data-slot="input"
      className={cn(
        "min-h-10 w-full px-3 py-1.5 placeholder:text-muted-foreground sm:min-h-9 aria-invalid:border-destructive",
        className,
      )}
      {...props}
    />
  );
}
