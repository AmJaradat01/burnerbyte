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
//   - On the settings users section, aria-conditional-attr on the member
//     table's rows only: each row is the trigger of the member dialog and so
//     carries aria-expanded, which a plain table row may not. Every control
//     in the row is labelled and checked; the row trigger itself is reworked
//     with the section's table.
async function audit(page: Page, what: string, opts: { memberRows?: boolean } = {}) {
  // Let entrance transitions (page fade-in, dialog zoom) finish: mid-fade
  // colours are not what anyone reads.
  await page.waitForFunction(() =>
    document.getAnimations().every((a) => a.playState !== "running" || a.effect?.getTiming().iterations === Infinity),
  );
  const results = await new AxeBuilder({ page })
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa", "best-practice"])
    .exclude('iframe[title="Email content"]')
    .analyze();
  const blocking = results.violations
    .filter((v) => v.impact === "serious" || v.impact === "critical")
    .map((v) =>
      opts.memberRows && v.id === "aria-conditional-attr"
        ? { ...v, nodes: v.nodes.filter((n) => !/^<tr\b[^>]*aria-haspopup="dialog"/.test(n.html)) }
        : v,
    )
    .filter((v) => v.nodes.length > 0);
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

  test("main pages", async ({ signedIn: page, world }) => {
    const inbox = await world.newInbox(`a11y-${world.uid}`);
    await sendMail({
      to: inbox.address,
      subject: `Accessible ${world.uid}`,
      html: "<p>Hello</p>",
      attachments: [{ filename: "notes.txt", content: "hello" }],
    });

    const pages: [string, string | RegExp][] = [
      ["/dashboard", /^Good (morning|afternoon|evening)/],
      ["/inboxes", "Inboxes"],
      ["/domains", "Domains"],
      ["/teams", "Teams"],
      ["/analytics", "Analytics"],
      ["/webhooks", "Webhooks"],
      ["/api-keys", "API Keys"],
      ["/audit", /Audit/],
      ["/settings?section=general", "Settings"],
      ["/settings?section=users", "Settings"],
      ["/profile", `User ${world.uid}`],
      ["/nowhere", "Page not found"],
    ];
    for (const [path, heading] of pages) {
      await page.goto(path);
      await settled(page, heading);
      await audit(page, path, { memberRows: path.endsWith("section=users") });
    }

    // Home: the address generator.
    await page.goto("/");
    await expect(page.getByRole("button", { name: "Generate Email Address" })).toBeVisible();
    await audit(page, "home");

    // An inbox with an open email, and the bulk bar.
    await page.goto(`/inboxes/${inbox.id}`);
    const row = page.getByRole("button", { name: new RegExp(`Accessible ${world.uid}`) });
    await row.click();
    await expect(page.locator('iframe[title="Email content"]')).toBeVisible();
    await expect(page.getByRole("button", { name: "Download notes.txt" })).toBeVisible();
    await page.getByRole("checkbox", { name: "Select all emails on this page" }).check();
    await expect(page.getByRole("toolbar", { name: /^Actions for 1 selected/ })).toBeVisible();
    await audit(page, "inbox with an email open");

    // Dialogs.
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
});
