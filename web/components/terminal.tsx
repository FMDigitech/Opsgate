"use client";

import { useEffect, useRef, useState } from "react";
import "@xterm/xterm/css/xterm.css";

// Terminale web: binario = tasti/output, testo JSON = ridimensionamento. xterm si importa a runtime perché usa window.
export function Terminal({
  hostId,
  endpoint,
}: { hostId: number; endpoint?: never } | { hostId?: never; endpoint: string }) {
  const path = endpoint ?? `/hosts/${hostId}/terminal`;
  const box = useRef<HTMLDivElement>(null);
  const [status, setStatus] = useState<"connecting" | "open" | "closed">("connecting");
  const [reason, setReason] = useState("");

  useEffect(() => {
    let disposed = false;
    let cleanup = () => {};
    (async () => {
      const [{ Terminal: XTerm }, { FitAddon }] = await Promise.all([
        import("@xterm/xterm"),
        import("@xterm/addon-fit"),
      ]);
      if (disposed || !box.current) return;
      const term = new XTerm({
        cursorBlink: true,
        fontSize: 13,
        fontFamily: "ui-monospace, Menlo, monospace",
        theme: { background: "#090a0b", foreground: "#fafafa", cursor: "#ff8126", selectionBackground: "#ff812640" },
      });
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(box.current);
      // The focused terminal owns Escape (for editors and pagers), even in a dialog.
      term.attachCustomKeyEventHandler((event) => {
        if (event.key === "Escape") event.preventDefault();
        return true;
      });
      fit.fit();

      const proto = location.protocol === "https:" ? "wss" : "ws";
      const url = new URL("/api" + path, location.origin);
      url.protocol = proto;
      url.searchParams.set("cols", String(term.cols));
      url.searchParams.set("rows", String(term.rows));
      const ws = new WebSocket(url);
      ws.binaryType = "arraybuffer";
      const enc = new TextEncoder();
      ws.onopen = () => setStatus("open");
      ws.onmessage = (e) => term.write(new Uint8Array(e.data as ArrayBuffer));
      ws.onclose = (e) => {
        if (disposed) return;
        setStatus("closed");
        setReason(e.reason || (e.code !== 1000 ? "Connection failed. Check access and the available shell." : ""));
        term.write("\r\n\x1b[33m[disconnected]\x1b[0m\r\n");
      };
      term.onData((d) => ws.readyState === WebSocket.OPEN && ws.send(enc.encode(d)));
      term.onResize(
        ({ cols, rows }) => ws.readyState === WebSocket.OPEN && ws.send(JSON.stringify({ type: "resize", cols, rows })),
      );
      const observer = new ResizeObserver(() => fit.fit());
      observer.observe(box.current);
      term.focus();
      cleanup = () => {
        observer.disconnect();
        ws.close();
        term.dispose();
      };
    })();
    return () => {
      disposed = true;
      cleanup();
    };
  }, [path]);

  return (
    <div className="terminal space-y-2">
      <p className="text-xs text-muted-foreground">
        {status === "connecting" && "Connecting…"}
        {status === "open" && "Connected. OpsGate records the start and end of this session. Keystrokes are private."}
        {status === "closed" && (reason ? `Closed: ${reason}` : "Closed")}
      </p>
      <div
        ref={box}
        className="terminal-screen h-[clamp(16rem,58dvh,48rem)] overflow-hidden rounded-lg border border-input bg-background p-3"
      />
    </div>
  );
}
