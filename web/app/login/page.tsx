"use client";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Button } from "@/components/ui/button";
import { ArrowRight, Eye, EyeOff, LockKeyhole, Mail } from "lucide-react";
import { Brand } from "@/components/brand";
import { Rack } from "@/components/rack";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";

const LOCAL = "0"; // the accounts kept in OpsGate
const LAST = "opsgate.login.realm";

export default function LoginPage() {
  const router = useRouter();
  const [needsSetup, setNeedsSetup] = useState(false);
  const [directories, setDirectories] = useState<{ id: number; name: string }[]>([]);
  const [realm, setRealm] = useState(LOCAL);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [visible, setVisible] = useState(false);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let active = true;
    api<{ needs_setup?: boolean; directories?: { id: number; name: string }[] }>("/auth/setup")
      .then((res) => {
        if (!active) return;
        if (res?.needs_setup) setNeedsSetup(true);
        const list = res?.directories ?? [];
        if (!list.length) return;
        let last: string | null = null;
        try {
          last = localStorage.getItem(LAST);
        } catch {}
        setDirectories(list);
        setRealm(last === LOCAL || list.some((d) => String(d.id) === last) ? last! : String(list[0].id));
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, []);

  function finishAuth() {
    // Return to OAuth consent if that is where the user came from; no open redirects.
    const next = new URLSearchParams(window.location.search).get("next");
    if (next?.startsWith("/oauth/authorize?")) {
      window.location.assign(next);
      return;
    }
    router.replace("/overview/");
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    if (needsSetup) {
      if (password.length < 12) {
        setError("Password must be at least 12 characters.");
        return;
      }
      if (password !== confirm) {
        setError("Passwords do not match.");
        return;
      }
    }
    setBusy(true);
    try {
      if (needsSetup) {
        await api("/auth/setup", { method: "POST", body: { email, password } });
      } else {
        await api("/auth/login", {
          method: "POST",
          body: { email, password, ...(directories.length && { realm: Number(realm) }) },
        });
        try {
          localStorage.setItem(LAST, realm);
        } catch {}
      }
      finishAuth();
    } catch (err) {
      const msg = err instanceof Error ? err.message : needsSetup ? "Setup failed" : "Login failed";
      if (needsSetup && msg.toLowerCase().includes("already completed")) {
        setNeedsSetup(false);
        setConfirm("");
        setError("An administrator account already exists. Please sign in.");
      } else {
        setError(msg);
      }
      setBusy(false);
    }
  }

  return (
    <main className="grid min-h-dvh bg-background lg:grid-cols-[minmax(28rem,46%)_1fr]">
      <div className="flex min-w-0 flex-col px-5 py-8 sm:p-12">
        <div className="mx-auto my-auto w-full max-w-[24rem] py-4">
          <div className="flex items-center justify-between">
            <Brand />
            <Rack className="w-[30%] max-w-28 lg:hidden" />
          </div>
          <header className="mt-6 mb-8 space-y-2 lg:mt-12">
            <h1 className="text-3xl">{needsSetup ? "Create administrator" : "Sign in"}</h1>
            <p className="text-base text-muted-foreground">
              {needsSetup
                ? "Set up the first administrator account for your OpsGate console"
                : "Access your OpsGate server console"}
            </p>
          </header>
          <form onSubmit={submit} className="space-y-5">
            {!needsSetup && directories.length > 0 && (
              <div className="space-y-2">
                <Label htmlFor="realm">Sign in with</Label>
                <select
                  id="realm"
                  className="h-12 w-full bg-card"
                  value={realm}
                  onChange={(e) => {
                    setRealm(e.target.value);
                    setError("");
                  }}
                >
                  {directories.map((d) => (
                    <option key={d.id} value={d.id}>
                      Domain {d.name}
                    </option>
                  ))}
                  <option value={LOCAL}>Local OpsGate account</option>
                </select>
              </div>
            )}
            <div className="space-y-2">
              <Label htmlFor="email">{needsSetup ? "Administrator email" : realm === LOCAL ? "Email or username" : "Domain username or email"}</Label>
              <div className="relative">
                <Mail className="pointer-events-none absolute top-1/2 left-4 -translate-y-1/2 text-muted-foreground" />
                <Input
                  id="email"
                  type={needsSetup ? "email" : "text"}
                  autoComplete={needsSetup ? "email" : "username"}
                  required
                  value={email}
                  placeholder={needsSetup ? "admin@example.com" : realm === LOCAL ? "name@example.com" : "name.surname"}
                  className="h-12 bg-card pl-12 sm:h-12"
                  onChange={(e) => setEmail(e.target.value)}
                />
              </div>
            </div>
            <div className="space-y-2">
              <Label htmlFor="password">Password</Label>
              <div className="relative">
                <LockKeyhole className="pointer-events-none absolute top-1/2 left-4 -translate-y-1/2 text-muted-foreground" />
                <Input
                  id="password"
                  type={visible ? "text" : "password"}
                  autoComplete={needsSetup ? "new-password" : "current-password"}
                  minLength={needsSetup ? 12 : undefined}
                  required
                  value={password}
                  className="h-12 bg-card px-12 sm:h-12"
                  onChange={(e) => setPassword(e.target.value)}
                />
                <Button
                  type="button"
                  className="absolute top-0 right-0"
                  variant="ghost"
                  size="icon-lg"
                  aria-label={visible ? "Hide password" : "Show password"}
                  onClick={() => setVisible(!visible)}
                >
                  {visible ? <EyeOff /> : <Eye />}
                </Button>
              </div>
              {needsSetup && <p className="text-xs text-muted-foreground">At least 12 characters.</p>}
            </div>
            {needsSetup && (
              <div className="space-y-2">
                <Label htmlFor="confirm">Confirm password</Label>
                <div className="relative">
                  <LockKeyhole className="pointer-events-none absolute top-1/2 left-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    id="confirm"
                    type={visible ? "text" : "password"}
                    autoComplete="new-password"
                    minLength={12}
                    required
                    value={confirm}
                    className="h-12 bg-card pl-12 sm:h-12"
                    onChange={(e) => setConfirm(e.target.value)}
                  />
                </div>
              </div>
            )}
            {error && <p role="alert">{error}</p>}
            <Button type="submit" className="mt-2 w-full text-base" size="lg" disabled={busy}>
              {needsSetup ? (busy ? "Creating account…" : "Create administrator") : busy ? "Signing in…" : "Sign in"}{" "}
              <ArrowRight />
            </Button>
          </form>
        </div>
      </div>
      <div className="hidden items-center justify-center border-l bg-sidebar p-8 lg:flex" aria-hidden="true">
        <Rack className="w-full max-w-[42rem]" />
      </div>
    </main>
  );
}
