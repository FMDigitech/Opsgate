"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { Bot, Plus, Send, Settings2, Square, Trash2 } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { ChatMarkdown } from "@/components/chat-markdown";
import { PageHeader } from "@/components/ui/page";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api, type AiSettings, type ChatMessage, type ChatSession, type ChatStep } from "@/lib/api";
import { useUser } from "@/lib/user-context";

const PRESETS = {
  anthropic: { url: "https://api.anthropic.com", model: "claude-sonnet-5-5" },
  openai: { url: "https://api.openai.com/v1", model: "gpt-4.1" },
} as const;

const QUICK_PROVIDERS: { label: string; provider: "anthropic" | "openai"; url: string; model: string }[] = [
  { label: "Anthropic", provider: "anthropic", url: "https://api.anthropic.com", model: "claude-sonnet-5-5" },
  { label: "OpenAI", provider: "openai", url: "https://api.openai.com/v1", model: "gpt-4.1" },
  { label: "Ollama (Docker)", provider: "openai", url: "http://host.docker.internal:11434/v1", model: "llama3.1" },
  { label: "LM Studio", provider: "openai", url: "http://host.docker.internal:1234/v1", model: "local-model" },
  { label: "OpenRouter", provider: "openai", url: "https://openrouter.ai/api/v1", model: "anthropic/claude-sonnet-4" },
  {
    label: "Gemini (OpenAI-compat)",
    provider: "openai",
    url: "https://generativelanguage.googleapis.com/v1beta/openai",
    model: "gemini-2.5-flash",
  },
];

const QUICK_PROMPTS = [
  "Give me an overview of Proxmox nodes, SSH hosts, Docker and alerts",
  "Summarize recent errors, firing alerts and unreachable targets",
  "Check backup jobs and latest restore verification results",
  "List pending approval requests",
];

function Settings({ initial, onSaved }: { initial: AiSettings; onSaved: () => void }) {
  const [provider, setProvider] = useState<"anthropic" | "openai">(
    (initial.provider as "anthropic" | "openai") || "anthropic",
  );
  const [baseUrl, setBaseUrl] = useState(initial.base_url ?? "");
  const [model, setModel] = useState(initial.model ?? "");
  const [apiKey, setApiKey] = useState("");
  const [msg, setMsg] = useState("");
  const [testing, setTesting] = useState(false);

  async function save(clearKey = false) {
    setMsg("");
    try {
      await api("/ai/settings", {
        method: "PUT",
        body: { provider, base_url: baseUrl, model, api_key: apiKey, clear_key: clearKey },
      });
      setApiKey(""); // la chiave non resta nella pagina
      setMsg(clearKey ? "Key removed." : "Saved.");
      onSaved();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : "Failed");
    }
  }

  async function testConn() {
    setTesting(true);
    setMsg("");
    try {
      const res = await api<{ ok: boolean; latency_ms?: number; error?: string }>("/ai/test", {
        method: "POST",
        body: { provider, base_url: baseUrl, model, api_key: apiKey },
      });
      setMsg(res.ok ? `Connected (${res.latency_ms ?? 0} ms).` : `Test failed: ${res.error ?? "unknown error"}`);
    } catch (err) {
      setMsg(err instanceof Error ? err.message : "Test failed");
    } finally {
      setTesting(false);
    }
  }

  return (
    <div className="space-y-4">
      <div className="space-y-1.5">
        <p className="text-xs font-medium text-muted-foreground">Quick presets</p>
        <div className="flex flex-wrap gap-1.5">
          {QUICK_PROVIDERS.map((p) => (
            <Button
              key={p.label}
              type="button"
              size="sm"
              variant="outline"
              onClick={() => {
                setProvider(p.provider);
                setBaseUrl(p.url);
                setModel(p.model);
                setMsg("");
              }}
            >
              {p.label}
            </Button>
          ))}
        </div>
      </div>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          save();
        }}
        className="grid min-w-0 gap-3"
      >
        <Label htmlFor="provider">Provider</Label>
        <select
          id="provider"
          className="w-full"
          value={provider}
          onChange={(e) => {
            const p = e.target.value as "anthropic" | "openai";
            setProvider(p);
            setBaseUrl(PRESETS[p].url);
            setModel(PRESETS[p].model);
          }}
          aria-label="Provider"
        >
          <option value="anthropic">Anthropic</option>
          <option value="openai">OpenAI-compatible</option>
        </select>
        <Label htmlFor="base-url">Base URL</Label>
        <Input
          id="base-url"
          value={baseUrl}
          onChange={(e) => setBaseUrl(e.target.value)}
          placeholder={PRESETS[provider].url}
          aria-label="Base URL"
        />
        <Label htmlFor="model">Model</Label>
        <Input
          id="model"
          value={model}
          onChange={(e) => setModel(e.target.value)}
          placeholder="Model name"
          required
          aria-label="Model"
        />
        <Label htmlFor="api-key">API key</Label>
        <Input
          id="api-key"
          type="password"
          autoComplete="off"
          value={apiKey}
          onChange={(e) => setApiKey(e.target.value)}
          placeholder={initial.key_set ? "API key saved (leave empty to keep it)" : "API key (empty for local servers)"}
          aria-label="API key"
        />
        <p className="text-xs text-muted-foreground">
          The key is stored encrypted and never shown again. For a local Ollama from inside Docker use
          http://host.docker.internal:11434/v1.
        </p>
        <div className="flex flex-wrap items-center gap-2">
          <Button type="submit" size="sm">
            Save
          </Button>
          <Button type="button" variant="outline" size="sm" disabled={testing || !model.trim()} onClick={testConn}>
            {testing ? "Testing…" : "Test connection"}
          </Button>
          {initial.key_set && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => confirm("Remove the saved API key?") && save(true)}
            >
              Remove saved key
            </Button>
          )}
          {msg && <span className="text-sm text-muted-foreground">{msg}</span>}
        </div>
      </form>
    </div>
  );
}

type Event =
  | { type: "session"; session_id: number }
  | { type: "text"; text: string }
  | { type: "tool"; tool: string }
  | { type: "step"; step: ChatStep }
  | { type: "error"; error: string }
  | { type: "done" };

export default function AiPage() {
  const isAdmin = useUser().role === "admin";
  const [showSettings, setShowSettings] = useState(false);
  const [settings, setSettings] = useState<AiSettings | null>(null);
  const [sessions, setSessions] = useState<ChatSession[]>([]);
  const [session, setSession] = useState<number | null>(null);
  const [msgs, setMsgs] = useState<ChatMessage[]>([]);
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [running, setRunning] = useState("");
  const [error, setError] = useState("");
  const end = useRef<HTMLDivElement>(null);
  const abortRef = useRef<AbortController | null>(null);

  const loadSettings = () =>
    api<AiSettings>("/ai/settings")
      .then(setSettings)
      .catch((e) => setError(e.message));
  const loadSessions = useCallback(
    () =>
      api<ChatSession[]>("/chat/sessions")
        .then(setSessions)
        .catch((e) => setError(e.message)),
    [],
  );
  useEffect(() => {
    loadSettings();
    loadSessions();
  }, [loadSessions]);
  useEffect(() => {
    if (end.current) end.current.scrollTop = end.current.scrollHeight;
  }, [msgs]);

  async function open(id: number) {
    setError("");
    api<ChatMessage[]>(`/chat/sessions/${id}`)
      .then((m) => {
        setSession(id);
        setMsgs(m);
      })
      .catch((e) => setError(e.message));
  }
  function newChat() {
    setSession(null);
    setMsgs([]);
    setError("");
  }
  async function remove(id: number) {
    if (!confirm("Delete this conversation?")) return;
    await api(`/chat/sessions/${id}`, { method: "DELETE" }).catch((e) => setError(e.message));
    if (session === id) newChat();
    loadSessions();
  }

  const last = (f: (m: ChatMessage) => ChatMessage) =>
    setMsgs((all) => all.map((m, i) => (i === all.length - 1 ? f(m) : m)));

  function handle(ev: Event) {
    if (ev.type === "session") setSession(ev.session_id);
    else if (ev.type === "text") last((m) => ({ ...m, content: m.content + ev.text }));
    else if (ev.type === "tool") setRunning(ev.tool);
    else if (ev.type === "step") {
      setRunning("");
      last((m) => ({ ...m, steps: [...(m.steps ?? []), ev.step] }));
    } else if (ev.type === "error") setError(ev.error);
  }

  async function send(e: React.FormEvent) {
    e.preventDefault();
    const message = text.trim();
    if (!message || busy) return;
    setText("");
    setBusy(true);
    setError("");
    setMsgs((m) => [...m, { role: "user", content: message }, { role: "assistant", content: "", steps: [] }]);
    const ac = new AbortController();
    abortRef.current = ac;
    try {
      const res = await fetch("/api/chat", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ session_id: session ?? 0, message }),
        signal: ac.signal,
      });
      if (!res.ok || !res.body) {
        setMsgs((m) => m.slice(0, -2));
        setError((await res.json().catch(() => null))?.error ?? `Request failed (${res.status})`);
        return;
      }
      const reader = res.body.getReader();
      const dec = new TextDecoder();
      let buf = "";
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        for (let i = buf.indexOf("\n\n"); i >= 0; i = buf.indexOf("\n\n")) {
          const line = buf.slice(0, i);
          buf = buf.slice(i + 2);
          if (line.startsWith("data: ")) handle(JSON.parse(line.slice(6)));
        }
      }
    } catch (err) {
      if (!(err instanceof DOMException && err.name === "AbortError")) {
        setError(err instanceof Error ? err.message : "Connection lost");
      }
    } finally {
      abortRef.current = null;
      setBusy(false);
      setRunning("");
      loadSessions();
    }
  }

  if (!settings?.configured) {
    return (
      <section className="console-content mx-auto w-full max-w-[96rem] flex-1 space-y-6 overflow-y-auto pb-8">
        <PageHeader
          title="AI Assistant"
          description={
            isAdmin
              ? "Your model uses the same approval rules as MCP. Sensitive/destructive commands, deletions, Proxmox actions and changes on restricted hosts need approval."
              : "Your model can read server information using your existing read-only permissions."
          }
        />
        {error && <p role="alert">{error}</p>}
        {settings && (
          <div className="max-w-2xl space-y-5 rounded-xl border bg-card p-5">
            <h2>Connect a model</h2>
            {isAdmin ? (
              <Settings initial={settings} onSaved={loadSettings} />
            ) : (
              <p className="text-sm text-muted-foreground">Ask an administrator to configure the assistant</p>
            )}
          </div>
        )}
      </section>
    );
  }

  return (
    <section className="grid h-full min-h-0 w-full min-w-0 flex-1 grid-rows-[auto_auto_minmax(0,1fr)] md:grid-cols-[15rem_minmax(0,1fr)] md:grid-rows-[auto_minmax(0,1fr)]">
      <div className="console-content col-span-full">
        <PageHeader
          title="AI Assistant"
          description={
            <>
              {settings.model ? `${settings.model} · ` : ""}
              {isAdmin ? "MCP approval rules apply" : "Read-only access to server information"}
            </>
          }
        >
          {isAdmin && (
            <Button
              type="button"
              variant="outline"
              title="Settings"
              className="mobile-icon"
              onClick={() => setShowSettings(true)}
            >
              <Settings2 /> <span className="max-sm:sr-only">Settings</span>
            </Button>
          )}
        </PageHeader>
      </div>
      {isAdmin && showSettings && (
        <Dialog title="Model settings" onDismiss={() => setShowSettings(false)}>
          <Settings initial={settings} onSaved={loadSettings} />
        </Dialog>
      )}
      <aside className="flex min-h-0 min-w-0 flex-col gap-2 border-b bg-sidebar/40 p-3 md:gap-3 md:border-r md:border-b-0 md:p-4">
        <Button size="sm" variant="outline" className="w-full shrink-0" onClick={newChat} disabled={busy}>
          <Plus />
          New conversation
        </Button>
        <ul className="max-h-[min(5rem,10dvh)] flex-1 space-y-1 overflow-y-auto empty:hidden md:max-h-none">
          {sessions.map((s) => (
            <li
              key={s.id}
              className={`flex items-center justify-between rounded-md pl-2 text-sm hover:bg-accent ${s.id === session ? "bg-primary/10 text-primary" : ""}`}
            >
              <button
                type="button"
                disabled={busy}
                className="min-w-0 flex-1 truncate py-2 text-left"
                onClick={() => open(s.id)}
                title={s.title}
              >
                {s.title}
              </button>
              <Button
                size="icon-sm"
                variant="ghost"
                disabled={busy}
                className="hover:text-destructive"
                aria-label={`Delete ${s.title}`}
                onClick={() => remove(s.id)}
              >
                <Trash2 className="size-4" />
              </Button>
            </li>
          ))}
        </ul>
      </aside>
      <div className="flex min-h-0 min-w-0 flex-col">
        {error && (
          <p role="alert" className="border-b bg-destructive/10 px-4 py-2 text-sm text-destructive sm:px-6">
            {error}
          </p>
        )}
        <div ref={end} className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-8">
          <div className="mx-auto flex min-h-full w-full max-w-5xl flex-col gap-4">
            {msgs.length === 0 && (
              <div className="my-auto flex flex-col items-center justify-center gap-4 py-4 text-center sm:py-12">
                <Bot className="size-10 text-primary" />
                <h2 className="text-2xl">Ask about your servers</h2>
                <div className="grid max-w-2xl gap-2 sm:grid-cols-2">
                  {QUICK_PROMPTS.map((prompt) => (
                    <button
                      key={prompt}
                      type="button"
                      className="rounded-lg border bg-card px-4 py-3 text-left text-sm text-secondary-foreground transition-colors hover:border-primary/60 hover:text-primary"
                      onClick={() => setText(prompt)}
                    >
                      {prompt}
                    </button>
                  ))}
                </div>
              </div>
            )}
            {msgs.map((m, i) => (
              <div
                key={i}
                className={
                  m.role === "user"
                    ? "ml-auto max-w-[85%] rounded-lg bg-accent px-4 py-3 text-sm"
                    : "w-full py-1 text-sm"
                }
              >
                {m.role === "user" ? (
                  <p className="whitespace-pre-wrap">{m.content}</p>
                ) : (
                  <ChatMarkdown content={m.content} streaming={busy && i === msgs.length - 1} />
                )}
                {m.steps && m.steps.length > 0 && (
                  <ul className="mt-2 space-y-1 border-t pt-2 text-xs text-muted-foreground">
                    {m.steps.map((s, j) => (
                      <li key={j}>
                        <code>{s.tool}</code> {s.error ? "failed" : s.pending ? "waiting for approval" : "done"}
                        {s.pending && isAdmin && (
                          <>
                            {" "}
                            ·{" "}
                            <Link href="/approvals/" className="underline">
                              open Approvals
                            </Link>
                          </>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
                {busy && running && i === msgs.length - 1 && (
                  <p className="mt-2 text-xs text-muted-foreground">
                    Running <code>{running}</code>…
                  </p>
                )}
              </div>
            ))}
          </div>
        </div>
        <div className="shrink-0 border-t px-4 py-3 sm:px-8 sm:py-4">
          <div className="mx-auto w-full max-w-5xl space-y-2">
            <form onSubmit={send} className="flex gap-2">
              <Input
                value={text}
                onChange={(e) => setText(e.target.value)}
                placeholder="Message"
                aria-label="Message"
                disabled={busy}
              />
              {busy ? (
                <Button type="button" variant="destructive" onClick={() => abortRef.current?.abort()}>
                  <Square className="size-3.5" /> Stop
                </Button>
              ) : (
                <Button type="submit" disabled={!text.trim()}>
                  <Send /> Send
                </Button>
              )}
            </form>
            <p className="text-xs text-muted-foreground">
              Conversations are encrypted on the server and visible only to you
            </p>
          </div>
        </div>
      </div>
    </section>
  );
}
