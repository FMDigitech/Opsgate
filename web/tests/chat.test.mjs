// Run after 'npm run build'. Verifies rich Markdown, tables, inline bar/line charts and XSS safety in /ai/.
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

const RICH_MD = [
  "## Panoramica infrastruttura",
  "",
  "Stato **operativo** con 1 avviso su `office-nas` ([vai al monitoring](/monitoring/)).",
  "",
  "| Nodo | CPU | RAM | Stato |",
  "| --- | --- | --- | --- |",
  "| pve-01 | 32% | 64% | online |",
  "| pve-02 | 68% | 78% | online |",
  "",
  "```chart",
  JSON.stringify({
    type: "bar",
    title: "CPU per nodo Proxmox",
    unit: "%",
    max: 100,
    labels: ["pve-01", "pve-02"],
    series: [{ name: "CPU", values: [32, 68] }],
  }),
  "```",
  "",
  "```chart",
  JSON.stringify({
    type: "line",
    title: "Andamento carico",
    unit: "%",
    max: 100,
    labels: ["19:00", "19:05", "19:10"],
    series: [{ name: "RAM", values: [50, 62, 64] }],
  }),
  "```",
  "",
  "```bash",
  "systemctl status nginx",
  "```",
  "",
  "- Controllo sicurezza: <img src=x onerror=\"window.__xss=1\"> e [bad](javascript:window.__xss=2)",
].join("\n");

test("AI chat renders Markdown, tables, bar/line charts and blocks XSS on desktop and mobile", async () => {
  for (const width of [1280, 390]) {
    const context = await browser.newContext({ viewport: { width, height: 844 } });
    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));

    await page.route("**/api/**", async (route) => {
      const p = new URL(route.request().url()).pathname;
      const json = (body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (p === "/api/auth/me")
        return json({ id: 1, email: "admin@opsgate.local", role: "admin", active: true, realm_id: null, created_at: "2026-12-15T00:00:00Z" });
      if (p === "/api/ai/settings")
        return json({ configured: true, provider: "openai", base_url: "https://api.openai.com/v1", model: "gpt-4o", key_set: true });
      if (p === "/api/chat/sessions")
        return json([{ id: 7, title: "Panoramica", created_at: "2026-12-15T19:00:00Z", updated_at: "2026-12-15T19:05:00Z" }]);
      if (p === "/api/chat/sessions/7")
        return json([
          { role: "user", content: "Dammi una panoramica con grafici" },
          { role: "assistant", content: RICH_MD, steps: [{ tool: "pve_overview", error: false, pending: false, summary: "ok" }] },
        ]);
      return json({});
    });

    await page.goto(origin + "/ai/", { waitUntil: "networkidle" });
    await page.getByRole("button", { name: "Panoramica", exact: true }).click();

    // Rendered Markdown heading, bold, table, code block with Copy button, bar & line charts
    await page.getByRole("heading", { name: "Panoramica infrastruttura" }).waitFor();
    assert.equal(await page.locator("strong", { hasText: "operativo" }).count(), 1);
    assert.equal(await page.locator("table th", { hasText: "Nodo" }).count(), 1);
    assert.equal(await page.locator("table td", { hasText: "pve-02" }).count(), 1);
    await page.getByRole("img", { name: "CPU per nodo Proxmox bar chart" }).waitFor();
    await page.getByRole("img", { name: "Andamento carico line chart" }).waitFor();
    await page.getByRole("button", { name: "Copy" }).waitFor();

    // Safe relative link kept, javascript: link neutralized, no XSS executed
    assert.equal(await page.locator('a[href="/monitoring/"]', { hasText: "vai al monitoring" }).count(), 1);
    assert.equal(await page.locator('a[href^="javascript:"]').count(), 0);
    assert.equal(await page.evaluate(() => Boolean(window.__xss)), false);

    assert.deepEqual(errors, [], `page errors at ${width}px: ${errors.join("; ")}`);
    await context.close();
  }
});
