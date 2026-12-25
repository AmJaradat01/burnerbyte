import AxeBuilder from "@axe-core/playwright";
import type { Page } from "@playwright/test";
import { test, expect } from "../fixtures/test";
import { sendMail } from "../fixtures/smtp";

// axe-core on the main pages, failing on serious and critical violations.
// WCAG 2.2 A and AA rules plus axe's best practices.
//
// Excluded, narrowly:
//   - The email body iframe's document: it is the sender's HTML, rendered
//     sandboxed as received, and not the app's markup.
async function audit(page: Page, what: string) {
  // Let entrance transitions (page fade-in, dialog zoom) finish: mid-fade
  // colours are not what anyone reads.
  await page.waitForFunction(() =>
    document.getAnimations().every((a) => a.playState !== "running" || a.effect?.getTiming().iterations === Infinity),
  );
  const results = await new AxeBuilder({ page })
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"])
    .exclude('iframe[title="Email content"]')
    .analyze();
  const blocking = results.violations.filter((v) => v.impact === "serious" || v.impact === "critical");
  const report = blocking.map((v) => `${v.id} (${v.impact}): ${v.help}\n${v.nodes.map((n) => `    ${n.target.join(" ")}`).join("\n")}`);
  expect(report, `${what}: axe violations`).toEqual([]);
}

/** Waits for a page's loading placeholder to give way to the page. */
async function settled(page: Page, heading: string | RegExp) {
  await expect(page.getByRole("heading", { name: heading, level: 1 })).toBeVisible();
  await expect(page.locator('[aria-busy="true"]')).toHaveCount(0);
}

test("signed-out pages", async ({ page }) => {
  await page.goto("/login");
  await expect(page.getByRole("button", { name: "Sign in", exact: true })).toBeVisible();
  await audit(page, "login");

  await page.goto("/register");
  await expect(page.getByLabel("Email")).toBeVisible();
  await audit(page, "register");

  await page.goto("/forgot-password");
  await expect(page.getByLabel("Email")).toBeVisible();
  await audit(page, "forgot password");

  await page.goto("/missing-page");
  await settled(page, "Page not found");
  await audit(page, "404 signed out");
});

test.describe("signed-in pages", () => {
  test.use({ orgRole: "admin" });

  // The main pages are audited in groups, each its own test, so that every
  // test stays well within the timeout; together they cover every page.
  async function auditPages(page: Page, pages: [string, string | RegExp][]) {
    for (const [path, heading] of pages) {
      await page.goto(path);
      await settled(page, heading);
      await audit(page, path);
    }
  }

  test("main pages: dashboard, inboxes, domains and teams", async ({ signedIn: page }) => {
    await auditPages(page, [
      ["/dashboard", /^Good (morning|afternoon|evening)/],
      ["/inboxes", "Inboxes"],
      ["/domains", "Domains"],
      ["/teams", "Teams"],
    ]);
  });

  test("main pages: analytics, webhooks, API keys and audit", async ({ signedIn: page }) => {
    await auditPages(page, [
      ["/analytics", "Analytics"],
      ["/webhooks", "Webhooks"],
      ["/api-keys", "API Keys"],
      ["/audit", /Audit/],
    ]);
  });

  test("main pages: settings, profile, not found and home", async ({ signedIn: page, world }) => {
    await auditPages(page, [
      ["/settings?section=general", "Settings"],
      ["/settings?section=users", "Settings"],
      ["/profile", `User ${world.uid}`],
      ["/nowhere", "Page not found"],
    ]);

    // Home: the address generator.
    await page.goto("/");
    await expect(page.getByRole("button", { name: "Generate Email Address" })).toBeVisible();
    await audit(page, "home");
  });

  test("main pages: an inbox with an email open", async ({ signedIn: page, world }) => {
    const inbox = await world.newInbox(`a11y-${world.uid}`);
    await sendMail({
      to: inbox.address,
      subject: `Accessible ${world.uid}`,
      html: "<p>Hello</p>",
      attachments: [{ filename: "notes.txt", content: "hello" }],
    });

    // An inbox with an open email, and the bulk bar.
    await page.goto(`/inboxes/${inbox.id}`);
    const row = page.getByRole("button", { name: new RegExp(`Accessible ${world.uid}`) });
    await row.click();
    await expect(page.locator('iframe[title="Email content"]')).toBeVisible();
    await expect(page.getByRole("button", { name: "Download notes.txt" })).toBeVisible();
    await page.getByRole("checkbox", { name: "Select all emails on this page" }).check();
    await expect(page.getByRole("toolbar", { name: /^Actions for 1 selected/ })).toBeVisible();
    await audit(page, "inbox with an email open");
  });

  test("main pages: domain and team dialogs", async ({ signedIn: page }) => {
    await page.goto("/domains");
    await settled(page, "Domains");
    await page.getByRole("button", { name: "Add Domain" }).click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await audit(page, "add domain dialog");

    await page.goto("/teams");
    await settled(page, "Teams");
    await page.getByRole("button", { name: "Create Team" }).click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await audit(page, "create team dialog");
  });

  test("main pages: API key and webhook dialogs and the command palette", async ({ signedIn: page }) => {
    await page.goto("/api-keys");
    await settled(page, "API Keys");
    await page.getByRole("button", { name: "Create API Key" }).click();
    await expect(page.getByRole("dialog", { name: "Create an API key" }).getByLabel("Name")).toBeVisible();
    await audit(page, "create API key dialog");

    await page.goto("/webhooks");
    await settled(page, "Webhooks");
    await page.getByRole("button", { name: "Add Webhook" }).click();
    await expect(page.getByRole("dialog", { name: "Create a webhook" })).toBeVisible();
    await audit(page, "create webhook dialog");

    await page.keyboard.press("Escape");
    await page.keyboard.press("ControlOrMeta+k");
    await expect(page.getByRole("dialog", { name: "Command palette" })).toBeVisible();
    await audit(page, "command palette");
  });

  test("labels and keyboard paths axe cannot judge", async ({ signedIn: page, world }) => {
    // The organization name field is named by its visible label.
    await page.goto("/settings?section=general");
    await settled(page, "Settings");
    const name = page.getByLabel("Name", { exact: true });
    await expect(name).toBeVisible();
    await expect(name).toHaveValue(/\S/);

    // A member's details open from the keyboard: the name is a button.
    await page.goto("/settings?section=users");
    await settled(page, "Settings");
    const details = page.getByRole("button", { name: `${world.user.display_name}, view details` });
    await expect(details).toHaveAttribute("aria-expanded", "false");
    await details.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toBeHidden();
    await expect(details).toHaveAttribute("aria-expanded", "false");

    // A notification is a button that Enter opens.
    const inbox = await world.newInbox(`kbd-${world.uid}`);
    await page.goto("/dashboard");
    await settled(page, /^Good (morning|afternoon|evening)/);
    await sendMail({ to: inbox.address, subject: `Keyboard ${world.uid}`, text: "hello" });
    const bell = page.getByRole("button", { name: /^Notifications, \d+ unread$/ });
    await expect(bell).toBeVisible();
    await bell.focus();
    await page.keyboard.press("Enter");
    const item = page.getByRole("button", { name: new RegExp(`New email received.*Keyboard ${world.uid}`) });
    await item.focus();
    await expect(item).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(new RegExp(`/inboxes/${inbox.id}$`));
  });
});
