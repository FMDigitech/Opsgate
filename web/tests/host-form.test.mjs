// Run after 'npm run build'. Verifies Add Host hides Username when a saved credential with username is selected.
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

test("Add Host hides Username when saved credential has username and submits it automatically", async () => {
  const context = await browser.newContext({ viewport: { width: 1280, height: 844 } });
  const page = await context.newPage();
  const errors = [];
  let createdHost = null;
  page.on("pageerror", (e) => errors.push(String(e)));

  await page.route("**/api/**", async (route) => {
    const p = new URL(route.request().url()).pathname;
    const json = (body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
    if (p === "/api/auth/me")
      return json({ id: 1, email: "admin@opsgate.local", role: "admin", active: true, realm_id: null, created_at: "2026-12-15T00:00:00Z" });
    if (p === "/api/hosts" && route.request().method() === "POST") {
      createdHost = JSON.parse(route.request().postData() ?? "null");
      return json({ id: 10, ...createdHost, tags: [], created_at: "2026-12-15T00:00:00Z" }, 201);
    }
    if (p === "/api/hosts") return json([]);
    if (p === "/api/credentials")
      return json([{ id: 5, name: "prod-key", kind: "ssh_key", username: "ubuntu", created_at: "2026-12-15T00:00:00Z" }]);
    if (p === "/api/groups" || p === "/api/tags" || p === "/api/folders") return json([]);
    return json({});
  });

  await page.goto(origin + "/hosts/", { waitUntil: "networkidle" });
  await page.getByRole("button", { name: "Add host" }).first().click();

  // Default (no saved credential): Username box IS visible
  await page.getByLabel("Username").waitFor();

  // Select saved credential with username -> Username box disappears
  await page.getByLabel("SSH credential").selectOption("5");
  assert.equal(await page.getByLabel("Username").count(), 0);
  await page.getByText(/SSH username ubuntu comes from this credential/).waitFor();

  // Submit host without typing username
  await page.getByLabel("Name").fill("web-01");
  await page.getByLabel("Address").fill("10.0.0.30");
  await page.locator("dialog button[type='submit']").click();
  await page.locator("dialog").waitFor({ state: "detached" });

  assert.equal(createdHost.credential_id, 5);
  assert.equal(createdHost.username, "ubuntu");
  assert.deepEqual(errors, []);
  await context.close();
});
