// First run: a fresh install opens the setup wizard. This walks it through
// the browser and keeps the platform admin's credentials for the fixtures,
// which use that account to create each test's users, teams and domains.
// Every other project depends on this one (see playwright.config.ts).

import fs from "node:fs";
import path from "node:path";
import { test, expect } from "@playwright/test";
import { call } from "../fixtures/api";
import { ADMIN_FILE, type AdminCredentials } from "../fixtures/admin";
import { MAILER_HOST, MAILER_PORT, PASSWORD } from "../fixtures/env";

test("a fresh install starts at the setup wizard and completes it", async ({ page }) => {
  const { data: status } = await call<{ completed: boolean }>("GET", "/setup/status");
  expect(status.completed, "the suite needs a fresh, migrated database").toBe(false);

  const admin: AdminCredentials = {
    email: "owner@e2e.test",
    password: PASSWORD,
    displayName: "Platform Owner",
    orgName: "E2E Org",
    domain: "setup.e2e.test",
  };

  // Any page sends a fresh install to the wizard.
  await page.goto("/login");
  await expect(page).toHaveURL(/\/setup$/);
  await expect(page.getByText("Infrastructure ready")).toBeVisible();

  const next = page.getByRole("button", { name: "Next" });

  // 1. Admin account
  await page.getByLabel("Display name").fill(admin.displayName);
  await page.getByLabel("Email").fill(admin.email);
  await expect(next).toBeDisabled();
  await page.getByLabel("Password").fill(admin.password);
  await next.click();

  // 2. Organization
  await page.getByLabel("Organization name").fill(admin.orgName);
  await next.click();

  // 3. Outbound email: the Mailpit sink, so verification and invite mail can
  // be read back.
  await page.getByLabel("SMTP Host").fill(MAILER_HOST);
  await page.getByLabel("Port").fill(String(MAILER_PORT));
  await page.getByLabel(/From address/).fill("noreply@e2e.test");
  await next.click();

  // 4. Object storage: the bundled MinIO the stack configures is chosen
  // already; its real write test passes, every step of it.
  await expect(page.getByText(/becomes the platform owner/)).toBeVisible();
  const bundled = page.getByRole("radio", { name: /Bundled MinIO/ });
  await expect(bundled).toBeChecked();
  await expect(page.getByRole("button", { name: "Skip" })).toHaveCount(0);
  await page.getByRole("button", { name: "Test connection" }).click();
  await expect(page.getByText("Connection test passed")).toBeVisible({ timeout: 20_000 });
  await expect(page.getByTestId("probe-result").getByRole("listitem")).toHaveCount(5);
  await next.click();

  // 5. Domain
  await page.getByLabel("Domain name").fill(admin.domain);
  await expect(page.getByText("Valid domain format")).toBeVisible();
  await next.click();

  // 6-8. Team, branding and invites are optional.
  await page.getByLabel("Team name").fill("Platform");
  await next.click();
  await page.getByRole("button", { name: "Skip" }).click();
  await page.getByRole("button", { name: "Skip" }).click();

  // 9. Review
  await expect(page.getByText(`${MAILER_HOST}:${MAILER_PORT}`)).toBeVisible();
  await expect(page.getByText(admin.domain)).toBeVisible();
  await expect(page.getByText("Bundled MinIO")).toBeVisible();
  await expect(page.getByText(`${admin.email} · platform owner`)).toBeVisible();
  await page.getByRole("button", { name: "Complete Setup" }).click();

  // Signed in and sent into the app.
  await expect(page).toHaveURL(/\/inboxes/, { timeout: 20_000 });
  await expect(page.getByRole("navigation").first()).toBeVisible();

  // The wizard is now closed for good.
  const { data: after } = await call<{ completed: boolean }>("GET", "/setup/status");
  expect(after.completed).toBe(true);
  await page.goto("/setup");
  await expect(page).not.toHaveURL(/\/setup/);

  fs.mkdirSync(path.dirname(ADMIN_FILE), { recursive: true });
  fs.writeFileSync(ADMIN_FILE, JSON.stringify(admin, null, 2));
});
