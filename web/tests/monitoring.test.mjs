// Run after 'npm run build'. Verifies the /monitoring/ UI in headless Chromium (desktop + mobile).
import { after, before, test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { once } from "node:events";
import { chromium } from "playwright";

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
  browser = await chromium.launch();
});

after(async () => {
  await browser?.close();
  http.close();
});

const service = (key, kind, name, extra) => ({
  target_id: 2, target_name: "app-01", key, kind, name, phase: "monitored", vanished: false, monitored: true, disabled_rule: null, level_rule: null, override: false, warn: null, crit: null,
  state: "ok", value: null, summary: "", changed_at: "2026-12-15T18:00:00Z", ...extra,
});

test("monitoring: problems, hosts, choice of services and levels, agent, checks, history and settings on desktop and mobile", async () => {
  for (const width of [1280, 390]) {
    const context = await browser.newContext({ viewport: { width, height: 844 } });
    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));

    let postedTarget = null, savedServices = null, savedLevels = null, accepted = null, savedRule = null, updated = null, savedDatabase = null, savedChannel = null, agentQuery = null;
    const databases = [];
    let services = [
      service("host", "host", "Host", { summary: "reachable" }),
      service("cpu", "cpu", "CPU", { warn: 85, crit: 95, value: 14, summary: "14.0% used" }),
      service("disk:/", "disk", "Disk /", { warn: 80, crit: 90, value: 42, summary: "42.0% · 42.0 GiB of 100.0 GiB" }),
      service("disk:/data", "disk", "Disk /data", { warn: 80, crit: 90, value: 93, state: "crit", summary: "93.0% · 930.0 GiB of 1000.0 GiB" }),
      service("unit:nginx.service", "unit", "nginx.service", { phase: "new", monitored: false, summary: "active running" }),
      service("port:443", "port", "TCP port 443", { phase: "new", monitored: false, summary: "listening · nginx" }),
      service("disk:/old", "disk", "Disk /old", { vanished: true, state: "crit", summary: "not mounted" }),
      service("disk:/media/usb", "disk", "Disk /media/usb", { phase: "new", monitored: false, disabled_rule: 1, state: "pending" }),
    ];
    await page.route("**/api/**", async (route) => {
      const p = new URL(route.request().url()).pathname;
      const json = (body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (p === "/api/monitoring/targets" && route.request().method() === "POST") {
        postedTarget = JSON.parse(route.request().postData() ?? "null");
        return json({ id: 99, ...postedTarget, created_at: "2026-12-15T00:00:00Z" }, 201);
      }
      if (p === "/api/monitoring/targets/3" && route.request().method() === "PUT") {
        postedTarget = JSON.parse(route.request().postData());
        return json({ id: 3, ...postedTarget });
      }
      if (p === "/api/monitoring/agent") return json({ version: "4", signed: true });
      if (p === "/api/monitoring/agent/update") {
        updated = JSON.parse(route.request().postData());
        return route.fulfill({ status: 204 });
      }
      if (/targets\/\d+\/databases$/.test(p)) {
        if (route.request().method() === "POST") {
          savedDatabase = JSON.parse(route.request().postData());
          databases.push({ id: 7, ...savedDatabase, password: undefined, password_set: true, port: 5432, host: "127.0.0.1" });
        }
        return json({ databases, secure: true });
      }
      if (/targets\/(3|99)\/agent$/.test(p)) {
        agentQuery = new URL(route.request().url()).search;
        return json({ command: "curl -fsSL 'https://ops.example.com/api/agent/install.sh' | sudo sh -s -- 'https://ops.example.com' 'oga_99_x'" });
      }
      if (p.endsWith("/services/history"))
        return json([{ at: "2026-12-15T18:55:00Z", value: 92 }, { at: "2026-12-15T19:00:00Z", value: 93 }]);
      if (p === "/api/monitoring/targets/2/services") {
        if (route.request().method() === "PUT") {
          savedServices = JSON.parse(route.request().postData());
          services = services.map((s) => ({ ...s, ...savedServices.find((x) => x.key === s.key) })).map((s) => ({ ...s, monitored: s.phase === "monitored" }));
        }
        return json(services);
      }
      if (p === "/api/monitoring/services/accept") {
        accepted = JSON.parse(route.request().postData());
        services = services
          .filter((s) => !(accepted.forget_vanished && s.vanished))
          .map((s) => (s.phase === "new" && !s.disabled_rule ? { ...s, phase: "monitored", monitored: true } : s));
        return route.fulfill({ status: 204 });
      }
      if (p.startsWith("/api/monitoring/service-rules")) {
        if (route.request().method() === "POST") return json((savedRule = JSON.parse(route.request().postData())));
        return json([{ id: 1, action: "disable", kind: "disk", item: "/media/*", host: "*", warn: null, crit: null }]);
      }
      if (p === "/api/monitoring/problems") return json(services.filter((s) => s.state === "crit" && !s.vanished));
      if (p === "/api/monitoring/thresholds") {
        if (route.request().method() === "PUT") {
          savedLevels = JSON.parse(route.request().postData());
          return route.fulfill({ status: 204 });
        }
        return json([{ kind: "disk", warn: 80, crit: 90, attempts: 1 }, { kind: "host", warn: null, crit: null, attempts: 2 }]);
      }
      if (p === "/api/auth/me")
        return json({ id: 1, email: "admin@opsgate.local", role: "admin", active: true, realm_id: null, created_at: "2026-12-15T00:00:00Z" });
      if (p === "/api/hosts")
        return json([{
          id: 1, name: "app-01", address: "10.0.0.10", port: 22, username: "ops", credential_id: 1, credential_name: "key",
          folder_id: null, group_id: null, group_name: null, profile: "trusted", host_key: "SHA256:abc", tags: [], created_at: "2026-12-15T00:00:00Z",
        }]);
      if (p === "/api/monitoring/targets")
        return json([
          {
            id: 1, name: "office-nas", kind: "snmp", enabled: true, host_id: null, address: "192.168.1.50", port: 161,
            config: { version: "2c", disk_mount: "/volume1" }, secret_set: true, interval_sec: 60,
            last_collected_at: "2026-12-15T19:00:00Z", last_status: "ok",
            last_snapshot: {
              collected_at: "2026-12-15T19:00:00Z", reachable: true, sys_name: "office-nas", sys_descr: "Synology DS923+",
              cpu_pct: 28.5, mem_pct: 49.0, disk_pct: 89.2, load1: 0.72, net_rx_bps: 125000, net_tx_bps: 42000, uptime_sec: 432000,
              filesystems: [{ mount: "/volume1", used_bytes: 892000000000, total_bytes: 1000000000000, pct: 89.2 }],
            },
            created_at: "2026-12-15T00:00:00Z",
          },
          {
            id: 2, name: "app-01", kind: "agent", enabled: true, host_id: 1, host_name: "app-01", address: "10.0.0.10", port: 22,
            config: { url: "https://ops.example.com", modules: ["systemd", "ports"] }, secret_set: true, interval_sec: 60, services: { ok: 3, crit: 2 }, discovery: { new: 2, vanished: 1 },
            last_collected_at: "2026-12-15T19:00:00Z", last_status: "ok",
            last_snapshot: { agent_version: "3",
              collected_at: "2026-12-15T19:00:00Z", reachable: true,
              modules: ["ports", "systemd", "docker"], cpu_pct: 14.0, mem_pct: 61.5, disk_pct: 42.0, load1: 0.31, net_rx_bps: 50000, net_tx_bps: 30000, uptime_sec: 86400,
              systemd_units: [
                { name: "nginx.service", load: "loaded", active: "active", sub: "running", description: "NGINX web server" },
                { name: "worker.service", load: "loaded", active: "failed", sub: "failed", description: "Background worker" },
              ],
              listening_ports: [{ proto: "tcp", address: "0.0.0.0", port: 443, process: "nginx" }],
            },
            created_at: "2026-12-15T00:00:00Z",
          },
          {
            id: 3, name: "old-01", kind: "agent", enabled: true, host_id: null, address: "", port: 0, config: {}, secret_set: false,
            interval_sec: 60, last_collected_at: null, last_status: "", services: {}, discovery: {}, created_at: "2026-12-15T00:00:00Z",
          },
          {
            id: 4, name: "App old", kind: "agent", enabled: true, host_id: 1, address: "10.0.0.10", port: 22, config: {}, secret_set: false,
            interval_sec: 60, last_collected_at: null, last_status: "", services: {}, discovery: { new: 86, vanished: 0 }, created_at: "2026-12-15T00:00:00Z",
          },
        ]);
      if (p.startsWith("/api/monitoring/targets/") && p.endsWith("/metrics"))
        return json([
          { id: 1, target_id: 1, collected_at: "2026-12-15T18:55:00Z", reachable: true, cpu_pct: 25, mem_pct: 48, disk_pct: 88, load1: 0.65, net_rx_bps: 100000, net_tx_bps: 40000 },
          { id: 2, target_id: 1, collected_at: "2026-12-15T19:00:00Z", reachable: true, cpu_pct: 28.5, mem_pct: 49, disk_pct: 89.2, load1: 0.72, net_rx_bps: 125000, net_tx_bps: 42000 },
        ]);
      if (p === "/api/monitoring/checks")
        return json([{
          id: 1, name: "API health", kind: "http", enabled: true, host_id: 1, host_name: "app-01", target_id: 2, target_name: "app-01",
          config: { url: "https://api.example.com/health", method: "GET", expect_status: 200 }, interval_sec: 60,
          last_checked_at: "2026-12-15T19:00:00Z", last_status: "up", last_latency_ms: 24, last_message: "HTTP 200 OK", created_at: "2026-12-15T00:00:00Z",
        }]);
      if (p === "/api/monitoring/rules")
        return json([{
          id: 1, name: "NAS disk critical", enabled: true, target_id: 1, target_name: "office-nas", check_id: null,
          metric: "disk_pct", operator: "gte", threshold: 85, consecutive: 1, cooldown_sec: 300, severity: "critical",
          channel_ids: [1], state: "firing", firing: [{ target_id: 1, check_id: null, name: "office-nas", since: "2026-12-15T19:00:00Z" }], last_fired_at: "2026-12-15T19:00:00Z", last_resolved_at: null, created_at: "2026-12-15T00:00:00Z",
        }]);
      if (p === "/api/monitoring/events")
        return json([{
          id: 1, rule_id: 1, rule_name: "NAS disk critical", target_id: 1, target_name: "office-nas", check_id: null,
          metric: "disk_pct", severity: "critical", status: "firing", value: 89.2, threshold: 85,
          message: 'Target "office-nas" disk_pct is 89.20 (>= 85.00)',
          deliveries: [{ channel_id: 1, channel_name: "Ops Webhook", kind: "webhook", ok: true }],
          created_at: "2026-12-15T19:00:00Z",
        }]);
      if (p === "/api/monitoring/channels" && route.request().method() === "POST") return json((savedChannel = JSON.parse(route.request().postData())));
      if (p === "/api/monitoring/channels")
        return json([{
          id: 1, name: "Ops Webhook", kind: "webhook", enabled: true, config: { url: "https://hooks.example.com/opsgate" },
          secret_set: true, created_at: "2026-12-15T00:00:00Z",
        }]);
      return json({});
    });

    await page.goto(origin + "/monitoring/", { waitUntil: "networkidle" });
    await page.getByRole("heading", { name: "Monitoring", exact: true }).waitFor();
    const problems = page.getByRole("region", { name: "Problems" });
    await problems.getByText("Disk /data").waitFor();
    const hosts = page.getByRole("region", { name: "Monitored hosts" });
    await hosts.getByText("office-nas").waitFor();
    await hosts.getByText("89.2%").waitFor();
    await page.getByText("2 new services").waitFor();
    await hosts.getByText("1 vanished").waitFor();
    // An agent that never reported is not a monitored host, nor are its old services to review.
    const missing = page.getByRole("region", { name: "Agent not installed" });
    assert.equal(await hosts.getByText(/old-01|App old/).count(), 0);
    await missing.getByText('duplicate: already monitored as "app-01"').waitFor();
    assert.equal(await missing.getByRole("link", { name: "Install the agent on App old" }).count(), 0);
    let asked = "";
    page.once("dialog", (d) => ((asked = d.message()), d.dismiss()));
    await missing.getByRole("button", { name: "Remove App old from monitoring" }).click();
    assert.match(asked, /"App old" from monitoring/);
    const fits = async (region, what) =>
      assert.ok(await region.evaluate((el) => el.scrollWidth <= el.clientWidth), `${what} fits at ${width}`);
    await fits(problems, "problems");
    await fits(hosts, "hosts");
    await fits(missing, "hosts without an agent");
    if (width < 768)
      assert.equal(await hosts.locator('td[data-label="CPU"]').first().evaluate((el) => getComputedStyle(el, "::before").content), '"CPU"');

    // The agent is the default source: the host is created, then the install command is shown.
    await page.getByRole("button", { name: "Add host" }).click();
    await page.getByLabel("Name").fill("web-02");
    await page.getByLabel("OpsGate address, as seen from the host").fill("https://ops.example.com/");
    assert.equal(await page.getByRole("option", { name: /SSH/ }).count(), 0);
    await page.getByLabel(/^Docker containers/).uncheck();
    // Managing containers needs a host of the inventory and an address that nobody can listen to.
    const manage = page.getByLabel(/^Manage Docker containers/);
    assert.ok(await manage.isDisabled());
    await page.getByLabel("Host in the inventory (optional)").selectOption("1");
    await page.getByLabel("OpsGate address, as seen from the host").fill("http://203.0.113.5:8080");
    assert.ok(await manage.isDisabled());
    await page.getByLabel("OpsGate address, as seen from the host").fill("http://10.8.0.25:8081");
    assert.ok(await manage.isEnabled());
    await page.getByLabel("OpsGate address, as seen from the host").fill("https://ops.example.com/");
    await manage.check();
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/agent-${width}.png` });
    await page.locator("dialog button[type='submit']").click();
    await page.getByText("oga_99_x").waitFor();
    // Over plain http there is no navigator.clipboard, and the button must copy all the same.
    await page.evaluate(() => Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true }));
    await page.getByRole("button", { name: "Copy command" }).click();
    await page.getByRole("button", { name: "Copied" }).waitFor();
    assert.equal(postedTarget.kind, "agent");
    assert.equal(agentQuery, "?containers=1");
    assert.deepEqual(postedTarget.config, { url: "https://ops.example.com", modules: ["systemd", "ports", "raid", "smart"] });
    await page.getByRole("button", { name: "Done" }).click();
    await page.locator("dialog").waitFor({ state: "detached" });

    await page.getByRole("button", { name: "Add host" }).click();
    await page.getByLabel("Name").press("ControlOrMeta+V");
    assert.match(await page.getByLabel("Name").inputValue(), /^curl .*oga_99_x'$/);
    await page.getByLabel("Name").fill("switch-core");
    await page.getByLabel("How to monitor it").selectOption("snmp");
    await page.getByLabel("Device address").fill("192.168.1.2");
    await page.getByLabel("Community string (encrypted)").fill("ro-comm");
    await page.locator("dialog button[type='submit']").click();
    await page.locator("dialog").waitFor({ state: "detached" });
    assert.equal(postedTarget.name, "switch-core");
    assert.equal(postedTarget.kind, "snmp");

    // A host that was monitored over SSH: its address of OpsGate is asked before the command.
    await missing.getByRole("link", { name: "Install the agent on old-01" }).click();
    await page.getByText("Waiting for the first report").waitFor();
    await page.getByRole("button", { name: "Install command" }).click();
    await page.getByLabel("OpsGate address, as seen from the host").fill("https://ops.example.com/");
    await page.getByRole("button", { name: "Create the command" }).click();
    await page.getByText("oga_99_x").waitFor();
    assert.deepEqual(postedTarget.config, { url: "https://ops.example.com" });
    assert.equal(agentQuery, "", "not asked for");
    await page.getByRole("button", { name: "Close" }).click();
    await page.getByRole("link", { name: "Monitoring", exact: true }).last().click();

    // A host: what is monitored, then the choice of services and levels.
    await hosts.getByRole("link", { name: "app-01" }).click();
    await page.getByRole("button", { name: "Update 1 agent" }).click();
    await page.waitForFunction(() => !document.querySelector("button:disabled"));
    assert.deepEqual(updated, { target_ids: [2] });
    const dbs = page.getByRole("region", { name: "Databases", exact: true });
    await dbs.getByRole("button", { name: "Add database" }).click();
    await page.getByLabel("Name", { exact: true }).fill("orders");
    await page.getByLabel("User", { exact: true }).fill("opsgate");
    await page.getByLabel("Password (encrypted)").fill("pw");
    await fits(page.locator("dialog"), "database dialog");
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/database-${width}.png` });
    await page.locator("dialog button[type='submit']").click();
    await dbs.getByText("127.0.0.1:5432").waitFor();
    assert.deepEqual(savedDatabase, { name: "orders", engine: "postgres", host: "", port: 0, username: "opsgate", password: "pw", dbname: "", tls: false });
    const disks = page.getByRole("region", { name: "Disks services" });
    await disks.getByText("Disk /data").waitFor();
    await disks.getByText("80 / 90 %").first().waitFor();
    await page.getByText("takes effect with the next report").waitFor();
    assert.equal(await page.getByText("nginx.service").count(), 0, "new: only among those to review");
    await disks.getByRole("button", { name: "History of Disk /data" }).click();
    await page.getByRole("img", { name: /Disks, maximum/ }).waitFor();
    await page.getByRole("button", { name: "Close" }).click();

    // Review: one service at a time, then all the rest at once.
    await page.getByRole("button", { name: "Review", exact: true }).click();
    await page.getByText("Disk /old").waitFor();
    assert.equal(await page.getByText("Disk /media/usb").count(), 0, "a rule disables it: nothing to review");
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/review-${width}.png`, fullPage: true });
    await page.getByRole("button", { name: "Monitor nginx.service" }).click();
    await page.getByRole("button", { name: "Monitor 1, remove 1" }).waitFor();
    assert.deepEqual(savedServices, [{ key: "unit:nginx.service", phase: "monitored", override: false, warn: null, crit: null }]);
    await page.getByRole("button", { name: "Monitor 1, remove 1" }).click();
    await page.getByText("TCP port 443").waitFor();
    assert.deepEqual(accepted, { target_ids: [2], forget_vanished: true });
    assert.equal(await page.getByRole("button", { name: "Review", exact: true }).count(), 0);
    await page.getByRole("button", { name: "Disable TCP port 443" }).click();
    await page.getByText("TCP port 443").waitFor({ state: "detached" });
    await page.getByRole("button", { name: /^Disabled/ }).click();
    await page.getByRole("button", { name: "Monitor TCP port 443" }).waitFor();
    await page.getByText("Disabled by a rule").waitFor();

    await page.getByRole("button", { name: "Choose services" }).click();
    await page.getByLabel("Monitor Disk /", { exact: true }).uncheck();
    await page.getByLabel("Critical level of Disk /data").fill("97,5");
    await fits(disks, "service editor");
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/edit-${width}.png`, fullPage: true });
    await page.getByRole("button", { name: "Save services" }).click();
    await page.getByText("off / 97.5 %").waitFor();
    assert.deepEqual(savedServices, [
      { key: "disk:/", phase: "disabled", override: false, warn: null, crit: null },
      { key: "disk:/data", phase: "monitored", override: true, warn: null, crit: 97.5 },
    ]);
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/host-${width}.png`, fullPage: true });
    await page.getByText("Host trends").click();
    await page.getByText("Memory usage").waitFor();
    await page.getByRole("link", { name: "Monitoring", exact: true }).last().click();
    if (process.env.SHOTS) {
      await hosts.waitFor();
      await page.screenshot({ path: `${process.env.SHOTS}/list-${width}.png`, fullPage: true });
    }

    await page.getByRole("tab", { name: "Checks" }).click();
    await page.getByText("API health").waitFor();
    await page.getByRole("tab", { name: "History" }).click();
    await page.getByText("Ops Webhook: ok").waitFor();

    await page.getByRole("tab", { name: "Settings" }).click();
    await page.getByLabel("Warning level, Disks").fill("75");
    await page.getByRole("button", { name: "Save levels" }).click();
    await page.getByRole("button", { name: "Save levels", disabled: true }).waitFor();
    assert.deepEqual(savedLevels, { kind: "disk", warn: 75, crit: 90, attempts: 1 });
    await page.getByRole("button", { name: "Add service rule" }).click();
    await page.getByLabel("What to do").selectOption("levels");
    await page.getByLabel("Name", { exact: true }).fill("/var*");
    await page.getByLabel("Hosts", { exact: true }).fill("web-*");
    await page.getByLabel("Warning from (%)").fill("70");
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/rule-${width}.png` });
    await page.locator("dialog button[type='submit']").click();
    await page.locator("dialog").waitFor({ state: "detached" });
    assert.deepEqual(savedRule, { action: "levels", kind: "disk", item: "/var*", host: "web-*", warn: 70, crit: null });
    await page.getByRole("region", { name: "Service rules" }).getByText("/media/*").waitFor();
    await page.getByText("NAS disk critical").waitFor();
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/settings-${width}.png`, fullPage: true });

    // Open Add channel dialog and switch between Webhook and Email
    await page.getByRole("button", { name: "Add channel" }).click();
    await page.getByRole("heading", { name: "Add notification channel" }).waitFor();
    await page.getByLabel("Type").selectOption("email");
    await page.getByLabel("SMTP host").waitFor();
    await page.getByLabel("Type").selectOption("discord");
    await page.getByLabel("Channel name").fill("Discord");
    await page.getByLabel("Discord webhook URL").fill("https://discord.com/api/webhooks/1/x");
    await page.getByLabel("Role to tag when critical").fill("123456789012345678");
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/channel-${width}.png` });
    await page.getByRole("dialog").getByRole("button", { name: "Add channel" }).click();
    await page.getByRole("heading", { name: "Add notification channel" }).waitFor({ state: "detached" });
    assert.deepEqual(savedChannel.config, { url: "https://discord.com/api/webhooks/1/x", role_id: "123456789012345678" });
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width, "page overflow at " + width);

    assert.deepEqual(errors, [], `page errors at ${width}px: ${errors.join("; ")}`);
    await context.close();
  }
});
