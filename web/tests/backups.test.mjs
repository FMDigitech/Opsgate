// Run after 'npm run build'. Verifies the /backups/ UI in headless Chromium (desktop + mobile).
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

test("backups page renders jobs, runs, verification report and dialogs on desktop and mobile", async () => {
  for (const width of [1280, 390]) {
    const context = await browser.newContext({ viewport: { width, height: 844 } });
    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", (e) => errors.push(String(e)));

    await page.route("**/api/**", async (route) => {
      const p = new URL(route.request().url()).pathname;
      const json = (body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
      if (p === "/api/auth/me") return json({ id: 1, email: "admin@opsgate.local", role: "admin", active: true, realm_id: null, created_at: "2026-12-15T00:00:00Z" });
      if (p === "/api/hosts") return json([{ id: 1, name: "docker-01", address: "10.0.0.10", port: 22, username: "ops", credential_id: 1, credential_name: "key", folder_id: null, group_id: null, group_name: null, profile: "trusted", host_key: null, tags: [], created_at: "2026-12-15T00:00:00Z" }]);
      if (p === "/api/backups/targets") return json([{ id: 1, name: "local-main", kind: "local", config: { path: "/data/backups" }, secret_set: false, created_at: "2026-12-15T00:00:00Z" }]);
      if (p === "/api/backups/jobs") return json([{
        id: 1, name: "prod-pg", enabled: true, host_id: 1, host_name: "docker-01",
        source_kind: "postgres", source_config: { container: "pg-1", database: "shop", username: "postgres" }, source_secret_set: true,
        target_id: 1, target_name: "local-main", target_kind: "local",
        schedule: "0 2 * * *", retention_count: 7, encrypt: true,
        verify_enabled: true, verify_host_id: 1, verify_host_name: "docker-01", verify_schedule: "0 4 * * 0", verify_config: { image: "postgres:16-alpine" },
        last_backup_at: "2026-12-15T02:00:00Z", last_backup_status: "ok",
        last_verify_at: "2026-12-15T04:00:00Z", last_verify_status: "verified",
        created_at: "2026-12-15T00:00:00Z",
      }]);
      if (p === "/api/backups/runs") return json([{
        id: 10, job_id: 1, job_name: "prod-pg", source_kind: "postgres", target_name: "local-main",
        trigger: "manual", triggered_by: "admin@opsgate.local", status: "ok",
        started_at: "2026-12-15T02:00:00Z", finished_at: "2026-12-15T02:00:05Z", duration_ms: 5000,
        artifact_key: "job-1/run10.sql.gz.enc", size_bytes: 16384, sha256: "abcdef0123456789", encrypted: true,
        last_verify_status: "verified", last_verified_at: "2026-12-15T04:00:00Z",
      }]);
      if (p === "/api/backups/verifications") return json([{
        id: 20, job_id: 1, job_name: "prod-pg", run_id: 10, verify_host_id: 1, verify_host_name: "docker-01",
        trigger: "schedule", triggered_by: "scheduler", status: "verified",
        started_at: "2026-12-15T04:00:00Z", finished_at: "2026-12-15T04:00:04Z", duration_ms: 4000,
        checksum_ok: true, restore_ok: true, check_ok: true,
        summary: "Checksum OK, restored in postgres:16-alpine, 4 tables verified",
        report: "[04:00:01] SHA-256 checksum verified\n[04:00:04] Verification succeeded",
      }]);
      return json({});
    });

    await page.goto(origin + "/backups/", { waitUntil: "networkidle" });
    await page.getByRole("heading", { name: "Backups", exact: true }).waitFor();
    await page.getByText("prod-pg").waitFor();

    // Open Verifications tab and inspect full report modal.
    await page.getByRole("tab", { name: /Verifications/ }).click();
    await page.getByText("Checksum OK, restored in postgres:16-alpine").waitFor();
    await page.getByRole("button", { name: "Report" }).click();
    await page.getByText("Decrypt & SHA-256").waitFor();
    await page.getByText("SHA-256 checksum verified").waitFor();
    await page.getByRole("button", { name: "Close" }).first().click();

    // Open New Job dialog and toggle independent restore verification.
    await page.getByRole("button", { name: "New job" }).click();
    await page.getByRole("heading", { name: "New backup job" }).waitFor();
    await page.getByRole("checkbox", { name: /Verify restores automatically/ }).check();
    await page.getByLabel("Dedicated Docker verify host").waitFor();
    await page.getByRole("button", { name: "Cancel" }).click();

    assert.deepEqual(errors, [], `page errors at ${width}px: ${errors.join("; ")}`);
    await context.close();
  }
});
