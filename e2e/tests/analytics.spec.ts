import fs from "node:fs";
import { test, expect } from "../fixtures/test";
import { sendMail } from "../fixtures/smtp";

/** RFC 4180 rows, enough for the export (quoted fields, doubled quotes). */
function parseCsv(text: string): string[][] {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quoted) {
      if (c === '"' && text[i + 1] === '"') {
        field += '"';
        i++;
      } else if (c === '"') quoted = false;
      else field += c;
    } else if (c === '"') quoted = true;
    else if (c === ",") {
      row.push(field);
      field = "";
    } else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      row.push(field);
      rows.push(row);
      row = [];
      field = "";
    } else field += c;
  }
  if (field !== "" || row.length) rows.push([...row, field]);
  return rows;
}

const isoDay = (d: Date) => d.toISOString().slice(0, 10);

test("analytics: presets, a custom range against the previous period, CSV export", async ({ signedIn: page, world }) => {
  // Two emails and one inbox in this test's team, so its numbers are exact.
  const inbox = await world.newInbox(`stats-${world.uid}`);
  await sendMail({ to: inbox.address, subject: "One", text: "first" });
  await sendMail({ to: inbox.address, subject: "Two", text: "second" });
  await expect
    .poll(async () => (await world.user.client.get<{ data: unknown[] }>(`/inboxes/${inbox.id}/emails`)).data.length)
    .toBe(2);

  await page.goto("/analytics");
  const period = page.getByRole("region", { name: "Selected period" });
  await period.getByRole("combobox", { name: "View" }).click();
  await page.getByRole("option", { name: `Team: ${world.team.name}` }).click();
  await expect(page).toHaveURL(new RegExp(`team=${world.team.id}`));

  const ranges = period.getByRole("group", { name: "Date range" });
  const metric = (key: string) => period.locator(`[data-metric="${key}"]`);

  // The default is the last 30 days, each figure set against the 30 before.
  await expect(ranges.getByRole("button", { name: "Last 30 days" })).toHaveAttribute("aria-pressed", "true");
  await expect(period.getByText(/compared with/)).toBeVisible();
  await expect(metric("emails_received")).toContainText("2");
  await expect(metric("inboxes_created")).toContainText("1");
  await expect(period.getByText("New: none in the previous period, 2 now").first()).toBeVisible();
  await expect(period.getByText(/previous period/)).toHaveCount(4);

  // Presets.
  for (const [label, key] of [
    ["Last 24 hours", "24h"],
    ["Last 7 days", "7d"],
    ["Last 12 months", "12m"],
  ] as const) {
    await ranges.getByRole("button", { name: label }).click();
    await expect(ranges.getByRole("button", { name: label })).toHaveAttribute("aria-pressed", "true");
    await expect(page).toHaveURL(new RegExp(`range=${key}`));
    await expect(metric("emails_received")).toContainText("2");
    await expect(period.getByText(/previous period/)).toHaveCount(4);
  }

  // A custom range: the last three days.
  const today = new Date();
  const from = isoDay(new Date(today.getTime() - 2 * 86_400_000));
  const to = isoDay(today);
  await ranges.getByRole("button", { name: "Custom range" }).click();
  const form = page.getByRole("form", { name: "Custom date range" });
  await form.getByLabel("From", { exact: true }).fill(from);
  await form.getByLabel("To", { exact: true }).fill(to);
  await form.getByRole("button", { name: "Apply" }).click();
  await expect(page).toHaveURL(new RegExp(`range=custom&from=${from}&to=${to}`));
  await expect(ranges.getByRole("button", { name: /^Custom range: / })).toHaveAttribute("aria-pressed", "true");
  await expect(metric("emails_received")).toContainText("2");
  await expect(period.getByText(/compared with/)).toBeVisible();

  // The range is in the URL: a reload keeps it.
  await page.reload();
  await expect(ranges.getByRole("button", { name: /^Custom range: / })).toHaveAttribute("aria-pressed", "true");

  // Export the visible range and read it back.
  const download = page.waitForEvent("download");
  await period.getByRole("button", { name: "Export CSV" }).click();
  const file = await download;
  expect(file.suggestedFilename()).toMatch(/\.csv$/);
  const rows = parseCsv(fs.readFileSync(await file.path(), "utf8")).filter((r) => r.length > 1);
  expect(rows[0]).toEqual([
    "bucket_start",
    "emails_received",
    "inboxes_created",
    "storage_bytes",
    "previous_bucket_start",
    "previous_emails_received",
    "previous_inboxes_created",
    "previous_storage_bytes",
  ]);
  const body = rows.slice(1);
  expect(body.length).toBeGreaterThanOrEqual(3); // at least one bucket per day
  const sum = (col: number) => body.reduce((n, r) => n + Number(r[col] || 0), 0);
  expect(sum(1)).toBe(2);
  expect(sum(2)).toBe(1);
  expect(sum(5)).toBe(0);
  for (const r of body) {
    if (r[0]) expect(Number.isNaN(Date.parse(r[0]))).toBe(false);
    if (r[4]) expect(Date.parse(r[4])).toBeLessThan(Date.parse(`${from}T00:00:00Z`));
  }
  await expect(page.getByText("Analytics exported as CSV")).toBeVisible();
});
