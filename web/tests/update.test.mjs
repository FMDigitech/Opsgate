// Run after 'npm run build'. Update button: offered to admins, applied, and the page reloads on the new version.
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
  const type = { html: "text/html", css: "text/css", js: "text/javascript", woff2: "font/woff2" }[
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

test("admin updates from the sidebar", async () => {
  const page = await browser.newPage({ viewport: { width: 1280, height: 844 } });
  page.setDefaultTimeout(15000);
  let applied = 0;
  await page.route("**/api/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    const json = (body, status = 200) =>
      route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
    const version = applied ? "0.2.0" : "0.1.0";
    if (path === "/api/auth/me")
      return json({ id: 1, email: "a@b.c", role: "admin", active: true, realm_id: null, created_at: "2026-12-16T00:00:00Z" });
    if (path === "/api/health") return json({ status: "ok", version });
    if (path === "/api/dashboard") return json({ version });
    if (path === "/api/update" && route.request().method() === "POST") {
      applied++;
      return json({ version: "0.2.0" }, 202);
    }
    if (path === "/api/update")
      return json({ current: version, latest: "0.2.0", available: !applied, can_apply: true });
    return json({ error: "not mocked" }, 503);
  });

  await page.goto(origin + "/audit/");
  await page.getByRole("button", { name: "Update to 0.2.0" }).click();
  await page.getByRole("button", { name: "Update now" }).click();
  await page.getByRole("button", { name: "Updating…" }).waitFor();
  await page.getByText("OpsGate 0.2.0").waitFor();
  await page.getByRole("dialog").waitFor({ state: "detached" });
  assert.equal(applied, 1);
  await page.close();
});

test("every role sees the version, also in the collapsed sidebar", async () => {
  const page = await browser.newPage({ viewport: { width: 1280, height: 844 } });
  page.setDefaultTimeout(5000);
  await page.route("**/api/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    const json = (body, status = 200) =>
      route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
    if (path === "/api/auth/me")
      return json({ id: 2, email: "r@b.c", role: "readonly", active: true, realm_id: null, created_at: "2026-12-16T00:00:00Z" });
    if (path === "/api/dashboard") return json({ version: "0.1.0" });
    return json({ error: "not mocked" }, 503);
  });

  await page.goto(origin + "/audit/");
  const version = page.locator(".sidebar-version");
  await version.getByText("0.1.0").waitFor();
  await page.getByRole("button", { name: "Collapse sidebar" }).click();
  assert.ok(await version.isVisible());
  assert.equal(await page.getByRole("button", { name: /Update to/ }).count(), 0);
  await page.close();
});
