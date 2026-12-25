// The organization switcher, for someone who belongs to two organizations:
// it shows the other organization's data, and it asks before throwing away
// unsaved settings (the navigation guard covers it like any other way of
// leaving the page).

import type { Page, Route } from "@playwright/test";
import { test, expect } from "../fixtures/test";
import { WEB_URL } from "../fixtures/env";

const switcher = (page: Page, org: string) =>
  page.getByRole("button", { name: `Organization: ${org}. Switch organization` });

async function chooseOrg(page: Page, from: string, to: string) {
  await switcher(page, from).click();
  await page.getByRole("menuitem", { name: to }).click();
}

test.describe("organization switcher", () => {
  // A member of the first organization (who sees the teams they are in) and
  // an admin of the second.
  test("switching shows the other organization's teams and settings, and back", async ({ signedIn: page, world }) => {
    const mainOrg = (await world.admin.get<{ name: string }>(`/orgs/${world.orgId}`)).name;
    const secondTeam = `Second team ${world.uid}`;
    const other = await world.secondOrg({ teams: [secondTeam] });

    await page.goto("/teams");
    await expect(page.getByRole("heading", { name: "Teams", level: 1 })).toBeVisible();
    await expect(page.getByText(world.team.name, { exact: true }).first()).toBeVisible();
    await expect(page.getByText(secondTeam, { exact: true })).toHaveCount(0);

    // The menu lists both, the current one marked.
    await switcher(page, mainOrg).click();
    const menu = page.getByRole("menu");
    await expect(menu.getByRole("menuitem")).toHaveCount(2);
    await expect(menu.getByRole("menuitem", { name: mainOrg }).getByLabel("Current")).toBeVisible();
    await expect(menu.getByRole("menuitem", { name: other.name }).getByLabel("Current")).toHaveCount(0);
    await menu.getByRole("menuitem", { name: other.name }).click();

    // The home page of the other organization; its teams, not the first one's.
    await expect(page).toHaveURL(`${WEB_URL}/`);
    await expect(switcher(page, other.name)).toBeVisible();
    await page.getByRole("link", { name: "Teams", exact: true }).first().click();
    await expect(page.getByRole("heading", { name: "Teams", level: 1 })).toBeVisible();
    await expect(page.getByText(secondTeam, { exact: true }).first()).toBeVisible();
    await expect(page.getByText(world.team.name, { exact: true })).toHaveCount(0);

    // Its settings are the other organization's.
    await page.getByRole("link", { name: "Settings", exact: true }).first().click();
    await expect(page.getByLabel("Name", { exact: true })).toHaveValue(other.name);

    // And back.
    await chooseOrg(page, other.name, mainOrg);
    await expect(switcher(page, mainOrg)).toBeVisible();
    await page.getByRole("link", { name: "Teams", exact: true }).first().click();
    await expect(page.getByText(world.team.name, { exact: true }).first()).toBeVisible();
    await expect(page.getByText(secondTeam, { exact: true })).toHaveCount(0);
  });

  test.describe("as an admin of both", () => {
  test.use({ orgRole: "admin" });

  test("unsaved settings ask before switching: keep editing stays, discard switches without saving", async ({ signedIn: page, world }) => {
    const mainOrg = (await world.admin.get<{ name: string }>(`/orgs/${world.orgId}`)).name;
    const other = await world.secondOrg();
    const ask = page.getByRole("alertdialog", { name: "Discard unsaved changes?" });

    // General saves an edit two seconds after it is made. Saves are held for
    // the whole test, so the edit stays unsaved (and guarded) whatever the
    // timing; the test then checks that none was ever sent.
    const held: Route[] = [];
    const saves = /\/api\/v1\/orgs\/[^/?]+(\/settings)?(\?.*)?$/;
    await page.route(saves, (route) => {
      if (route.request().method() === "GET") return route.fallback();
      held.push(route);
    });

    await page.goto("/settings?section=general");
    const name = page.getByLabel("Name", { exact: true });
    await expect(name).toHaveValue(mainOrg);
    const edited = `${mainOrg} (edited ${world.uid})`;
    await name.fill(edited);

    // Keep editing: the organization and the edit stay.
    await chooseOrg(page, mainOrg, other.name);
    await expect(ask).toBeVisible();
    await ask.getByRole("button", { name: "Keep editing" }).click();
    await expect(ask).toBeHidden();
    await expect(page).toHaveURL(/\/settings\?section=general$/);
    await expect(switcher(page, mainOrg)).toBeVisible();
    await expect(name).toHaveValue(edited);
    // The menu can be used again straight away (nothing left blocking the page).
    await expect(switcher(page, mainOrg)).toBeEnabled();

    // Discard: the switch goes ahead and the edit is dropped, unsaved.
    await chooseOrg(page, mainOrg, other.name);
    await expect(ask).toBeVisible();
    await ask.getByRole("button", { name: "Discard changes" }).click();
    await expect(ask).toBeHidden();
    await expect(page).toHaveURL(`${WEB_URL}/`);
    await expect(switcher(page, other.name)).toBeVisible();

    const nonGet = held.filter((r) => r.request().method() !== "GET");
    expect(nonGet.map((r) => `${r.request().method()} ${r.request().url()}`)).toEqual([]);
    await page.unroute(saves);
    expect((await world.admin.get<{ name: string }>(`/orgs/${world.orgId}`)).name).toBe(mainOrg);

    // Nothing is held any more: back in the first organization, its settings
    // show the saved name, and leaving asks nothing.
    await chooseOrg(page, other.name, mainOrg);
    await expect(ask).toBeHidden();
    await expect(switcher(page, mainOrg)).toBeVisible();
    await page.getByRole("link", { name: "Settings", exact: true }).first().click();
    await expect(page.getByLabel("Name", { exact: true })).toHaveValue(mainOrg);
  });
  });
});
