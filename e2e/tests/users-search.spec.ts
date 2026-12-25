// Settings, Users & Members: the search and the filters run on the server
// over every account, so a match beyond the first page of the list is found,
// and the result count and the pagination describe the matches, not the
// page on screen.

import type { Page } from "@playwright/test";
import { test, expect, signIn, uid } from "../fixtures/test";
import { adminClient, adminCredentials, orgId } from "../fixtures/admin";
import { deleteAccounts, insertAccounts } from "../fixtures/db";

const searchBox = (page: Page) => page.getByRole("searchbox", { name: "Search users" });
const results = (page: Page) => page.getByRole("search").getByRole("status");

test("a system admin finds accounts beyond the first page, and pages through the matches", async ({ page }) => {
  const prefix = `srch-${uid()}`;
  // Sixty accounts older than any other, so the unfiltered list (newest
  // first, 50 a page) has them on its last pages.
  const ids = await insertAccounts(prefix, "people.e2e.test", 60, 60 * 24 * 365 * 20);
  try {
    const admin = await adminClient();
    const O = `/orgs/${await orgId()}`;
    for (const id of ids.slice(0, 5)) await admin.post(`${O}/members/add`, { user_id: id, role: "member" });
    const oldest = `${prefix}-59@people.e2e.test`;

    const { email, password } = adminCredentials();
    await signIn(page.context(), email, password);
    await page.goto("/settings?section=users");
    await expect(page.getByText("Users & Members", { exact: true }).first()).toBeVisible();
    await expect(results(page)).toHaveText(/^\d+ results$/);
    await expect(page.getByRole("row").filter({ hasText: oldest })).toHaveCount(0);

    // The prefix matches all sixty: 50 on the first page, 10 on the second.
    await searchBox(page).fill(prefix);
    await expect(results(page)).toHaveText("60 results");
    const rows = page.getByRole("row").filter({ hasText: prefix });
    await expect(rows).toHaveCount(50);
    await page.getByRole("button", { name: "Next", exact: true }).click();
    await expect(rows).toHaveCount(10);
    await expect(rows.filter({ hasText: oldest })).toHaveCount(1);

    // The oldest account's own address finds it straight away, on page 1.
    await searchBox(page).fill(oldest);
    await expect(results(page)).toHaveText("1 result");
    await expect(page.getByRole("row").filter({ hasText: oldest })).toHaveCount(1);
    await expect(page.getByRole("button", { name: "Next", exact: true })).toHaveCount(0);

    // The summary's members toggle filters the matches on the server too.
    await searchBox(page).fill(prefix);
    await expect(results(page)).toHaveText("60 results");
    await page.getByRole("button", { name: "5 members", exact: true }).click();
    await expect(results(page)).toHaveText("5 results");
    await expect(rows).toHaveCount(5);
    for (const n of ["00", "01", "02", "03", "04"]) await expect(rows.filter({ hasText: `${prefix}-${n}@` })).toHaveCount(1);

    // A search with no match says so.
    await searchBox(page).fill(`${prefix}-none`);
    await expect(results(page)).toHaveText("0 results");
    await expect(page.getByText("No matching users")).toBeVisible();
    await page.getByRole("button", { name: "Clear", exact: true }).click();
    await expect(searchBox(page)).toHaveValue("");
    await expect(results(page)).not.toHaveText("0 results");
  } finally {
    await deleteAccounts(ids);
  }
});

test.describe("an organization admin", () => {
  test.use({ orgRole: "admin" });

  test("searches the organization's members on the server, and nobody else", async ({ signedIn: page, world }) => {
    const person = await world.newPerson("findme");
    const outsiders = await insertAccounts(`findme-${world.uid}-out`, "people.e2e.test", 1);
    try {
      await page.goto("/settings?section=users");
      await searchBox(page).fill(`findme-${world.uid}`);
      await expect(results(page)).toHaveText("1 result");
      await expect(page.getByRole("row").filter({ hasText: person.email })).toHaveCount(1);
      await expect(page.getByRole("row").filter({ hasText: `findme-${world.uid}-out` })).toHaveCount(0);
    } finally {
      await deleteAccounts(outsiders);
    }
  });
});
