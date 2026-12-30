"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { Fullscreen, Maximize2, Minimize2, Shrink } from "lucide-react";
import { Button } from "./button";

// The Fullscreen API accepts the content of a modal, but not the dialog itself.
// Keep the children mounted so resizing never opens a second remote session.
export function SessionWindow({
  titleId,
  title,
  close,
  children,
}: {
  titleId: string;
  title: string;
  close: ReactNode;
  children: ReactNode;
}) {
  const frame = useRef<HTMLDivElement>(null);
  const drag = useRef<{ x: number; y: number; width: number; height: number } | null>(null);
  const [maximized, setMaximized] = useState(false);
  const [fullscreen, setFullscreen] = useState(false);
  const [size, setSize] = useState<{ width: number; height: number }>();
  const expanded = maximized || fullscreen;

  useEffect(() => {
    const update = () => setFullscreen(document.fullscreenElement === frame.current);
    document.addEventListener("fullscreenchange", update);
    return () => document.removeEventListener("fullscreenchange", update);
  }, []);

  async function toggleFullscreen() {
    try {
      if (document.fullscreenElement) await document.exitFullscreen();
      else await frame.current!.requestFullscreen();
    } catch {
      setMaximized(true);
    }
  }

  function resize(width: number, height: number) {
    setSize({
      width: Math.min(Math.max(360, width), window.innerWidth - 24),
      height: Math.min(Math.max(260, height), window.innerHeight - 24),
    });
  }

  const toggleLabel = maximized ? "Restore window" : "Maximize window";
  const screenLabel = fullscreen ? "Exit fullscreen" : "Enter fullscreen";
  return (
    <div ref={frame} className="session-frame" data-expanded={expanded} style={expanded ? undefined : size}>
      <div className="flex shrink-0 items-center gap-1 border-b border-input bg-sidebar p-2 pl-4">
        <h2
          id={titleId}
          title={title}
          className="min-w-0 flex-1 truncate text-base font-semibold select-none"
          onDoubleClick={() => !fullscreen && setMaximized(!maximized)}
        >
          {title}
        </h2>
        {!fullscreen && (
          <Button
            size="icon-sm"
            variant="ghost"
            title={toggleLabel}
            aria-label={toggleLabel}
            onClick={() => setMaximized(!maximized)}
          >
            {maximized ? <Minimize2 /> : <Maximize2 />}
          </Button>
        )}
        {typeof document !== "undefined" && document.fullscreenEnabled && (
          <Button
            size="icon-sm"
            variant="ghost"
            title={screenLabel}
            aria-label={screenLabel}
            onClick={toggleFullscreen}
          >
            {fullscreen ? <Shrink /> : <Fullscreen />}
          </Button>
        )}
        {close}
      </div>
      <div className="session-body flex min-h-0 flex-1 flex-col overflow-auto p-3">{children}</div>
      {!expanded && (
        <button
          type="button"
          aria-label="Resize window"
          title="Drag or use arrow keys to resize. Double-click to reset."
          className="absolute right-0 bottom-0 flex size-6 touch-none items-end justify-end cursor-nwse-resize text-muted-foreground hover:text-primary"
          onPointerDown={(e) => {
            if (e.button !== 0) return;
            e.currentTarget.setPointerCapture(e.pointerId);
            const { width, height } = frame.current!.getBoundingClientRect();
            drag.current = { x: e.clientX, y: e.clientY, width, height };
          }}
          onPointerMove={(e) => {
            const start = drag.current;
            if (start && e.currentTarget.hasPointerCapture(e.pointerId)) {
              // The browser keeps modal dialogs centered, so the opposite edge moves too.
              resize(start.width + 2 * (e.clientX - start.x), start.height + 2 * (e.clientY - start.y));
            }
          }}
          onLostPointerCapture={() => {
            drag.current = null;
          }}
          onDoubleClick={() => setSize(undefined)}
          onKeyDown={(e) => {
            const { width, height } = frame.current!.getBoundingClientRect();
            const dx = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
            const dy = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
            if (dx || dy) {
              e.preventDefault();
              resize(width + dx * 32, height + dy * 32);
            }
          }}
        >
          <svg width="16" height="16" aria-hidden="true">
            <path d="M2 12 12 2 M7 12 12 7" stroke="currentColor" strokeWidth="1.5" />
          </svg>
        </button>
      )}
    </div>
  );
}
