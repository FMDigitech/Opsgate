"use client";

import { useLayoutEffect, useId, useRef, type ReactNode, type MouseEvent } from "react";
import { X } from "lucide-react";
import { cn } from "@/lib/utils";
import { Button } from "./button";
import { SessionWindow } from "./session-window";

function backdrop(event: MouseEvent<HTMLDialogElement>) {
  if (event.target !== event.currentTarget || event.button !== 0) return false;
  const { left, top, right, bottom } = event.currentTarget.getBoundingClientRect();
  return event.clientX < left || event.clientX >= right || event.clientY < top || event.clientY >= bottom;
}

export function Dialog({
  title,
  onDismiss,
  children,
  className,
  resizable = false,
}: {
  title: string;
  onDismiss: () => void;
  children: ReactNode;
  className?: string;
  resizable?: boolean;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const outside = useRef(false);
  const edited = useRef(false);
  const titleId = useId();
  useLayoutEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    dialog.querySelector<HTMLElement>("[data-initial-focus]")?.focus();
    return () => dialog.close();
  }, []);

  const close = (
    <Button type="button" size="icon-sm" variant="ghost" aria-label="Close" title="Close" onClick={onDismiss}>
      <X />
    </Button>
  );
  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      className={resizable ? "session-window" : cn("max-w-xl p-4 sm:p-6", className)}
      onCancel={(event) => {
        event.preventDefault();
        if (event.target === event.currentTarget && !document.fullscreenElement) onDismiss();
      }}
      onChangeCapture={(event) => {
        if (
          event.target instanceof Element &&
          event.target.closest("form") &&
          event.target.closest("dialog") === ref.current
        )
          edited.current = true;
      }}
      onPointerDown={(event) => {
        outside.current = backdrop(event);
      }}
      onPointerCancel={() => {
        outside.current = false;
      }}
      onPointerUp={(event) => {
        outside.current = outside.current && backdrop(event);
      }}
      onClick={(event) => {
        // Both ends must be outside. Selecting text, dragging and scrolling are not dismissals.
        const dismiss = outside.current && backdrop(event);
        outside.current = false;
        if (dismiss && (!edited.current || window.confirm("Discard your changes?"))) onDismiss();
      }}
    >
      {resizable ? (
        <SessionWindow titleId={titleId} title={title} close={close}>
          {children}
        </SessionWindow>
      ) : (
        <>
          <div className="mb-4 flex items-center justify-between gap-3 border-b pb-3">
            <h2 id={titleId} className="min-w-0 text-xl font-bold tracking-tight">
              {title}
            </h2>
            {close}
          </div>
          {children}
        </>
      )}
    </dialog>
  );
}
