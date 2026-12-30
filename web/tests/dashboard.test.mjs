// Run after 'npm run build' and 'npx playwright install chromium'.
// Serve the exported app locally, with synthetic inventory and an isolated VNC server.
import { after, before, test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { once } from "node:events";
import { chromium, webkit } from "playwright";
import { WebSocketServer } from "ws";

let browser, origin;
const http = createServer(async (req, res) => {
  const path = decodeURIComponent(new URL(req.url, origin).pathname);
  const file = new URL("../out" + path + (path.endsWith("/") ? "index.html" : ""), import.meta.url);
  if (!file.href.startsWith(new URL("../out/", import.meta.url).href)) return res.writeHead(404).end();
  const body = await readFile(file).catch(() => null);
  const type = { html: "text/html", css: "text/css", js: "text/javascript", txt: "text/plain", woff2: "font/woff2" }[
    file.pathname.split(".").pop()
  ];
  res.writeHead(body ? 200 : 404, { "Content-Type": type ?? "application/octet-stream" }).end(body);
});
const vnc = new WebSocketServer({ server: http, path: "/api/pve/console/test" });
vnc.on("connection", (socket) => {
  // Minimal RFB 3.8 screen, 1280 × 720, with no external connections.
  let stage = 0;
  socket.on("message", () => {
    if (stage === 0) socket.send(Buffer.from([1, 1]));
    if (stage === 1) socket.send(Buffer.alloc(4));
    if (stage === 2)
      socket.send(
        Buffer.from([5, 0, 2, 208, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 3, 118, 110, 99]),
      );
    stage++;
  });
  socket.send(Buffer.from("RFB 003.008\n"));
});

before(async () => {
  http.listen(0, "127.0.0.1");
  await once(http, "listening");
  origin = "http://127.0.0.1:" + http.address().port;
  browser = await (process.env.BROWSER === "webkit" ? webkit : chromium).launch();
});
after(async () => {
  await browser?.close();
  vnc.close();
  http.close();
});

const server = { id: 1, name: "West", can_operate: true };
const overview = {
  nodes: [{ name: "pve-01", status: "online", maxcpu: 8, cpu: 0.25, mem: 2 ** 30, maxmem: 2 ** 32, uptime: 3600 }],
  guests: Array.from({ length: 27 }, (_, i) => ({
    name: "guest-" + i,
    vmid: 100 + i,
    node: "pve-01",
    kind: i % 2 ? "lxc" : "qemu",
    template: i === 26,
    status: i % 3 === 2 ? "stopped" : "running",
    cpu: 0.02 * i,
    maxcpu: 2,
    mem: 2 ** 30,
    maxmem: 2 ** 31,
    maxdisk: 2 ** 35,
    uptime: 300,
  })),
  storage: [
    {
      name: "local",
      node: "pve-01",
      type: "lvm",
      status: "available",
      disk: 2 ** 31,
      maxdisk: 2 ** 32,
      content: ["images"],
    },
  ],
};

async function visit(t, section, { role = "admin", multiple = false, width = 1440 } = {}) {
  const page = await browser.newPage({ viewport: { width, height: 900 }, reducedMotion: "reduce" });
  const errors = [],
    calls = [];
  page.setDefaultTimeout(4500);
  page.on("pageerror", (error) => errors.push(error.message));
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });
  const servers = multiple ? [server, { ...server, id: 2, name: "East" }] : [server];
  const mocks = {
    "/auth/me": { id: 1, email: "operator@example.org", role },
    "/audit": [
      { id: 1, actor: "ops", action: "login", outcome: "ok" },
      { id: 2, actor: "build", action: "connect", outcome: "denied" },
    ],
    "/approvals": ["pending", "executed", "denied"].map((status, i) => ({
      id: i + 1,
      status,
      host_name: "test-" + i,
      user_email: "ops@example.org",
      command: "status",
      via: "ui",
    })),
    "/pve/servers": servers,
    "/pve/overview": servers.map((s) => ({ ...s, overview })),
    "/pve/servers/1/overview": overview,
    "/pve/servers/2/overview": { ...overview, nodes: [{ ...overview.nodes[0], name: "east-01" }] },
    "/pve/servers/1/media": { media: [] },
    "/pve/servers/1/backups": { media: [] },
    "/pve/servers/1/guests/100/console": { session: "test", password: "" },
    "/hosts": overview.guests.map(({ name }, i) => ({
      id: i + 1,
      name,
      profile: "trusted",
      credential_id: i,
      username: "ops",
      address: "192.0.2." + (i + 1),
      port: 22,
      tags: [],
    })),
    "/containers": [
      {
        host_id: 1,
        host_name: "test",
        profile: "trusted",
        containers: [
          { id: "1", name: "app", image: "app", state: "running" },
          { id: "2", name: "worker", image: "worker", state: "exited" },
        ],
        images: [],
        volumes: [],
      },
      {
        host_id: 2,
        host_name: "edge",
        profile: "trusted",
        containers: [{ id: "3", name: "proxy", image: "proxy", state: "running", stack: "web" }],
        images: [],
        volumes: [],
      },
    ],
    "/k8s/clusters": [{ id: 1, name: "test", managed: true }],
    "/k8s/clusters/1/overview": {
      nodes: [],
      namespaces: [],
      pods: [
        {
          uid: "a",
          namespace: "test",
          name: "db",
          phase: "Running",
          containers: [{ name: "db", running: true, image: "db:1" }],
        },
      ],
    },
  };
  await page.route("**/*", async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== origin) return route.abort();
    const path = decodeURIComponent(url.pathname);
    if (path.startsWith("/api/")) {
      const key = path.slice(4);
      calls.push(key);
      return route.fulfill({ json: mocks[key] ?? [] });
    }
    return route.continue();
  });
  await page.goto(origin + "/" + section + "/");
  const button = (name) => page.getByRole("button", { name, exact: typeof name === "string" });
  await page.locator("h1").first().waitFor();
  return { page, button, calls };
}

test("guest views, paging, filters, history and lazy sections", async (t) => {
  const { page, button, calls } = await visit(t, "proxmox");
  await page.locator(".guest-card").first().waitFor();
  assert.equal(await page.locator(".guest-card").count(), 12);
  await button("Next page").click();
  await button("Stats for guest-12").waitFor();
  await button("List view").click();
  await page.locator(".guest-row").first().waitFor();
  await button(/^Filters/).click();
  await page.getByLabel("Guest type").selectOption("lxc");
  await page.getByLabel("Guest status").selectOption("stopped");
  assert.equal(await page.locator("article").count(), 4);
  await button("Stats for guest-5").waitFor();
  await button(/^Nodes \d/).click();
  await page.getByRole("cell", { name: "pve-01" }).waitFor();
  await button(/^Storage/).click();
  await page.getByText("local", { exact: true }).waitFor();
  assert.equal(
    calls.some((s) => s.endsWith("media") || s.endsWith("backups")),
    false,
  );
  await button("ISO & templates").click();
  await page.getByText(/No ISO/).waitFor();
  await button("Backups").click();
  await page.getByText(/No backups/).waitFor();
  await page.goBack();
  await page.getByText(/No ISO/).waitFor();
  await button(/^Guests/).click();
  await button("Stats for guest-5").waitFor();
  await button("Clear filters").click();
  await page.reload();
  await page.locator(".guest-row").first().waitFor();
});

test("proxmox guest list rows keep metrics and actions separated across viewports", async (t) => {
  const { page, button } = await visit(t, "proxmox", { width: 1440 });
  await button("List view").click();
  await page.locator(".guest-row").first().waitFor();
  for (const width of [1440, 1280, 1024, 768, 390]) {
    await page.setViewportSize({ width, height: 900 });
    const issues = await page.evaluate(() => {
      const problems = [];
      for (const [idx, row] of [...document.querySelectorAll(".guest-row")].entries()) {
        const rowRect = row.getBoundingClientRect();
        const disk = row.querySelector(".guest-disk");
        const actions = row.querySelector(".guest-actions");
        if (disk && actions) {
          const dr = disk.getBoundingClientRect();
          const ar = actions.getBoundingClientRect();
          const ox = Math.min(dr.right, ar.right) - Math.max(dr.left, ar.left);
          const oy = Math.min(dr.bottom, ar.bottom) - Math.max(dr.top, ar.top);
          if (ox > 0.5 && oy > 0.5) problems.push(`row ${idx}: disk overlaps actions`);
        }
        if (actions) {
          const ar = actions.getBoundingClientRect();
          if (ar.left < rowRect.left - 1 || ar.right > rowRect.right + 1) problems.push(`row ${idx}: actions overflow row`);
          for (const btn of actions.querySelectorAll("button")) {
            const br = btn.getBoundingClientRect();
            if (br.width > 0 && (br.left < ar.left - 1 || br.right > ar.right + 1)) {
              problems.push(`row ${idx}: button overflows actions`);
            }
          }
        }
      }
      return problems;
    });
    assert.deepEqual(issues, [], `width ${width}`);
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width, `overflow at ${width}`);
  }
});

test("actions and nested controls dismiss without triggering a request", async (t) => {
  const { page, button, calls } = await visit(t, "proxmox");
  await button("Actions for guest-0").click();
  await button("Shutdown guest-0").click();
  await page.locator("dialog").waitFor();
  await page.mouse.click(10, 10);
  await page.locator("dialog").waitFor({ state: "detached" });
  await button("Actions for guest-0").click();
  await page.keyboard.press("Escape");
  await button("Shutdown guest-0").waitFor({ state: "hidden" });
  await button("Stats for guest-0").click();
  await page.keyboard.press("Escape");
  await page.locator("dialog").waitFor({ state: "detached" });
  assert.equal(
    calls.some((x) => x.endsWith("/shutdown")),
    false,
  );
});

test("VNC scales, resizes and enters fullscreen without replacing its session", async (t) => {
  const { page, button, calls } = await visit(t, "proxmox");
  await button("Console for guest-0").click();
  await page.getByText("Connected", { exact: true }).waitFor();
  const canvas = page.locator("dialog canvas").first();
  const before = await canvas.boundingBox();
  const grip = await button("Resize window").boundingBox();
  await page.mouse.move(grip.x + 12, grip.y + 12);
  await page.mouse.down();
  await page.mouse.move(grip.x - 120, grip.y - 60, { steps: 5 });
  await page.mouse.up();
  await page.waitForFunction(
    (w) => document.querySelector("dialog canvas").getBoundingClientRect().width < w,
    before.width,
  );
  await button("Actual size").click();
  assert.equal((await canvas.boundingBox()).width, 1280);
  await button("Fit to window").click();
  await button("Maximize window").click();
  assert.equal((await page.locator("dialog").boundingBox()).width, 1440);
  await button("Restore window").click();
  if (await page.evaluate(() => document.fullscreenEnabled)) {
    await button("Enter fullscreen").click();
    await button("Exit fullscreen").waitFor();
    assert.equal(await page.evaluate(() => !!document.fullscreenElement), true);
    await button("Exit fullscreen").click();
    await button("Enter fullscreen").waitFor();
  }
  assert.equal(calls.filter((x) => x.endsWith("/console")).length, 1);
  await page.mouse.click(4, 4);
  await page.locator("dialog").waitFor({ state: "detached" });
});

test("multi-cluster scope and read-only actions", async (t) => {
  const { page, button } = await visit(t, "proxmox", { multiple: true, role: "readonly" });
  await button(/^Clusters/).click();
  await button("West").click();
  await button("Stats for guest-0").waitFor();
  assert.equal(await button(/Console|Actions for|New VM/).count(), 0);
  await page.reload();
  await page.locator("article").first().waitFor();
  assert.equal(await page.getByLabel("Proxmox server").inputValue(), "1");
});

test("hosts preserve page selection and choices, with no select-all across pages", async (t) => {
  const { page, button } = await visit(t, "hosts");
  await page.getByLabel("Select all visible hosts").check();
  await page.getByText("11 selected", { exact: true }).waitFor();
  await button("Next page").click();
  await page.getByText(/11 hidden/).waitFor();
  await button("List view").click();
  await button("Clear selection").click();
  await button("Filters").click();
  await page.getByLabel("Filter by credential").selectOption("missing");
  assert.equal(await page.locator("main li").count(), 1);
  await button("Collapse sidebar").click();
  await page.reload();
  await button("Expand sidebar").waitFor();
  await page.locator(".inventory li").first().waitFor();
  await page.keyboard.press("Control+k");
  await page.getByRole("dialog").waitFor();
  await page.mouse.click(20, 20);
  await page.getByRole("dialog").waitFor({ state: "hidden" });
});

test("Docker and Kubernetes have separate views and filters", async (t) => {
  const { page, button } = await visit(t, "containers");
  await page.getByText("app", { exact: true }).first().waitFor();
  await button("List view").click();
  await button(/^Filters/).click();
  await page.getByLabel("All states").selectOption("exited");
  await page.locator(".workload-list h2").getByText("worker").waitFor();
  await button("Kubernetes").click();
  await page.locator(".card-grid h2").getByText("db").waitFor();
  await button("Docker").click();
  await page.locator(".workload-list").waitFor();
});

test("host profiles filter the inventory and global search opens management on desktop and mobile", async (t) => {
  for (const width of [1287, 390]) {
    const { page, button } = await visit(t, "hosts", { width });
    await button(/^Restricted\s*0/).click();
    assert.equal(await page.locator(".host-card").count(), 0);
    await button(/^Trusted\s*27/).click();
    await page.locator(".host-card").first().waitFor();
    assert.equal(await button(/^Trusted/).getAttribute("aria-pressed"), "true");
    await button("Quick search").click();
    const search = page.getByRole("combobox", { name: "Search pages and hosts" });
    await search.fill("Credentials");
    await search.press("Enter");
    await page.getByRole("heading", { name: "Credentials", exact: true }).waitFor();
    assert.equal(await page.locator("dialog[open]").count(), 0);
    if (width < 1024) await button("Open menu").click();
    const active = page.getByRole("navigation").getByRole("link", { name: "Credentials" });
    await active.waitFor();
    assert.equal(await active.getAttribute("aria-current"), "page");
    if (width < 1024) await page.keyboard.press("Escape");
    await button("Quick search").waitFor();
  }
});

test("shared page headers and navigation fit the management, operations and sign-in screens", async (t) => {
  const { page, button } = await visit(t, "groups");
  for (const section of [
    "groups", "tokens", "credentials", "users", "approvals", "audit", "ai", "backups",
    "containers", "hosts", "host/?id=1", "monitoring", "proxmox", "login", "404",
  ]) {
    await page.goto(origin + "/" + (section.includes("?") ? section : section + "/"));
    await page.locator("main h1").waitFor();
    for (const width of [320, 768, 1024, 1440]) {
      await page.setViewportSize({ width, height: 800 });
      if (section === "404") {
        assert.equal(await page.getByRole("link", { name: "Back to Overview" }).getAttribute("href"), "/overview/");
      } else if (section !== "login") {
        assert.equal(await button("Quick search").count(), 1, section);
        if (width >= 1024) await page.locator('nav a[aria-current="page"]').waitFor();
      }
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width, section + " at " + width);
    }
  }
});

test("workloads filter by source, and a hung stop can be closed, killed and started again", async (t) => {
  const { page, button } = await visit(t, "containers");
  const names = page.locator("article h2");
  await names.getByText("proxy").waitFor();
  await page.getByLabel("All hosts").selectOption("edge");
  assert.deepEqual(await names.allTextContents(), ["proxy"]);
  await button(/^Filters/).click();
  assert.deepEqual(await page.getByLabel("All stacks").locator("option").allTextContents(), ["All stacks", "web"]);
  await button("Clear filters").click();
  await page.getByLabel("Hide exited").check();

  let state = "running";
  let release;
  const hung = new Promise((resolve) => (release = resolve));
  await page.route("**/api/containers?*", (route) =>
    route.fulfill({
      json: [
        {
          host_id: 2,
          host_name: "edge",
          profile: "trusted",
          containers: [{ id: "3", name: "proxy", image: "proxy", state }],
          images: [],
          volumes: [],
        },
      ],
    }),
  );
  await page.route("**/containers/3/stop?*", async (route) => {
    await hung;
    await route.fulfill({ json: { status: "error", error: "late answer" } });
  });
  await page.route("**/containers/3/kill?*", (route) => {
    state = "exited";
    return route.fulfill({ json: { status: "ok" } });
  });
  await button("Stop proxy").click();
  await button("Stop container").click();
  await page.locator("dialog").getByRole("button", { name: "Close", exact: true }).last().click();
  await page.locator("dialog").waitFor({ state: "detached" });
  await page.getByText("Stop in progress…").waitFor();
  await button("Kill proxy").click();
  await button("Kill container").click();
  await button("Start").waitFor(); // still listed although exited containers are hidden
  release();
  await page.waitForTimeout(200);
  assert.equal(await page.getByText("late answer").count(), 0);

  await page.route("**/api/containers?*", (route) =>
    route.fulfill({
      json: [{ host_id: 2, host_name: "edge", profile: "trusted", error: "timeout", containers: [], images: [], volumes: [] }],
    }),
  );
  await button("Refresh").click();
  await page.getByText("1 host needs attention").waitFor();
  assert.deepEqual(await names.allTextContents(), ["proxy"]);
});

test("no page overflow in narrow inventories", async (t) => {
  const { page, button } = await visit(t, "proxmox", { width: 360 });
  for (const section of ["proxmox", "hosts", "containers"]) {
    await page.goto(origin + "/" + section + "/");
    await button(/^Filters/).click();
    for (const mode of ["Card view", "List view"]) {
      await button(mode).click();
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 360, section + " " + mode);
    }
  }
});

test("clicking outside respects form edits and dragging across the backdrop", async (t) => {
  const { page, button } = await visit(t, "hosts");
  await button("Add host").click();
  const field = page.locator("#h-name");
  await field.fill("unsaved");
  await field.hover();
  await page.mouse.down();
  await page.mouse.move(8, 8);
  await page.mouse.up();
  assert.equal(await field.inputValue(), "unsaved");
  page.once("dialog", (d) => d.dismiss());
  await page.mouse.click(8, 8);
  assert.equal(await field.inputValue(), "unsaved");
  page.once("dialog", (d) => d.accept());
  await page.mouse.click(8, 8);
  await page.locator("dialog").waitFor({ state: "detached" });
});

test("history filters leave pending approvals visible", async (t) => {
  const { page, button } = await visit(t, "approvals");
  await page.getByLabel("Filter recent requests by status").selectOption("denied");
  await button("Approve and run").waitFor();
  assert.equal(await page.getByText("test-1", { exact: true }).count(), 0);
  await page.getByText("test-2", { exact: true }).waitFor();
  await page.goto(origin + "/audit/");
  await page.getByLabel("Filter by outcome").selectOption("denied");
  await page.getByRole("cell", { name: "build" }).waitFor();
  assert.equal(await page.locator("tbody tr").count(), 1);
  await button("Clear filters").click();
  assert.equal(await page.locator("tbody tr").count(), 2);
});

test("overview preferences, operator actions and filter removal", async (t) => {
  const { page, button } = await visit(t, "proxmox", { role: "operator" });
  await button(/^Running guests/).click();
  await button("Remove filter: running").click();
  await button("Hide overview").click();
  await page.getByLabel("Automatic refresh").selectOption("60");
  await page.reload();
  await button("Show overview").waitFor();
  assert.equal(await page.getByLabel("Automatic refresh").inputValue(), "60");
  await button("Actions for guest-0").click();
  await button("Shutdown guest-0").waitFor();
  assert.equal(await button(/Force stop|Edit guest|Console for/).count(), 0);
});

test("switching servers keeps the active section and changes its data", async (t) => {
  const { page, button } = await visit(t, "proxmox", { multiple: true });
  await button(/^Nodes \d/).click();
  await page.getByLabel("Proxmox server").selectOption("1");
  await page.getByRole("cell", { name: "pve-01" }).waitFor();
  await page.getByLabel("Proxmox server").selectOption("2");
  await page.getByRole("cell", { name: "east-01" }).waitFor();
  assert.equal(await page.getByRole("cell", { name: "pve-01" }).count(), 0);
  assert.equal(new URL(page.url()).searchParams.get("section"), "nodes");
});

test("VNC reconnects only on demand after a disconnect", async (t) => {
  const { page, button, calls } = await visit(t, "proxmox");
  await button("Console for guest-0").click();
  await page.getByText("Connected", { exact: true }).waitFor();
  for (const client of vnc.clients) client.close();
  await button("Reconnect").click();
  await page.getByText("Connected", { exact: true }).waitFor();
  assert.equal(calls.filter((s) => s.endsWith("/console")).length, 2);
  assert.equal(await page.locator("dialog canvas").count(), 1);
  await button("Close").click();
  await page.locator("dialog").waitFor({ state: "detached" });
});

test("automatic refresh waits until the dialog closes", async (t) => {
  const { page, button, calls } = await visit(t, "proxmox");
  await button("Stats for guest-0").waitFor();
  await page.clock.install();
  await page.getByLabel("Automatic refresh").selectOption("30");
  await button("Stats for guest-0").click();
  await page.locator("dialog").waitFor();
  await page.clock.fastForward(31000);
  assert.equal(calls.filter((s) => s.endsWith("/overview")).length, 1);
  await button("Close").click();
  const response = page.waitForResponse((r) => r.url().endsWith("/overview"));
  await page.clock.fastForward(31000);
  await response;
  assert.equal(calls.filter((s) => s.endsWith("/overview")).length, 2);
});

test("a host shows up without waiting for the slow ones, nor for the statistics", async (t) => {
  const { page } = await visit(t, "hosts");
  const row = (id, extra) => ({ host_id: id, host_name: "h" + id, profile: "trusted", agent: false, images: [], volumes: [], containers: [], ...extra });
  const hold = () => {
    let release;
    return [new Promise((r) => (release = r)), () => release()];
  };
  const [slow, answer] = hold();
  const [stats, giveStats] = hold();
  await page.route("**/api/containers?*", async (route) => {
    const q = new URL(route.request().url()).searchParams;
    if (q.get("hosts")) return route.fulfill({ json: [row(1), row(2)] });
    if (q.get("host") === "2") await slow;
    else if (!q.get("quick")) await stats;
    const cpu = q.get("quick") ? "" : "12.00%";
    return route.fulfill({ json: [row(+q.get("host"), { containers: [{ id: "c" + q.get("host"), name: "app-" + q.get("host"), image: "i", state: "running", cpu, memory: "" }] })] });
  });
  await page.goto(origin + "/containers/");
  await page.getByRole("heading", { name: "app-1" }).waitFor();
  assert.equal(await page.getByText("12.00%").count(), 0);
  assert.equal(await page.getByRole("heading", { name: "app-2" }).count(), 0);
  giveStats();
  await page.getByText("12.00%").waitFor();
  answer();
  await page.getByRole("heading", { name: "app-2" }).waitFor();
});

test("the fleet map shows the worst machines first and gathers the rest", async (t) => {
  const { page } = await visit(t, "hosts");
  const items = { ok: 2, warn: 0, crit: 0, off: 1 };
  const host = (i, state = "ok", detail) => ({ kind: "host", id: i, target_id: i, name: "srv-" + i, state, detail, items });
  const fleet = [
    ...Array.from({ length: 12 }, (_, i) => host(i + 1)),
    host(13, "crit", "not reachable"),
    { ...host(14, "unknown"), target_id: undefined },
    { ...host(1), kind: "proxmox", name: "pve" },
  ];
  const summary = {
    version: "1",
    hosts: { total: 14, trusted: 14, restricted: 0, no_credential: 0 },
    approvals: { pending_count: 0, pending: [] },
    monitoring: { targets_total: 0, targets_ok: 0, checks_total: 0, checks_up: 0, alerts_firing: 0, firing_rules: [], problems: [] },
    backups: { jobs_total: 0, verified_ok: 0 },
    proxmox_servers: 1,
    k8s_clusters: 0,
    recent_audit: [],
  };
  await page.route("**/api/dashboard", (route) => route.fulfill({ json: summary }));
  await page.route("**/api/dashboard/fleet", (route) => route.fulfill({ json: fleet }));
  await page.goto(origin + "/overview/");
  const down = page.getByRole("link", { name: /srv-13/ });
  await down.waitFor();
  assert.match(await down.innerText(), /not reachable · 3 containers/);
  assert.equal(await down.getAttribute("href"), "/monitoring/?target=13");
  const names = await page.locator("li[data-state] strong").allInnerTexts();
  assert.equal(names.length, 10);
  assert.equal(names[0], "srv-13"); // left side, then right side
  assert.equal(names[5], "pve");
  assert.equal(names[9], "+6 more");
  await page.getByText("13 healthy").waitFor();
  for (const width of [1440, 1024, 768, 390]) {
    await page.setViewportSize({ width, height: 900 });
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width, `overflow at ${width}`);
  }
});
