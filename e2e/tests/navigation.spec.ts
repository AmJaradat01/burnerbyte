import { test, expect } from "../fixtures/test";

test.describe("navigation", () => {
  test("an unknown address is a 404 page, signed out", async ({ page }) => {
    const res = await page.goto("/no-such-page/at-all");
    expect(res?.status()).toBe(404);
    await expect(page.getByRole("heading", { name: "Page not found", level: 1 })).toBeVisible();
    await expect(page.getByText("/no-such-page/at-all")).toBeVisible();
    await page.getByRole("link", { name: "Go to the home page" }).click();
    await expect(page).toHaveURL(/\/$/);
  });

  test.describe("signed in", () => {
    test.use({ orgRole: "admin" });

    test("an unknown address is a 404 page in the app, with the command palette", async ({ signedIn: page }) => {
      await page.goto("/inboxes");
      await expect(page.getByRole("heading", { name: "Inboxes", level: 1 })).toBeVisible();
      const res = await page.goto("/inboxes/oops/not/here");
      expect(res?.status()).toBe(404);
      await expect(page.getByRole("heading", { name: "Page not found", level: 1 })).toBeVisible();
      // The app's navigation is still there.
      await expect(page.getByRole("navigation", { name: "Main navigation" })).toBeVisible();

      // Search pages opens the command palette; it navigates by keyboard.
      await page.getByRole("button", { name: "Search pages" }).click();
      const palette = page.getByRole("dialog", { name: "Command palette" });
      await expect(palette).toBeVisible();
      await palette.getByRole("combobox").fill("analytics");
      await expect(palette.getByRole("option", { name: /Analytics/ }).first()).toBeVisible();
      await page.keyboard.press("Enter");
      await expect(page).toHaveURL(/\/analytics/);
      await expect(page.getByRole("heading", { name: "Analytics", level: 1 })).toBeVisible();
      await expect(palette).toBeHidden();

      // And with the shortcut, from any page.
      await page.keyboard.press("ControlOrMeta+k");
      await expect(palette).toBeVisible();
      await palette.getByRole("combobox").fill("domains");
      await page.keyboard.press("Enter");
      await expect(page).toHaveURL(/\/domains$/);
      await expect(page.getByRole("heading", { name: "Domains", level: 1 })).toBeVisible();
    });

    test("leaving a page while it loads lands on the next page, not a stuck skeleton", async ({ signedIn: page }) => {
      await page.goto("/inboxes");
      await expect(page.getByRole("heading", { name: "Inboxes", level: 1 })).toBeVisible();
      const nav = page.getByRole("navigation", { name: "Main navigation" });
      // Click through several pages without waiting for any of them.
      for (const name of ["Domains", "Teams", "Analytics", "Webhooks", "API Keys"]) {
        await nav.getByRole("link", { name, exact: true }).click();
      }
      await expect(page).toHaveURL(/\/api-keys$/);
      await expect(page.getByRole("heading", { name: "API Keys", level: 1 })).toBeVisible();
      await expect(page.locator('[aria-busy="true"]')).toHaveCount(0);

      // Back walks the history the clicks made.
      await page.goBack();
      await expect(page).toHaveURL(/\/webhooks$/);
      await expect(page.getByRole("heading", { name: "Webhooks", level: 1 })).toBeVisible();
      await expect(page.locator('[aria-busy="true"]')).toHaveCount(0);
    });

    test("settings sections have their own URLs", async ({ signedIn: page }) => {
      const sections = page.getByRole("navigation", { name: "Settings sections" });
      const link = (name: string) => sections.getByRole("link", { name: new RegExp(`^${name}\\b`) });

      await page.goto("/settings?section=users");
      await expect(link("Users")).toHaveAttribute("aria-current", "page");
      await expect(link("General")).not.toHaveAttribute("aria-current", "page");

      await link("General").click();
      await expect(page).toHaveURL(/section=general/);
      await expect(link("General")).toHaveAttribute("aria-current", "page");

      await page.reload();
      await expect(link("General")).toHaveAttribute("aria-current", "page");

      await page.goBack();
      await expect(page).toHaveURL(/section=users/);
      await expect(link("Users")).toHaveAttribute("aria-current", "page");

      // The hash form works too, and a section the viewer may not open (an
      // org admin is not a platform admin) falls back to the first one.
      await page.goto("/settings#users");
      await expect(link("Users")).toHaveAttribute("aria-current", "page");
      await page.goto("/settings?section=system");
      await expect(link("General")).toHaveAttribute("aria-current", "page");
      await expect(link("System")).toHaveCount(0);
    });
  });
});
