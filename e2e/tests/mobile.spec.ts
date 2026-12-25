import AxeBuilder from "@axe-core/playwright";
import { test, expect } from "../fixtures/test";
import { sendMail } from "../fixtures/smtp";

// Runs in the "mobile" project only (a phone viewport, touch, mobile user
// agent): the layouts that differ below the md and lg breakpoints.

test.describe("on a phone", () => {
  test("read an email, search, and use the bulk bar", async ({ signedIn: page, world }) => {
    const inbox = await world.newInbox(`phone-${world.uid}`);
    await sendMail({ to: inbox.address, subject: `Boarding pass ${world.uid}`, text: "Gate 12, seat 4A" });
    await sendMail({ to: inbox.address, subject: `Receipt ${world.uid}`, text: "Thanks for your order" });

    await page.goto(`/inboxes/${inbox.id}`);
    const list = page.getByRole("checkbox", { name: /^Select email from / });
    await expect(list).toHaveCount(2);

    // The list and the reading pane share the screen: opening an email
    // replaces the list, and "Back to list" brings it back.
    await page.getByRole("button", { name: new RegExp(`Boarding pass ${world.uid}`) }).tap();
    await expect(page.getByRole("heading", { name: `Boarding pass ${world.uid}` })).toBeVisible();
    await page.getByRole("tab", { name: "Plain Text" }).tap();
    await expect(page.getByRole("tabpanel", { name: "Plain Text" })).toContainText("Gate 12, seat 4A");
    await page.getByRole("button", { name: "Back to list" }).tap();
    await expect(list).toHaveCount(2);

    // Search, kept in the URL.
    const filters = page.getByRole("search", { name: "Search and filter emails" });
    const search = filters.getByRole("searchbox", { name: "Search emails by sender, subject or text" });
    await search.fill("receipt");
    await expect(list).toHaveCount(1);
    await expect(list.first()).toHaveAccessibleName(new RegExp(`Receipt ${world.uid}`));
    await expect.poll(() => new URL(page.url()).searchParams.get("q")).toBe("receipt");
    await search.fill("");
    await expect(list).toHaveCount(2);

    // The bulk bar fits the screen and works.
    await page.getByRole("checkbox", { name: "Select all emails on this page" }).check();
    const bulkBar = page.getByRole("toolbar", { name: /^Actions for 2 selected/ });
    await expect(bulkBar).toBeVisible();
    const box = await bulkBar.boundingBox();
    const viewport = page.viewportSize()!;
    expect(box!.x).toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(viewport.width);
    await bulkBar.getByRole("button", { name: "Mark read" }).tap();
    await expect(page.getByText("2 emails marked read").first()).toBeVisible();
    await expect
      .poll(async () =>
        (await world.user.client.get<{ data: { is_read: boolean }[] }>(`/inboxes/${inbox.id}/emails`)).data.every(
          (e) => e.is_read,
        ),
      )
      .toBe(true);

    // Nothing on the page scrolls sideways.
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(viewport.width);

    // Let the toast finish sliding in before checking colours.
    await page.waitForFunction(() =>
      document.getAnimations().every((a) => a.playState !== "running" || a.effect?.getTiming().iterations === Infinity),
    );
    const results = await new AxeBuilder({ page })
      .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
      .analyze();
    const blocking = results.violations.filter((v) => v.impact === "serious" || v.impact === "critical");
    expect(
      blocking.map((v) => `${v.id}: ${v.nodes.map((n) => `${n.target.join(" ")} ${n.failureSummary ?? ""}`).join(", ")}`),
    ).toEqual([]);
  });

  test.describe("settings", () => {
    test.use({ orgRole: "admin" });

    test("the section select replaces the side navigation", async ({ signedIn: page }) => {
      await page.goto("/settings?section=general");
      // The side navigation is hidden; the select is the way between sections.
      await expect(page.getByRole("navigation", { name: "Settings sections" })).toBeHidden();
      const section = page.getByRole("combobox", { name: "Section" });
      await expect(section).toBeVisible();
      await expect(section).toHaveText(/General/);

      await section.tap();
      await page.getByRole("option", { name: "Users" }).tap();
      await expect(page).toHaveURL(/section=users/);
      await expect(section).toHaveText(/Users/);

      // The URL drives it too, across a reload and back.
      await page.reload();
      await expect(section).toHaveText(/Users/);
      await page.goBack();
      await expect(page).toHaveURL(/section=general/);
      await expect(section).toHaveText(/General/);
    });

    test("the organization switcher in the menu asks about unsaved settings", async ({ signedIn: page, world }) => {
      const mainOrg = (await world.admin.get<{ name: string }>(`/orgs/${world.orgId}`)).name;
      const other = await world.secondOrg();
      const ask = page.getByRole("alertdialog", { name: "Discard unsaved changes?" });
      const menu = page.getByRole("dialog", { name: "Navigation" });
      const switchTo = async () => {
        await page.getByRole("button", { name: "Open menu" }).tap();
        await menu.getByRole("button", { name: `Organization: ${mainOrg}. Switch organization` }).tap();
        await page.getByRole("menuitem", { name: other.name }).tap();
      };
      // Saves are held, so the edit stays unsaved whatever the autosave timing.
      const saves = /\/api\/v1\/orgs\/[^/?]+(\/settings)?(\?.*)?$/;
      const sent: string[] = [];
      await page.route(saves, (route) => {
        if (route.request().method() === "GET") return route.fallback();
        sent.push(route.request().method());
      });

      await page.goto("/settings?section=general");
      const name = page.getByLabel("Name", { exact: true });
      await expect(name).toHaveValue(mainOrg);
      await name.fill(`${mainOrg} (edited)`);

      await switchTo();
      await expect(ask).toBeVisible();
      await ask.getByRole("button", { name: "Keep editing" }).tap();
      await expect(ask).toBeHidden();
      if (await menu.isVisible()) await page.keyboard.press("Escape");
      await expect(menu).toBeHidden();
      await expect(page).toHaveURL(/section=general$/);
      await expect(name).toHaveValue(`${mainOrg} (edited)`);

      await switchTo();
      await ask.getByRole("button", { name: "Discard changes" }).tap();
      await expect(page).toHaveURL(/\/$/);
      await expect(menu).toBeHidden();
      await page.getByRole("button", { name: "Open menu" }).tap();
      await expect(menu.getByRole("button", { name: `Organization: ${other.name}. Switch organization` })).toBeVisible();
      expect(sent).toEqual([]);
    });
  });
});
