import type { Route } from "@playwright/test";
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

    test("unsaved settings ask before leaving, by a link or by Back", async ({ signedIn: page }) => {
      const sections = page.getByRole("navigation", { name: "Settings sections" });
      const ask = page.getByRole("alertdialog", { name: "Discard unsaved changes?" });

      // General autosaves an edit two seconds after it is made, and on a slow
      // machine that can fall between two of the steps below. The saves are
      // held unanswered for the whole test, so the edit stays unsaved (and
      // guarded) whatever the timing; none is sent while the page asks.
      const held: Route[] = [];
      const saves = /\/api\/v1\/orgs\/[^/?]+(\/settings)?(\?.*)?$/;
      await page.route(saves, (route) => {
        if (route.request().method() === "GET") return route.fallback();
        held.push(route);
      });

      await page.goto("/settings?section=users");
      await sections.getByRole("link", { name: /^General\b/ }).click();
      await expect(page).toHaveURL(/section=general/);
      const name = page.getByLabel("Name", { exact: true });
      const original = await name.inputValue();
      await name.fill(`${original} (edited)`);

      // Another section: "Keep editing" stays, with the edit and the URL.
      await sections.getByRole("link", { name: /^Users\b/ }).click();
      await expect(ask).toBeVisible();
      // While asking, the edit is not saved behind the question: longer than
      // the autosave delay passes without a save.
      const sentBefore = held.length;
      await page.waitForTimeout(2_500);
      expect(held.length).toBe(sentBefore);
      await ask.getByRole("button", { name: "Keep editing" }).click();
      await expect(ask).toBeHidden();
      await expect(page).toHaveURL(/section=general/);
      await expect(name).toHaveValue(`${original} (edited)`);

      // Another page of the app, through the sidebar.
      await page.getByRole("link", { name: "Domains", exact: true }).first().click();
      await expect(ask).toBeVisible();
      await ask.getByRole("button", { name: "Keep editing" }).click();
      await expect(page).toHaveURL(/\/settings\?section=general/);

      // Back: asked too, and staying keeps the page.
      await page.goBack();
      await expect(ask).toBeVisible();
      await ask.getByRole("button", { name: "Keep editing" }).click();
      await expect(page).toHaveURL(/section=general/);
      await expect(name).toHaveValue(`${original} (edited)`);

      // Discarding goes where Back was heading, and nothing was saved.
      await page.goBack();
      await ask.getByRole("button", { name: "Discard changes" }).click();
      await expect(page).toHaveURL(/section=users/);
      await page.unroute(saves);
      for (const route of held) await route.abort();
      await sections.getByRole("link", { name: /^General\b/ }).click();
      await expect(page.getByLabel("Name", { exact: true })).toHaveValue(original);
    });
  });
});
