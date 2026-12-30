"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Badge } from "@/components/ui/badge";
import { Check, Copy, Plus, TicketCheck } from "lucide-react";
import { Dialog } from "@/components/ui/dialog";
import { EmptyState, PageHeader } from "@/components/ui/page";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api, type ApiToken, type TokenLevel } from "@/lib/api";
import { useUser } from "@/lib/user-context";
import { copyText } from "@/lib/utils";

const LEVELS: { value: TokenLevel; label: string; description: string }[] = [
  { value: "read", label: "Read", description: "Read-only commands and inventory" },
  {
    value: "exec",
    label: "Execute",
    description: "Changes run immediately on trusted hosts. Other hosts require approval.",
  },
  {
    value: "privileged",
    label: "Privileged",
    description:
      "Runs routine sudo, container stop/restart and file overwrites immediately on trusted hosts. Sensitive/destructive commands and restricted hosts require approval.",
  },
];

export default function TokensPage() {
  const router = useRouter();
  const isAdmin = useUser().role === "admin";
  const [items, setItems] = useState<ApiToken[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [adding, setAdding] = useState(false);
  const [formError, setFormError] = useState("");
  const [busy, setBusy] = useState(false);
  const [name, setName] = useState("");
  const [level, setLevel] = useState<TokenLevel>("read");
  const [created, setCreated] = useState("");
  const [snippetTab, setSnippetTab] = useState<"claude-code" | "json" | "mcp-remote">("claude-code");
  const [copied, setCopied] = useState("");

  function copy(key: string, text: string) {
    copyText(text).then((done) => {
      if (!done) return setError("The browser did not allow the copy: select the text and copy it by hand.");
      setCopied(key);
      window.setTimeout(() => setCopied((cur) => (cur === key ? "" : cur)), 1800);
    });
  }

  const load = useCallback(() => {
    api<ApiToken[]>("/tokens")
      .then((list) => {
        setItems(list);
        setError("");
      })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false));
  }, []);
  useEffect(() => {
    if (!isAdmin) router.replace("/hosts/");
    else load();
  }, [isAdmin, load, router]);

  async function add(e: React.FormEvent) {
    e.preventDefault();
    setFormError("");
    setBusy(true);
    try {
      const res = await api<{ token: string }>("/tokens", { method: "POST", body: { name, level } });
      setCreated(res.token);
      setName("");
      setLevel("read");
      setAdding(false);
      load();
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "Failed");
    } finally {
      setBusy(false);
    }
  }

  async function revoke(t: ApiToken) {
    if (!confirm(`Revoke token "${t.name}"? Clients using it stop working immediately.`)) return;
    try {
      await api(`/tokens/${t.id}`, { method: "DELETE" });
      load();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed");
    }
  }

  if (!isAdmin) return null;
  const url = typeof window === "undefined" ? "http://localhost:8080/mcp" : `${window.location.origin}/mcp`;
  const tokenVal = created || "ogt_YOUR_TOKEN";
  const snippets = {
    "claude-code": `claude mcp add --transport http opsgate ${url} --header "Authorization: Bearer ${tokenVal}"`,
    json: JSON.stringify(
      {
        mcpServers: {
          opsgate: {
            url,
            headers: { Authorization: `Bearer ${tokenVal}` },
          },
        },
      },
      null,
      2,
    ),
    "mcp-remote": `npx mcp-remote ${url} --header "Authorization: Bearer ${tokenVal}"`,
  };
  return (
    <section className="space-y-6">
      <PageHeader title="MCP tokens" description="Connect clients and manage their access">
        <Button onClick={() => setAdding(true)}>
          <Plus /> New token
        </Button>
      </PageHeader>
      <p className="text-sm text-muted-foreground">
        Connect AI clients to <code className="text-secondary-foreground">{url}</code> with a token. For access over the
        internet, use HTTPS as described in <code>docs/mcp.md</code>.
      </p>
      {loading && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading tokens…
        </p>
      )}
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      {created && (
        <Card>
          <CardHeader>
            <CardTitle className="text-base">Copy your token now. It appears only once.</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3">
            <div className="flex items-center gap-2">
              <pre className="flex-1 overflow-auto rounded bg-muted p-2 font-mono text-sm">{created}</pre>
              <Button variant="outline" size="sm" onClick={() => copy("token", created)}>
                {copied === "token" ? <Check /> : <Copy />}
                {copied === "token" ? "Copied" : "Copy"}
              </Button>
            </div>
            <Button variant="outline" size="sm" onClick={() => setCreated("")}>
              I saved it
            </Button>
          </CardContent>
        </Card>
      )}
      <Card>
        <CardHeader className="space-y-2">
          <CardTitle>Client setup snippets</CardTitle>
          <div className="tab-list" role="group" aria-label="MCP client snippet">
            {(
              [
                ["claude-code", "Claude Code"],
                ["json", "Claude Desktop / Cursor"],
                ["mcp-remote", "mcp-remote"],
              ] as const
            ).map(([k, label]) => (
              <button
                key={k}
                type="button"
                className="tab"
                aria-pressed={snippetTab === k}
                onClick={() => setSnippetTab(k)}
              >
                {label}
              </button>
            ))}
          </div>
        </CardHeader>
        <CardContent className="space-y-2">
          <div className="relative">
            <pre className="overflow-auto rounded-lg border bg-background p-4 pt-14 font-mono text-[13px] leading-6 whitespace-pre-wrap [overflow-wrap:anywhere] sm:pt-4 sm:pr-28">
              {snippets[snippetTab]}
            </pre>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="absolute right-2 top-2"
              onClick={() => copy(snippetTab, snippets[snippetTab])}
            >
              {copied === snippetTab ? <Check /> : <Copy />}
              {copied === snippetTab ? "Copied" : "Copy"}
            </Button>
          </div>
        </CardContent>
      </Card>
      {items.length > 0 ? (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Level</TableHead>
              <TableHead>Created</TableHead>
              <TableHead>Last used</TableHead>
              <TableHead>
                <span className="sr-only">Actions</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((t) => (
              <TableRow key={t.id}>
                <TableCell data-label="Name">{t.name}</TableCell>
                <TableCell data-label="Level">
                  <Badge variant={t.level === "read" ? "secondary" : "default"}>{t.level}</Badge>
                </TableCell>
                <TableCell data-label="Created">{new Date(t.created_at).toLocaleString()}</TableCell>
                <TableCell data-label="Last used">
                  {t.last_used_at ? new Date(t.last_used_at).toLocaleString() : "never"}
                </TableCell>
                <TableCell className="text-right">
                  {t.revoked_at ? (
                    <Badge variant="outline">revoked</Badge>
                  ) : (
                    <Button variant="ghost" size="sm" onClick={() => revoke(t)}>
                      Revoke
                    </Button>
                  )}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      ) : (
        !loading && !error && <EmptyState icon={TicketCheck} title="No tokens created" />
      )}
      {adding && (
        <Dialog
          title="New token"
          onDismiss={() => {
            if (busy) return;
            setAdding(false);
            setFormError("");
            setName("");
            setLevel("read");
          }}
        >
          <form onSubmit={add} className="grid gap-4 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="name">Name</Label>
              <Input
                data-initial-focus
                id="name"
                required
                maxLength={100}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="claude-code on my laptop"
              />
            </div>
            <div className="space-y-2">
              <Label htmlFor="level">Level</Label>
              <select
                id="level"
                value={level}
                onChange={(e) => setLevel(e.target.value as TokenLevel)}
                className="w-full"
              >
                {LEVELS.map((l) => (
                  <option key={l.value} value={l.value} className="bg-background">
                    {l.label}
                  </option>
                ))}
              </select>
            </div>
            <p className="text-sm text-muted-foreground sm:col-span-2">
              {LEVELS.find((l) => l.value === level)?.description}
            </p>
            <div className="space-y-3 sm:col-span-2">
              {formError && <p role="alert">{formError}</p>}
              <Button type="submit" disabled={busy}>
                Create token
              </Button>
            </div>
          </form>
        </Dialog>
      )}
    </section>
  );
}
