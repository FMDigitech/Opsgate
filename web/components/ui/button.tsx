import * as React from "react";
import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

const buttonVariants = cva(
  "inline-flex shrink-0 items-center justify-center gap-2 rounded-md text-sm font-semibold transition-colors disabled:pointer-events-none disabled:opacity-50 [&_svg]:pointer-events-none",
  {
    variants: {
      variant: {
        default: "bg-primary font-bold text-primary-foreground hover:bg-[#ff9a54] active:bg-[#f57820]",
        destructive: "border border-destructive/20 bg-destructive/5 text-destructive hover:bg-destructive/15",
        outline: "border border-input bg-transparent hover:bg-accent hover:border-foreground/50",
        secondary: "bg-secondary text-secondary-foreground hover:bg-accent",
        ghost: "text-secondary-foreground hover:bg-accent hover:text-primary",
        link: "text-primary underline-offset-4 hover:underline",
      },
      size: {
        default: "min-h-10 px-3.5 py-2 sm:min-h-9",
        sm: "min-h-9 gap-1.5 px-3 py-1 sm:min-h-8",
        lg: "min-h-11 px-5 py-2",
        icon: "size-10 sm:size-9",
        "icon-sm": "size-9 sm:size-8",
        "icon-lg": "size-11",
      },
    },
    defaultVariants: { variant: "default", size: "default" },
  },
);

function Button({
  className,
  variant,
  size,
  asChild = false,
  ...props
}: React.ComponentProps<"button"> & VariantProps<typeof buttonVariants> & { asChild?: boolean }) {
  const Comp = asChild ? Slot : "button";
  return <Comp data-slot="button" className={cn(buttonVariants({ variant, size, className }))} {...props} />;
}

export { Button, buttonVariants };
