"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import {
  Activity,
  Box,
  ChevronDown,
  ChevronRight,
  CircleCheck,
  Database,
  FileText,
  House,
  KeyRound,
  Layers,
  Lock,
  LogOut,
  Menu,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Server,
  Settings,
  Sparkles,
  Tags,
  TicketCheck,
  Users,
  type LucideIcon,
} from "lucide-react";
import { Brand } from "@/components/brand";
import { Button } from "@/components/ui/button";
import { useChoice } from "@/components/ui/inventory";
import { Dialog } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { UpdateNotice } from "@/components/update-notice";
import { api, can, type Host, type Section, type User } from "@/lib/api";
import { DashboardContext, useDashboard } from "@/lib/dashboard";
import { UserContext, useUser } from "@/lib/user-context";
import { cn } from "@/lib/utils";

type Destination = {
  href: string;
  label: string;
  icon: LucideIcon;
  adminOnly?: boolean;
  needs?: Section[]; // any of these sections
  detail?: string;
};
const sections: { title: string; links: Destination[] }[] = [
  {
    title: "Infrastructure",
    links: [
      { href: "/overview/", label: "Overview", icon: House },
      { href: "/hosts/", label: "Hosts", icon: Server, needs: ["hosts"] },
      { href: "/monitoring/", label: "Monitoring", icon: Activity, needs: ["monitoring"] },
      { href: "/containers/", label: "Containers", icon: Box, needs: ["containers", "kubernetes"] },
      { href: "/proxmox/", label: "Proxmox", icon: Layers, needs: ["proxmox"] },
    ],
  },
  {
    title: "Operations",
    links: [
      { href: "/backups/", label: "Backups", icon: Database, needs: ["backups"] },
      { href: "/approvals/", label: "Approvals", icon: CircleCheck, adminOnly: true },
      { href: "/audit/", label: "Audit log", icon: FileText, needs: ["audit"] },
      { href: "/ai/", label: "AI Assistant", icon: Sparkles, needs: ["ai"] },
    ],
  },
  {
    title: "Management",
    links: [
      { href: "/groups/", label: "Folders, groups & tags", icon: Tags, needs: ["hosts"] },
      { href: "/credentials/", label: "Credentials", icon: KeyRound, needs: ["credentials"] },
      { href: "/tokens/", label: "MCP tokens", icon: TicketCheck, adminOnly: true },
      { href: "/users/", label: "Users", icon: Users, adminOnly: true },
    ],
  },
];

function QuickSearch({ links, close }: { links: Destination[]; close: () => void }) {
  const [hosts, setHosts] = useState<Host[]>([]);
  const [query, setQuery] = useState("");
  const [error, setError] = useState("");
  const [active, setActive] = useState(0);
  const router = useRouter();
  const user = useUser();
  useEffect(() => {
    if (!can(user, "hosts")) return;
    api<Host[]>("/hosts")
      .then(setHosts)
      .catch(() => setError("Could not load hosts"));
  }, [user]);
  const results: Destination[] = [
    ...links,
    ...hosts.map((h) => ({ href: `/host/?id=${h.id}`, label: h.name, detail: h.address, icon: Server })),
  ].filter((item) => `${item.label} ${item.detail ?? ""}`.toLowerCase().includes(query.trim().toLowerCase()));
  useEffect(() => {
    document.getElementById(`result-${active}`)?.scrollIntoView({ block: "nearest" });
  }, [active, query]);

  return (
    <Dialog title="Quick search" onDismiss={close}>
      <Input
        data-initial-focus
        aria-label="Search pages and hosts"
        placeholder="Search pages and hosts"
        value={query}
        onChange={(e) => {
          setActive(0);
          setQuery(e.target.value);
        }}
        role="combobox"
        aria-expanded="true"
        aria-controls="search-results"
        aria-activedescendant={results[active] ? `result-${active}` : undefined}
        onKeyDown={(e) => {
          if (!results.length || e.nativeEvent.isComposing) return;
          if (e.key === "Enter") {
            // Focus returns to the search trigger when the dialog closes.
            e.preventDefault();
            router.push(results[active].href);
            close();
          }
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            setActive((active + (e.key === "ArrowDown" ? 1 : -1) + results.length) % results.length);
          }
        }}
      />
      {error && (
        <p className="mt-2" role="alert">
          {error}
        </p>
      )}
      <div
        id="search-results"
        role="listbox"
        aria-label="Results"
        className="mt-3 max-h-[48dvh] space-y-1 overflow-y-auto"
      >
        {results.map(({ label, detail, href, icon: Icon }, index) => (
          <Link
            key={href}
            href={href}
            onClick={close}
            id={`result-${index}`}
            role="option"
            aria-selected={index === active}
            tabIndex={-1}
            className="flex min-h-11 items-center gap-3 rounded-md px-3 text-sm hover:bg-muted aria-selected:bg-primary/15 aria-selected:text-primary aria-selected:[&>svg]:text-primary"
          >
            <Icon className="text-muted-foreground" />
            <span className="truncate">{label}</span>
            <span className="ml-auto truncate font-mono text-xs text-muted-foreground">{detail}</span>
            <ChevronRight className="text-muted-foreground" />
          </Link>
        ))}
      </div>
      {!results.length && <p className="py-4 text-center text-sm text-muted-foreground">No matching pages or hosts</p>}
    </Dialog>
  );
}

function NavSection({ title, active, children }: { title: string; active: boolean; children: React.ReactNode }) {
  if (title === "Management") {
    return (
      <details className="nav-section group" open={active}>
        <summary
          title={title}
          className="flex min-h-9 cursor-pointer list-none items-center gap-3 rounded-md px-3.5 text-sm text-secondary-foreground hover:bg-muted"
        >
          <Settings />
          <span>{title}</span>
          <ChevronDown className="ml-auto group-open:rotate-180" />
        </summary>
        {children}
      </details>
    );
  }
  return (
    <div className="nav-section">
      <p className="mb-2 px-3 text-xs font-medium text-muted-foreground">{title}</p>
      {children}
    </div>
  );
}

export default function AppLayout({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  const pathname = usePathname();
  const [user, setUser] = useState<User | null>(null);
  const [overlay, setOverlay] = useState<"nav" | "search" | "password" | null>(null);
  const dashboard = useDashboard(user && !user.must_change_password ? pathname : null);
  const badges = {
    approvals: dashboard.data?.approvals?.pending_count ?? 0,
    alerts: dashboard.data?.monitoring?.alerts_firing ?? 0,
  };
  const [error, setError] = useState("");
  const close = () => setOverlay(null);

  useEffect(() => {
    api<User>("/auth/me")
      .then(setUser)
      .catch(() => router.replace("/login/"));
  }, [router]);

  useEffect(() => {
    const page = sections.flatMap((section) => section.links).find((link) => link.href === pathname);
    document.title = `${page?.label ?? "Host details"} · OpsGate`;
    return () => {
      document.title = "OpsGate";
    };
  }, [pathname]);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== "k") return;
      if (document.querySelector("dialog[open]") || (event.target instanceof Element && event.target.closest(".xterm")))
        return;
      event.preventDefault();
      setOverlay("search");
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  async function logout() {
    try {
      await api("/auth/logout", { method: "POST" });
      router.replace("/login/");
    } catch {
      setError("Sign out failed. Try again.");
    }
  }

  if (!user)
    return (
      <main className="grid min-h-dvh place-items-center">
        <Brand />
      </main>
    );
  // Generated first-admin password: nothing else is usable until it is replaced.
  if (user.must_change_password)
    return (
      <main className="min-h-dvh">
        <ChangePasswordDialog close={logout} forced />
      </main>
    );
  const nav = sections
    .map((section) => ({
      ...section,
      links: section.links.filter(
        (item) =>
          (!item.needs || item.needs.some((s) => can(user, s))) &&
          (!item.adminOnly || user.role === "admin" || (item.href === "/approvals/" && user.role === "operator")),
      ),
    }))
    .filter((section) => section.links.length);
  const current = pathname === "/host/" ? "/hosts/" : pathname;
  const navigation = (
    <>
      <nav aria-label="Main" className="flex-1 space-y-6">
        {nav.map(({ title, links }) => (
          <NavSection key={title} title={title} active={links.some((item) => item.href === current)}>
            <div className="space-y-1">
              {links.map(({ href, label, icon: Icon }) => (
                <Link
                  key={href}
                  href={href}
                  title={label}
                  onClick={close}
                  aria-current={current === href ? "page" : undefined}
                  className={cn(
                    "flex h-11 items-center gap-3 rounded-md px-3 text-sm font-medium transition-colors lg:h-9",
                    current === href
                      ? "bg-secondary text-foreground inset-ring inset-ring-white/5"
                      : "text-secondary-foreground hover:bg-muted hover:text-foreground",
                  )}
                >
                  <Icon className={current === href ? "text-primary" : "text-muted-foreground"} />
                  <span>{label}</span>
                  {href === "/approvals/" && badges.approvals > 0 && (
                    <span
                      aria-label={`${badges.approvals} pending approvals`}
                      className="ml-auto rounded-full bg-primary px-2 py-0.5 text-xs font-bold text-primary-foreground"
                    >
                      {badges.approvals}
                    </span>
                  )}
                  {href === "/monitoring/" && badges.alerts > 0 && (
                    <span
                      aria-label={`${badges.alerts} firing alerts`}
                      className="ml-auto rounded-full bg-destructive/20 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-destructive"
                    >
                      {badges.alerts}
                    </span>
                  )}
                </Link>
              ))}
            </div>
          </NavSection>
        ))}
      </nav>
      <div className="sidebar-account mt-6 border-t pt-4">
        {error && <p role="alert">{error}</p>}
        {user.role === "admin" && <UpdateNotice />}
        {dashboard.data?.version && (
          <p className="sidebar-version mb-3 truncate px-1 text-xs text-muted-foreground">
            <span>OpsGate </span>
            {dashboard.data.version}
          </p>
        )}
        <div className="flex items-center gap-2">
          <span
            title={user.email}
            className="grid size-9 shrink-0 place-items-center rounded-full border bg-secondary text-sm font-medium"
          >
            {user.email.split("@")[0].slice(0, 2).toUpperCase()}
          </span>
          <div className="min-w-0 flex-1">
            <p className="truncate text-xs font-medium" title={user.email}>
              {user.email}
            </p>
            <p className="text-xs text-muted-foreground">
              {{ admin: "Administrator", operator: "Operator", readonly: "Read-only" }[user.role]}
            </p>
          </div>
          {user.realm_id == null && (
            <Button
              size="icon-sm"
              variant="ghost"
              title="Change password"
              aria-label="Change password"
              onClick={() => setOverlay("password")}
            >
              <Lock />
            </Button>
          )}
          <Button size="icon-sm" variant="ghost" title="Sign out" aria-label="Sign out" onClick={logout}>
            <LogOut />
          </Button>
        </div>
      </div>
    </>
  );

  return (
    <UserContext.Provider value={user}>
      <Shell navigation={navigation} show={setOverlay} fullBleed={pathname === "/ai/"}>
        <DashboardContext.Provider value={{ ...dashboard, search: () => setOverlay("search") }}>
          {children}
        </DashboardContext.Provider>
      </Shell>
      {overlay === "nav" && (
        <Dialog
          title="Menu"
          className="mobile-menu m-0 h-dvh max-h-dvh w-[min(92vw,21rem)] rounded-none border-0 border-r bg-sidebar"
          onDismiss={close}
        >
          <div className="flex min-h-[calc(100%-4rem)] flex-col">{navigation}</div>
        </Dialog>
      )}
      {overlay === "search" && <QuickSearch links={nav.flatMap((s) => s.links)} close={close} />}
      {overlay === "password" && <ChangePasswordDialog close={close} />}
    </UserContext.Provider>
  );
}

// forced: first sign-in with a generated password; closing signs out, success reloads into the app.
function ChangePasswordDialog({ close, forced = false }: { close: () => void; forced?: boolean }) {
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    if (newPassword !== confirmPassword) {
      setError("New passwords do not match.");
      return;
    }
    setBusy(true);
    try {
      await api("/auth/password", {
        method: "POST",
        body: { current_password: currentPassword, new_password: newPassword },
      });
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
      if (forced) window.location.reload();
      else setDone(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not update password");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog title={forced ? "Choose your own password" : "Change password"} onDismiss={close}>
      {done ? (
        <div className="space-y-4">
          <p className="text-sm">Password updated. Other active sessions have been signed out.</p>
          <div className="flex justify-end">
            <Button onClick={close}>Done</Button>
          </div>
        </div>
      ) : (
        <form onSubmit={submit} className="space-y-4">
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
          <div className="space-y-1">
            <Label htmlFor="cur-pw">Current password</Label>
            <Input
              id="cur-pw"
              data-initial-focus
              type="password"
              required
              autoComplete="current-password"
              value={currentPassword}
              onChange={(e) => setCurrentPassword(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="new-pw">New password (min. 12 characters)</Label>
            <Input
              id="new-pw"
              type="password"
              required
              minLength={12}
              autoComplete="new-password"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="cnf-pw">Confirm new password</Label>
            <Input
              id="cnf-pw"
              type="password"
              required
              minLength={12}
              autoComplete="new-password"
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
            />
          </div>
          <div className="flex justify-end gap-2">
            <Button type="button" variant="outline" onClick={close} disabled={busy}>
              {forced ? "Sign out" : "Cancel"}
            </Button>
            <Button type="submit" disabled={busy}>
              {busy ? "Saving…" : "Update password"}
            </Button>
          </div>
        </form>
      )}
    </Dialog>
  );
}

function Shell({
  navigation,
  show,
  fullBleed = false,
  children,
}: {
  navigation: React.ReactNode;
  show: (panel: "nav" | "search") => void;
  fullBleed?: boolean;
  children: React.ReactNode;
}) {
  const [sidebar, setSidebar] = useChoice("sidebar", ["open", "collapsed"] as const, "open");
  const compact = sidebar === "collapsed";
  const label = compact ? "Expand sidebar" : "Collapse sidebar";
  return (
    <div
      className={cn(
        "fleet-shell min-h-dvh lg:grid",
        compact ? "lg:grid-cols-[4.25rem_minmax(0,1fr)]" : "lg:grid-cols-[clamp(13.5rem,15vw,15rem)_minmax(0,1fr)]",
      )}
    >
      <aside
        className={cn(
          "sticky top-0 hidden h-dvh flex-col overflow-y-auto border-r bg-sidebar py-6 lg:flex",
          compact ? "compact-nav px-3" : "px-4",
        )}
      >
        <div className="mb-6 flex items-center justify-between">
          {!compact && (
            <Link href="/overview/" className="inline-flex px-2">
              <Brand />
            </Link>
          )}
          <Button
            size="icon-sm"
            variant="ghost"
            title={label}
            aria-label={label}
            className={compact ? "mx-auto" : ""}
            onClick={() => setSidebar(compact ? "open" : "collapsed")}
          >
            {compact ? <PanelLeftOpen /> : <PanelLeftClose />}
          </Button>
        </div>
        {navigation}
      </aside>
      <header className="sticky top-0 z-10 flex h-14 items-center gap-3 border-b bg-sidebar px-3 lg:hidden">
        <Button size="icon" variant="ghost" onClick={() => show("nav")} aria-label="Open menu">
          <Menu />
        </Button>
        <Link href="/overview/" className="mr-auto flex">
          <Brand />
        </Link>
        <Button
          size="icon"
          variant="outline"
          onClick={() => show("search")}
          aria-label="Quick search"
        >
          <Search />
        </Button>
      </header>
      <main
        className={
          fullBleed
            ? "flex h-[calc(100dvh-3.5rem)] w-full min-w-0 flex-col overflow-hidden lg:h-dvh"
            : "console-content mx-auto w-full max-w-[96rem] min-w-0 pb-8"
        }
      >
        {children}
      </main>
    </div>
  );
}
