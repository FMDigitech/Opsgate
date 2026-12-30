// Run after 'npm run build'. Verifies the new /overview/ dashboard, live sidebar badges, and Change password dialog.
import { after, before, test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { once } from "node:events";
import { chromium, webkit } from "playwright";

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

before(async () => {
  http.listen(0, "127.0.0.1");
  await once(http, "listening");
  origin = "http://127.0.0.1:" + http.address().port;
  browser = await (process.env.BROWSER === "webkit" ? webkit : chromium).launch();
});

after(async () => {
  await browser?.close();
  http.close();
});

test("overview shares one refresh across fleet metrics, attention items and sidebar badges", async () => {
  for (const width of [1280, 390]) {
    const context = await browser.newContext({ viewport: { width, height: 844 } });
    const page = await context.newPage();
    page.setDefaultTimeout(5000);
    let snapshots = 0;
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));

    await page.route("**/api/**", async (route) => {
      const p = new URL(route.request().url()).pathname;
      const json = (body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (p === "/api/auth/me")
        return json({ id: 1, email: "admin@opsgate.local", role: "admin", active: true, realm_id: null, created_at: "2026-12-15T00:00:00Z" });
      if (p === "/api/dashboard") {
        snapshots++;
        if (snapshots === 2) return json({ error: "Overview unavailable" }, 503);
        return json({
          version: "1.0.0",
          hosts: { total: 4, trusted: 2, restricted: 2, no_credential: 0 },
          approvals: {
            pending_count: snapshots === 1 ? 2 : 1,
            pending: [
              { id: 11, created_at: "2026-12-15T20:00:00Z", user_email: "admin@opsgate.local", via: "mcp:claude", host_name: "prod-01", command: "sudo systemctl restart nginx", class: "root", status: "pending", decided_by: null },
            ],
          },
          monitoring: {
            targets_total: 3, targets_ok: 3, targets_error: 0, checks_total: 2, checks_up: 2, checks_down: 0, alerts_firing: 2,
            problems: [{ target_id: 2, target_name: "app-01", key: "disk:/data", kind: "disk", name: "Disk /data", state: "crit", summary: "93.0%", changed_at: "2026-12-15T18:00:00Z" }],
            firing_rules: [
              { id: 1, name: "NAS disk critical", enabled: true, target_id: 1, target_name: "office-nas", check_id: null, metric: "disk_pct", operator: "gte", threshold: 85, consecutive: 1, cooldown_sec: 300, severity: "critical", channel_ids: [1], state: "firing", firing: [{ target_id: 1, check_id: null, name: "office-nas", since: "2026-12-15T19:00:00Z" }], last_fired_at: "2026-12-15T19:00:00Z", last_resolved_at: null, created_at: "2026-12-15T00:00:00Z" },
            ],
          },
          backups: { jobs_total: 2, last_ok: 2, last_failed: 0, verified_ok: 2, verified_failed: 0 },
          proxmox_servers: 1,
          k8s_clusters: 1,
          recent_audit: [
            { id: 99, at: "2026-12-15T20:01:00Z", actor: "admin@opsgate.local", action: "approval.request", target: "prod-01", ip: "127.0.0.1", outcome: "pending" },
          ],
        });
      }
      return json([]);
    });

    await page.goto(origin + "/overview/", { waitUntil: "networkidle" });
    await page.getByRole("heading", { name: "Overview", exact: true }).waitFor();
    await page.getByText("sudo systemctl restart nginx").waitFor();
    await page.getByText("NAS disk critical").waitFor();
    await page.getByRole("link", { name: /Disk \/data: 93.0%/ }).waitFor();
    assert.equal(await page.getByText(/more active alert/).count(), 0);
    await page.getByText("approval.request").waitFor();
    assert.equal(snapshots, 1);
    await page.getByRole("link", { name: "4 SSH hosts" }).waitFor();
    await page.getByRole("link", { name: "Verified backups 2/2" }).waitFor();
    await page.getByRole("link", { name: "Review approvals" }).waitFor();
    await page.getByText("1 more pending request").waitFor();

    if (width >= 1024) {
      await page.getByLabel("2 pending approvals").waitFor();
      await page.getByLabel("2 firing alerts").waitFor();
      await page.getByRole("button", { name: "Change password" }).click();
      await page.getByRole("heading", { name: "Change password" }).waitFor();
      await page.getByRole("button", { name: "Cancel" }).click();
    }

    const refresh = page.getByRole("button", { name: "Refresh" });
    await refresh.click();
    await page.getByText("Overview unavailable").waitFor();
    assert.equal(await page.getByText("NAS disk critical").isVisible(), true);
    await refresh.click();
    await page.getByText("Overview unavailable").waitFor({ state: "hidden" });
    assert.equal(snapshots, 3);
    assert.equal(await page.getByText("1 more pending request").count(), 0);
    if (width >= 1024) await page.getByLabel("1 pending approvals").waitFor();
    await page.getByRole("button", { name: "Quick search" }).click();
    await page.getByRole("combobox").fill("Backups");
    await page.getByRole("option", { name: "Backups" }).waitFor();
    await page.keyboard.press("Escape");

    await page.getByRole("link", { name: "Service checks 2/2" }).click();
    await page.getByRole("tab", { name: "Checks", selected: true }).waitFor();
    await page.goBack();
    await page.getByRole("link", { name: "1 Kubernetes cluster" }).click();
    await page.getByRole("button", { name: "Kubernetes", pressed: true }).waitFor();
    assert.deepEqual(errors, [], `page errors at ${width}px: ${errors.join("; ")}`);
    await context.close();
  }
});

test("role-aware requests and empty or degraded fleets fit mobile, tablet and desktop", async (t) => {
  const page = await browser.newPage();
  t.after(() => page.close());
  page.setDefaultTimeout(5000);
  const summary = {
    version: "1.0.0",
    hosts: { total: 0, trusted: 0, restricted: 0, no_credential: 0 },
    approvals: { pending_count: 0, pending: [] },
    monitoring: { targets_total: 0, targets_ok: 0, targets_error: 0, checks_total: 0, checks_up: 0,
      checks_down: 0, alerts_firing: 0, firing_rules: [] },
    backups: { jobs_total: 0, last_ok: 0, last_failed: 0, verified_ok: 0, verified_failed: 0 },
    proxmox_servers: 0, k8s_clusters: 0, recent_audit: [],
  };
  let role = "readonly";
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname;
    const json = path === "/api/auth/me" ? { id: 2, email: "ops@example.org", role }
      : path === "/api/dashboard" ? summary : [];
    return route.fulfill({ json });
  });
  await page.goto(origin + "/overview/");
  await page.getByText("No issues or pending requests.").waitFor();
  assert.equal(await page.getByText("None configured").count(), 3);
  assert.equal(await page.locator('a[href="/approvals/"]').count(), 0);

  role = "operator";
  summary.hosts = { total: 1240, trusted: 1190, restricted: 50, no_credential: 3 };
  summary.approvals = {
    pending_count: 1,
    pending: [{ id: 12, created_at: new Date().toISOString(), command: "x".repeat(200), host_name: "h".repeat(100) }],
  };
  Object.assign(summary.monitoring, { targets_total: 25, targets_error: 1, checks_total: 123, checks_down: 1 });
  Object.assign(summary.backups, { jobs_total: 5, last_ok: 5, verified_ok: 3, verified_failed: 1 });
  await page.reload();
  await page.getByRole("link", { name: "View my requests" }).waitFor();
  assert.equal(await page.getByText("Review approvals").count(), 0);
  await page.getByRole("link", { name: "Verified backups 3/5" }).waitFor();
  for (const label of ["Service checks down", "Unreachable targets", "Failed restore verifications", "Hosts without SSH credentials"])
    await page.getByText(label).waitFor();
  for (const width of [320, 375, 414, 768, 1024, 1287, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    const fits = await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);
    assert.ok(fits, `horizontal overflow at ${width}px`);
  }
});
