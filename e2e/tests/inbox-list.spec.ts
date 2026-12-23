import { test, expect } from "../fixtures/test";
import { sendMail } from "../fixtures/smtp";

interface InboxRow {
  id: string;
  full_address: string;
  expires_at: string;
}

test("inbox list: filter, sort and renew in bulk", async ({ signedIn: page, world }) => {
  // Three inboxes with different lifetimes; one has unread mail.
  const soon = await world.newInbox(`soon-${world.uid}`, "5m");
  const mid = await world.newInbox(`mid-${world.uid}`, "30m");
  const late = await world.newInbox(`late-${world.uid}`, "2h");
  await sendMail({ to: mid.address, subject: "Ping", text: "unread mail" });
  await expect
    .poll(async () => (await world.user.client.get<{ data: unknown[] }>(`/inboxes/${mid.id}/emails`)).data.length)
    .toBe(1);

  await page.goto("/inboxes");
  const table = page.getByRole("table", { name: /^Inboxes, page/ });
  const addresses = table.getByRole("link");
  const filters = page.getByRole("search", { name: "Search and filter inboxes" });
  await expect(addresses).toHaveCount(3);

  // Sort.
  const sort = filters.getByRole("combobox", { name: "Sort inboxes" });
  await sort.click();
  await page.getByRole("option", { name: "Expires soonest" }).click();
  await expect(addresses).toHaveText([soon.address, mid.address, late.address]);
  await sort.click();
  await page.getByRole("option", { name: "Expires latest" }).click();
  await expect(addresses).toHaveText([late.address, mid.address, soon.address]);
  await expect(page).toHaveURL(/sort=expires_desc/);

  // Status: expiring soon (under ten minutes left).
  await filters.getByRole("group", { name: "Status" }).getByRole("button", { name: "Expiring soon" }).click();
  await expect(addresses).toHaveText([soon.address]);
  await filters.getByRole("group", { name: "Status" }).getByRole("button", { name: "Active" }).click();
  await expect(addresses).toHaveCount(3);

  // Has unread.
  await filters.getByRole("button", { name: "Has unread" }).click();
  await expect(addresses).toHaveText([mid.address]);
  await filters.getByRole("button", { name: "Has unread" }).click();
  await expect(addresses).toHaveCount(3);

  // Address search, kept in the URL across a reload together with the sort.
  await filters.getByRole("searchbox", { name: "Search inboxes by address or domain" }).fill(`late-${world.uid}`);
  await expect(addresses).toHaveText([late.address]);
  await expect.poll(() => new URL(page.url()).searchParams.get("q")).toBe(`late-${world.uid}`);
  await page.reload();
  await expect(addresses).toHaveText([late.address]);
  await expect(sort).toHaveText("Expires latest");
  await filters.getByRole("button", { name: "Clear search" }).click();
  await expect(addresses).toHaveCount(3);

  // Team filter.
  await filters.getByRole("combobox", { name: "Filter by team" }).click();
  await page.getByRole("option", { name: world.team.name }).click();
  await expect(addresses).toHaveCount(3);

  // Bulk renew the two shorter-lived inboxes.
  const before = await world.user.client.get<{ data: InboxRow[] }>("/inboxes?per_page=100");
  const expiry = (rows: InboxRow[], id: string) => Date.parse(rows.find((r) => r.id === id)!.expires_at);
  await table.getByRole("checkbox", { name: `Select ${soon.address}` }).check();
  await table.getByRole("checkbox", { name: `Select ${mid.address}` }).check();
  const bar = page.getByRole("toolbar", { name: "Actions for 2 selected inboxes" });
  await bar.getByRole("button", { name: "Renew" }).click();
  await page.getByRole("alertdialog", { name: "Renew 2 inboxes?" }).getByRole("button", { name: "Renew 2" }).click();
  await expect(page.getByText("2 inboxes renewed")).toBeVisible();

  const after = await world.user.client.get<{ data: InboxRow[] }>("/inboxes?per_page=100");
  expect(expiry(after.data, soon.id)).toBeGreaterThan(expiry(before.data, soon.id));
  expect(expiry(after.data, mid.id)).toBeGreaterThan(expiry(before.data, mid.id));
  expect(expiry(after.data, late.id)).toBe(expiry(before.data, late.id));
});
