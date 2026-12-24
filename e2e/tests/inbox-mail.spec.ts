import fs from "node:fs";
import { test, expect } from "../fixtures/test";
import { sendMail } from "../fixtures/smtp";

const ORANGE = "rgb(234, 88, 12)";
const ARABIC = "مرحبا بالعالم";

interface EmailSummary {
  id: string;
  subject: string;
  is_read: boolean;
}

async function emails(client: { get<T>(p: string): Promise<T> }, inboxId: string): Promise<EmailSummary[]> {
  return (await client.get<{ data: EmailSummary[] }>(`/inboxes/${inboxId}/emails?per_page=100`)).data;
}

test.describe("inboxes and mail", () => {
  test("create an inbox, receive mail live, read the sanitised HTML and download the attachment", async ({
    signedIn: page,
    world,
  }) => {
    const alias = `live-${world.uid}`;

    // Create the inbox from the home page with a chosen alias.
    await page.goto("/");
    await page.getByRole("button", { name: "Customize" }).click();
    await page.getByLabel("Custom email alias").fill(alias);
    await page.getByRole("button", { name: "Generate Email Address" }).click();
    await expect(page.getByText(`${alias}@${world.domain.name}`).first()).toBeVisible();
    await page.getByRole("button", { name: "Open Inbox" }).click();
    await expect(page.getByRole("heading", { name: `${alias}@${world.domain.name}`, level: 1 })).toBeVisible();
    await expect(page.getByRole("status", { name: "Connected, listening for new emails" })).toBeVisible();
    await expect(page.getByText("0 emails").first()).toBeVisible();

    // Real mail over SMTP: HTML with inline CSS, an attachment, Arabic text,
    // and markup the sanitiser must drop.
    const csv = `id,name\n1,${ARABIC}\n2,second row\n`;
    const subject = `Monthly report ${world.uid}`;
    await sendMail({
      to: `${alias}@${world.domain.name}`,
      subject,
      text: `${ARABIC}\nPlain-text part.`,
      html: `<!doctype html><html><head><style>p { color: blue }</style></head><body>
        <h1 style="font-family: Arial, sans-serif">Report ready</h1>
        <p id="greeting" dir="rtl" style="color: ${ORANGE}; font-weight: 700">${ARABIC}</p>
        <p id="cta"><a href="https://example.com/report" style="text-decoration: underline">Open the report</a></p>
        <script>parent.document.title = "pwned"</script>
        <img src="x" onerror="parent.document.title='pwned'" alt="">
        <p id="clicky" onclick="alert(1)">Click me</p>
      </body></html>`,
      attachments: [{ filename: "report.csv", content: csv, contentType: "text/csv" }],
    });

    // It shows up without a reload.
    const row = page.getByRole("button", { name: new RegExp(`Unread\\..*${subject}`) });
    await expect(row).toBeVisible();
    await expect(page.getByText("1 email").first()).toBeVisible();

    // Open it: the HTML renders in a sandboxed frame without scripts.
    await row.click();
    const frameEl = page.locator('iframe[title="Email content"]');
    await expect(frameEl).toBeVisible();
    const sandbox = (await frameEl.getAttribute("sandbox")) ?? "";
    expect(sandbox.split(/\s+/)).not.toContain("allow-scripts");
    expect(sandbox.split(/\s+/)).not.toContain("allow-same-origin");
    const srcdoc = (await frameEl.getAttribute("srcdoc")) ?? "";
    expect(srcdoc).not.toMatch(/<script/i);
    expect(srcdoc).not.toMatch(/onerror|onclick/i);

    const frame = page.frameLocator('iframe[title="Email content"]');
    const greeting = frame.locator("#greeting");
    await expect(greeting).toHaveText(ARABIC);
    // The inline style survived sanitising; the <style> block did not.
    await expect(greeting).toHaveCSS("color", ORANGE);
    await expect(greeting).toHaveCSS("font-weight", "700");
    await expect(frame.getByRole("link", { name: "Open the report" })).toHaveAttribute("href", "https://example.com/report");
    await expect(page).not.toHaveTitle("pwned");

    // The plain-text part, Arabic intact.
    await page.getByRole("tab", { name: /text/i }).click();
    await expect(page.getByText(ARABIC).first()).toBeVisible();

    // Download the attachment.
    const download = page.waitForEvent("download");
    await page.getByRole("button", { name: "Download report.csv" }).click();
    const file = await download;
    expect(file.suggestedFilename()).toBe("report.csv");
    expect(fs.readFileSync(await file.path(), "utf8")).toBe(csv);

    // Opening it marked it read.
    const [stored] = await emails(world.user.client, (await world.user.client.get<{ data: { id: string; full_address: string }[] }>(`/inboxes?search=${alias}`)).data[0].id);
    expect(stored.is_read).toBe(true);
  });

  test("search in Arabic, filter, keep filters in the URL, bulk mark read and delete with a partial failure", async ({
    signedIn: page,
    world,
  }) => {
    const inbox = await world.newInbox(`bulk-${world.uid}`);
    const arabicSubject = `تقرير المبيعات ${world.uid}`;
    await sendMail({ to: inbox.address, subject: arabicSubject, text: "الربع الثالث" });
    await sendMail({
      to: inbox.address,
      subject: `Invoice ${world.uid}`,
      text: "Your invoice is attached.",
      attachments: [{ filename: "invoice.txt", content: "total: 42" }],
    });
    await sendMail({ to: inbox.address, subject: `Welcome ${world.uid}`, text: "Welcome aboard" });
    await expect.poll(async () => (await emails(world.user.client, inbox.id)).length).toBe(3);

    await page.goto(`/inboxes/${inbox.id}`);
    // One selection checkbox per listed email, read or not.
    const list = page.getByRole("checkbox", { name: /^Select email from / });
    await expect(list).toHaveCount(3);

    // Arabic full-text search (subject and body).
    const filters = page.getByRole("search", { name: "Search and filter emails" });
    const search = filters.getByRole("searchbox", { name: "Search emails by sender, subject or text" });
    await search.fill("المبيعات");
    await expect(list).toHaveCount(1);
    await expect(list.first()).toHaveAccessibleName(new RegExp(arabicSubject));
    const q = () => new URL(page.url()).searchParams.get("q");
    await expect.poll(q).toBe("المبيعات");
    await search.fill("الثالث");
    await expect.poll(q).toBe("الثالث");
    await expect(list).toHaveCount(1);
    await expect(list.first()).toHaveAccessibleName(new RegExp(arabicSubject));

    // The search survives a reload, from the URL.
    await page.reload();
    await expect(search).toHaveValue("الثالث");
    await expect(list).toHaveCount(1);
    await search.fill("");
    await expect(list).toHaveCount(3);

    // Filters: with attachments only, then also kept in the URL.
    await filters.getByRole("button", { name: "Attachments" }).click();
    await expect(list).toHaveCount(1);
    await expect(list.first()).toHaveAccessibleName(new RegExp(`Invoice ${world.uid}`));
    await expect(page).toHaveURL(/[?&]attachments=1/);
    await page.reload();
    await expect(filters.getByRole("button", { name: "Attachments" })).toHaveAttribute("aria-pressed", "true");
    await expect(list).toHaveCount(1);
    await filters.getByRole("button", { name: "Attachments" }).click();
    await expect(list).toHaveCount(3);

    // Bulk mark read.
    const bulkBar = page.getByRole("toolbar", { name: /^Actions for \d+ selected/ });
    const readStatus = filters.getByRole("group", { name: "Read status" });
    await readStatus.getByRole("button", { name: "Unread" }).click();
    await expect(list).toHaveCount(3);
    await readStatus.getByRole("button", { name: "All" }).click();
    await page.getByRole("checkbox", { name: "Select all emails on this page" }).check();
    await expect(page.getByText("3 emails selected")).toBeVisible();
    await bulkBar.getByRole("button", { name: "Mark read" }).click();
    await expect(page.getByText("3 emails marked read").first()).toBeVisible();
    await expect.poll(async () => (await emails(world.user.client, inbox.id)).every((e) => e.is_read)).toBe(true);
    await readStatus.getByRole("button", { name: "Unread" }).click();
    await expect(list).toHaveCount(0);
    await readStatus.getByRole("button", { name: "All" }).click();
    await expect(list).toHaveCount(3);

    // Bulk delete while one of the selected emails is deleted elsewhere: the
    // other two go, and the report names the one that could not be.
    await page.getByRole("checkbox", { name: "Select all emails on this page" }).check();
    await expect(page.getByText("3 emails selected")).toBeVisible();
    const gone = (await emails(world.user.client, inbox.id)).find((e) => e.subject === `Welcome ${world.uid}`)!;
    await world.user.client.delete(`/emails/${gone.id}`);
    await bulkBar.getByRole("button", { name: "Delete" }).click();
    const confirm = page.getByRole("alertdialog").or(page.getByRole("dialog", { name: /Delete \d+ emails/ }));
    await confirm.getByRole("button", { name: /^Delete \d+$/ }).click();
    const warning = page.getByText(/2 emails deleted, 1 not found/);
    await expect(warning).toBeVisible();
    await page.getByRole("button", { name: "Details" }).click();
    const report = page.getByRole("dialog", { name: "1 not processed" });
    await expect(report).toBeVisible();
    await expect(report).toContainText(`Welcome ${world.uid}`);
    await page.keyboard.press("Escape");

    await expect(list).toHaveCount(0);
    expect(await emails(world.user.client, inbox.id)).toHaveLength(0);
  });
});
