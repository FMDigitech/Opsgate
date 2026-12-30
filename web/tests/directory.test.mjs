// Run after 'npm run build'. Verifies that a directory is added from its server name alone, plus an account.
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

async function open(user, handler) {
  const page = await (await browser.newContext({ viewport: { width: 1280, height: 844 } })).newPage();
  const errors = [], refused = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.route("**/api/**", (route) => {
    const p = new URL(route.request().url()).pathname;
    const json = (b, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(b) });
    if (p === "/api/auth/me")
      return json({ id: 1, email: "me@opsgate.local", active: true, realm_id: null, created_at: "2026-12-15T00:00:00Z", ...user });
    const answer = handler(p, route.request());
    if (answer === 403) {
      refused.push(p);
      return json({ error: "your group has no access to this section" }, 403);
    }
    return json(answer);
  });
  return { page, errors, refused };
}

test("A mapped group can be limited to folders and sections, an admin group cannot", async () => {
  let saved;
  const realm = { id: 7, name: "corp", url: "ldaps://dc1.corp.test:636", enabled: true, users: 0,
    mappings: [{ group_dn: "cn=ops", role: "operator", folder_ids: null, sections: null }] };
  const { page, errors } = await open({ role: "admin" }, (p, req) => {
    if (p === "/api/realms/7/mappings") saved = JSON.parse(req.postData());
    if (p === "/api/realms") return [realm];
    if (p === "/api/folders") return [{ id: 1, name: "Milan", parent_id: null }, { id: 2, name: "Web", parent_id: 1 }];
    return p === "/api/users" ? [] : {};
  });
  await page.goto(origin + "/users/", { waitUntil: "networkidle" });
  await page.getByRole("button", { name: /Groups/ }).first().click();
  const tutorial = page.getByText("How to create a group and what to give it");
  assert.equal(await page.getByText("New-ADGroup").isVisible(), false); // open by itself only while no group is mapped
  await tutorial.click();
  await page.getByText("New-ADGroup").waitFor();
  if (process.env.SHOT) await page.screenshot({ path: process.env.SHOT + "/tutorial.png" });
  await tutorial.click();
  await page.getByText("Can reach: all hosts · all sections").click();
  await page.getByLabel("All hosts").uncheck();
  await page.getByText("Can reach: no hosts").waitFor();
  await page.getByLabel("Milan / Web").check();
  await page.getByText("1 folder · all sections except Kubernetes and Proxmox").waitFor();
  await page.getByLabel("All sections").uncheck();
  await page.getByLabel("Hosts", { exact: true }).check();
  await page.getByLabel("Backups").check();
  if (process.env.SHOT) await page.screenshot({ path: process.env.SHOT + "/limits.png" });
  await page.getByRole("button", { name: "Save" }).click();
  await page.getByRole("dialog").waitFor({ state: "hidden" });
  assert.deepEqual(saved.mappings, [{ group_dn: "cn=ops", role: "operator", folder_ids: [2], sections: ["hosts", "backups"] }]);

  await page.getByRole("button", { name: /Groups/ }).first().click();
  await page.getByRole("dialog").locator("select").first().selectOption("admin");
  assert.equal(await page.getByText("Can reach:").count(), 0);
  assert.deepEqual(errors, []);
});

test("A limited person sees only their sections, and their pages ask for nothing else", async () => {
  const { page, errors, refused } = await open(
    { role: "operator", folder_ids: [2], sections: ["backups", "monitoring", "kubernetes"] },
    (p) => (p === "/api/dashboard" ? {} : /^\/api\/(backups|monitoring|k8s)\//.test(p) ? [] : 403),
  );
  for (const path of ["/backups/", "/monitoring/", "/containers/"]) {
    await page.goto(origin + path, { waitUntil: "networkidle" });
    assert.equal(await page.getByText("no access to this section").count(), 0, path);
  }
  const links = await page.getByRole("navigation", { name: "Main" }).getByRole("link").allInnerTexts();
  assert.deepEqual(links.map((l) => l.trim()), ["Overview", "Monitoring", "Containers", "Backups", "Approvals"]);
  assert.equal(await page.getByRole("button", { name: "Docker" }).count(), 0);
  await page.keyboard.press("Control+k");
  await page.getByLabel("Search pages and hosts").waitFor();
  assert.deepEqual(refused, []);
  assert.deepEqual(errors, []);
});

test("Add directory detects the settings from the server name, then opens the group mapping", async () => {
  const page = await (await browser.newContext({ viewport: { width: 1280, height: 844 } })).newPage();
  const errors = [];
  let created = null;
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.route("**/api/**", async (route) => {
    const p = new URL(route.request().url()).pathname;
    const body = () => JSON.parse(route.request().postData() ?? "null");
    const json = (b, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(b) });
    const realm = { id: 7, name: "corp", url: "ldaps://dc1.corp.test:636", enabled: true, users: 0, mappings: [] };
    if (p === "/api/auth/me")
      return json({ id: 1, email: "admin@opsgate.local", role: "admin", active: true, realm_id: null, created_at: "2026-12-15T00:00:00Z" });
    if (p === "/api/realms/detect") {
      if (body().host === "nocert.test")
        return json({ kind: "ad", url: "krb5://dc1.nocert.test:389", fingerprint: "", domain: "nocert.test", base_dns: ["DC=nocert,DC=test"] });
      if (body().host !== "corp.test") return json({ error: "no directory found" }, 400);
      return json({ kind: "ad", url: realm.url, fingerprint: "ab".repeat(32), domain: "corp.test", base_dns: ["DC=corp,DC=test"] });
    }
    if (p === "/api/realms" && route.request().method() === "POST") {
      created = body();
      return json(realm, 201);
    }
    if (p === "/api/realms") return json(created ? [realm] : []);
    if (p === "/api/users") return json([]);
    return json({});
  });

  await page.goto(origin + "/users/", { waitUntil: "networkidle" });
  await page.getByRole("button", { name: "Add directory" }).click();
  const server = page.getByLabel("Server or domain");
  await server.fill("nowhere.test");
  await server.press("Enter");
  await page.getByText("no directory found").waitFor();
  assert.equal(await page.getByLabel("Service account password").count(), 0);

  await server.fill("nocert.test");
  await server.press("Enter");
  await page.getByText("encrypted with Kerberos").waitFor();
  assert.equal(await page.getByLabel(/^Certificate fingerprint/).count(), 0);

  await server.fill("corp.test");
  await server.press("Enter");
  await page.getByText("Active Directory · corp.test").waitFor();
  await page.getByLabel(/^Service account \(/).fill("svc-opsgate");
  await page.getByLabel("Service account password").fill("secret");
  await page.getByRole("button", { name: "Connect directory" }).click();
  await page.getByText("Groups and roles · corp").waitFor();
  assert.deepEqual(created, {
    url: "ldaps://dc1.corp.test:636", kind: "ad", name: "corp", base_dn: "DC=corp,DC=test",
    bind_dn: "svc-opsgate", bind_password: "secret", fingerprint: "", nested: false,
  });
  assert.deepEqual(errors, []);
});

test("The sign-in page offers the domain and the local account, and remembers the choice", async () => {
  const sent = [];
  const { page, errors } = await open({ role: "admin" }, (p, req) => {
    if (p === "/api/auth/login") sent.push(JSON.parse(req.postData()));
    if (p === "/api/auth/setup") return { needs_setup: false, directories: [{ id: 7, name: "corp" }] };
    return p === "/api/dashboard" ? {} : [];
  });
  const signIn = async (user) => {
    await page.locator("#email").fill(user);
    await page.locator("#password").fill("test-password");
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await page.waitForURL("**/overview/");
    await page.goto(origin + "/login/", { waitUntil: "networkidle" });
  };
  await page.goto(origin + "/login/", { waitUntil: "networkidle" });
  const choice = page.getByLabel("Sign in with");
  assert.deepEqual(await choice.locator("option").allInnerTexts(), ["Domain corp", "Local OpsGate account"]);
  assert.equal(await choice.inputValue(), "7");
  if (process.env.SHOT) await page.screenshot({ path: process.env.SHOT + "/login.png" });
  await signIn("anna");
  assert.equal(await choice.inputValue(), "7");
  await choice.selectOption("0");
  await signIn("admin@opsgate.local");
  assert.equal(await choice.inputValue(), "0");
  assert.deepEqual(sent.map((b) => [b.email, b.realm]), [["anna", 7], ["admin@opsgate.local", 0]]);
  assert.deepEqual(errors, []);
});
