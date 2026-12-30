import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

const styles = {
  default: "bg-success/10 text-success",
  secondary: "bg-secondary text-secondary-foreground",
  warning: "bg-amber-400/10 text-amber-300",
  destructive: "bg-destructive/10 text-destructive",
  outline: "border text-secondary-foreground",
};

export function Badge({
  className,
  variant = "default",
  ...props
}: ComponentProps<"span"> & { variant?: keyof typeof styles }) {
  return (
    <span
      data-slot="badge"
      className={cn(
        "inline-flex w-fit items-center gap-1.5 rounded px-2 py-1 text-xs font-medium",
        styles[variant],
        className,
      )}
      {...props}
    />
  );
}
