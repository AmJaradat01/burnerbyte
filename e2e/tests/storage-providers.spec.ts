// Storage providers and the platform owner, through the real API: only the
// owner changes storage, every change re-verifies the password, the
// destructive ones need the name typed back, credentials never come back,
// internal endpoints are refused, and the owner role moves to another system
// admin with both of them emailed.
//
// The settings UI does the same: the owner adds a second bucket on the
// stack's MinIO, tests it, saves it and makes it active; mail received then is
// stored there and downloads; the bundled storage is made active again. Both
// api and smtpd reach that MinIO, so tests running meanwhile keep working: a
// file stays readable from the provider that holds it. A local-disk provider
// is never made active, as the api and smtpd containers do not share a disk.
//
// Moving stored files is driven from the Stored files page: this test's own
// attachments go from the bundled bucket to a second bucket on the same
// MinIO and still download afterwards. It sits in this serial file because
// the last test hands the owner role away for a while.

import fs from "node:fs";
import type { Page } from "@playwright/test";
import { test, expect, signIn, uid } from "../fixtures/test";
import { adminClient, adminCredentials, orgId } from "../fixtures/admin";
import { ApiError, call, login, register, type Client } from "../fixtures/api";
import {
  ARCHIVE_ACCESS_KEY,
  ARCHIVE_BUCKET,
  ARCHIVE_ENDPOINT,
  ARCHIVE_SECRET_KEY,
  PASSWORD,
  STORAGE_ACCESS_KEY,
  STORAGE_ENDPOINT,
  STORAGE_SECRET_KEY,
} from "../fixtures/env";
import { waitForMail } from "../fixtures/mailpit";
import { sendMail } from "../fixtures/smtp";

const BOOTSTRAP = "b0075742-0000-4000-8000-000000000001";

// One after another: the last test hands the owner role away for a while.
test.describe.configure({ mode: "serial" });

interface Provider {
  id: string;
  kind: string;
  name: string;
  active: boolean;
  managed_by_config: boolean;
  secret_set: string[];
  config: Record<string, unknown>;
}

async function status(p: Promise<unknown>): Promise<{ status: number; code?: string; body: Record<string, unknown> }> {
  try {
    await p;
    return { status: 200, body: {} };
  } catch (e) {
    if (!(e instanceof ApiError)) throw e;
    const body = (e.body ?? {}) as Record<string, unknown>;
    return { status: e.status, code: body.code as string | undefined, body };
  }
}

/** A registered account made a system admin by the owner. */
async function newSystemAdmin(owner: Client, label: string): Promise<{ id: string; email: string; client: Client }> {
  const email = `${label}-${uid()}@people.e2e.test`;
  const u = await register(email, `${label} ${uid()}`);
  await owner.patch(`/admin/users/${u.id}`, { is_system_admin: true });
  return { id: u.id, email, client: await login(email) };
}

test("storage: the owner manages providers; other admins only read", async () => {
  const owner = await adminClient();
  const { email: ownerEmail } = adminCredentials();

  // The account that completed the wizard is the owner.
  const me = await owner.get<{ owner: { email: string; assigned_via: string }; you_are_owner: boolean }>("/admin/storage/owner");
  expect(me.you_are_owner).toBe(true);
  expect(me.owner.email).toBe(ownerEmail);

  const { providers } = await owner.get<{ providers: Provider[] }>("/admin/storage/providers");
  const boot = providers.find((p) => p.id === BOOTSTRAP)!;
  expect(boot.managed_by_config).toBe(true);
  expect(providers.filter((p) => p.active)).toHaveLength(1);
  const kinds = await owner.get<{ kinds: { kind: string }[] }>("/admin/storage/kinds");
  expect(kinds.kinds.map((k) => k.kind)).toEqual(["minio", "local", "s3", "r2", "azure", "gcs"]);

  // Another system admin reads, and changes nothing.
  const other = await newSystemAdmin(owner, "storage-admin");
  const seen = await other.client.get<{ providers: Provider[] }>("/admin/storage/providers");
  expect(seen.providers.map((p) => p.id)).toContain(BOOTSTRAP);
  for (const attempt of [
    () => other.client.post("/admin/storage/providers", { kind: "local", name: "x", config: { path: "/tmp/x" }, password: PASSWORD }),
    () => other.client.post(`/admin/storage/providers/${BOOTSTRAP}/test`),
    () => other.client.post(`/admin/storage/providers/${BOOTSTRAP}/activate`, { confirm: boot.name, password: PASSWORD }),
    () => other.client.post("/admin/storage/owner/transfer", { user_id: other.id, confirm: other.email, password: PASSWORD }),
  ]) {
    expect(await status(attempt())).toMatchObject({ status: 403, code: "not_platform_owner" });
  }
  // A member is not even shown the list.
  const member = await login((await register(`storage-member-${uid()}@people.e2e.test`, "Member")).email);
  expect((await status(member.get("/admin/storage/providers"))).status).toBe(403);

  // The bundled storage passes the real write test.
  const test1 = await owner.post<{ ok: boolean; steps: { name: string; ok: boolean }[] }>(`/admin/storage/providers/${BOOTSTRAP}/test`);
  expect(test1.ok).toBe(true);
  expect(test1.steps.map((s) => s.name)).toEqual(["bucket", "put", "get", "list", "delete"]);
});

test("storage: changes re-verify the owner, need the name typed back, and refuse internal endpoints", async () => {
  const owner = await adminClient();
  const name = `Spare disk ${uid()}`;
  const input = { kind: "local", name, config: { path: `/tmp/bb-e2e-${uid()}` } };

  expect(await status(owner.post("/admin/storage/providers", input))).toMatchObject({ status: 400, code: "password_required" });
  expect((await status(owner.post("/admin/storage/providers", { ...input, password: "not-the-password" }))).status).toBe(403);
  const created = await owner.post<{ provider: Provider; test: { ok: boolean } }>("/admin/storage/providers", { ...input, password: PASSWORD });
  expect(created.test.ok).toBe(true);
  expect(created.provider.active).toBe(false);
  const id = created.provider.id;

  // Activation and removal need the provider's name typed back exactly.
  expect(
    await status(owner.post(`/admin/storage/providers/${id}/activate`, { confirm: name.toUpperCase(), password: PASSWORD })),
  ).toMatchObject({ status: 400, code: "confirmation_mismatch" });
  const active = await owner.get<{ providers: Provider[] }>("/admin/storage/providers");
  expect(active.providers.find((p) => p.active)!.id).not.toBe(id);

  // The active provider cannot be removed.
  const boot = active.providers.find((p) => p.id === BOOTSTRAP)!;
  if (boot.active) {
    const res = await call("DELETE", `/admin/storage/providers/${BOOTSTRAP}`, { confirm: boot.name, password: PASSWORD }, { token: owner.token }, [409]);
    expect((res.data as { code: string }).code).toBe("provider_active");
  }

  // Renaming re-verifies too, and keeps the settings.
  const renamed = await owner.patch<{ provider: Provider }>(`/admin/storage/providers/${id}`, { name: `${name} (old)`, password: PASSWORD });
  expect(renamed.provider.config.path).toBe(input.config.path);

  // An empty, inactive provider is removed.
  const wrong = await call("DELETE", `/admin/storage/providers/${id}`, { confirm: name, password: PASSWORD }, { token: owner.token }, [400]);
  expect((wrong.data as { code: string }).code).toBe("confirmation_mismatch");
  await call("DELETE", `/admin/storage/providers/${id}`, { confirm: `${name} (old)`, password: PASSWORD }, { token: owner.token }, [204]);
  expect((await status(owner.get(`/admin/storage/providers/${id}`))).status).toBe(404);

  // Internal addresses are refused before anything connects: loopback, the
  // cloud metadata service, and a private address not listed in
  // security.storage_allowed_cidrs.
  const secret = `e2e-secret-${uid()}`;
  for (const [kind, config] of [
    ["s3", { endpoint: "http://169.254.169.254", region: "us-east-1", bucket: "bbx", access_key_id: "AKIAE2E" }],
    ["minio", { endpoint: "127.0.0.1:9000", bucket: "bbx", access_key_id: "AKIAE2E" }],
    ["minio", { endpoint: "10.20.30.40:9000", bucket: "bbx", access_key_id: "AKIAE2E" }],
    ["gcs", { auth_mode: "none", endpoint: "http://localhost:4443", bucket: "bbx" }],
  ] as const) {
    const body = { kind, name: `Blocked ${uid()}`, config, secret: { secret_access_key: secret } };
    const tested = await status(owner.post("/admin/storage/providers/test", body));
    expect(tested.code, JSON.stringify(tested.body)).toBe("endpoint_blocked");
    expect(JSON.stringify(tested.body)).not.toContain(secret);
    expect((await status(owner.post("/admin/storage/providers", { ...body, password: PASSWORD }))).code).toBe("endpoint_blocked");
  }
  const after = JSON.stringify(await owner.get("/admin/storage/providers"));
  expect(after).not.toContain(secret);
  expect(after).not.toContain("Blocked");
});

interface StoredFile {
  id: string;
  email_id: string;
  filename: string;
  provider_id: string;
  size_bytes: number;
}

test("storage: the owner moves stored files to a second bucket from the Stored files page; downloads keep working", async ({ page, world }) => {
  test.setTimeout(120_000);
  const owner = await adminClient();
  const { email: ownerEmail } = adminCredentials();
  const tag = `mv${world.uid}`;
  const files = async (q: string) => (await owner.get<{ entries: StoredFile[] }>(`/admin/storage/files?${q}`)).entries;

  // Three text attachments and a picture, received over SMTP.
  const inbox = await world.newInbox(`move-${world.uid}`);
  const contents = [0, 1, 2].map((i) => `${tag} line ${i}\n`.repeat(40 * (i + 1)));
  for (const [i, content] of contents.entries()) {
    await sendMail({ to: inbox.address, subject: `Move ${tag} ${i}`, text: "Attached.", attachments: [{ filename: `${tag}-${i}.txt`, content, contentType: "text/plain" }] });
  }
  const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==", "base64");
  await sendMail({ to: inbox.address, subject: `Move ${tag} photo`, text: "A picture.", attachments: [{ filename: `${tag}-photo.png`, content: png, contentType: "image/png" }] });
  await expect.poll(async () => (await files(`q=${tag}`)).length, { timeout: 30_000 }).toBe(4);
  const before = await files(`q=${tag}`);
  const source = before[0].provider_id;
  expect(before.every((f) => f.provider_id === source)).toBe(true);

  // A second provider: another bucket on the bundled MinIO, tested on save.
  const name = `Archive ${world.uid}`;
  const created = await owner.post<{ provider: Provider; test: { ok: boolean } }>("/admin/storage/providers", {
    kind: "minio",
    name,
    config: { endpoint: ARCHIVE_ENDPOINT, bucket: ARCHIVE_BUCKET, use_ssl: false, access_key_id: ARCHIVE_ACCESS_KEY },
    secret: { secret_access_key: ARCHIVE_SECRET_KEY },
    password: PASSWORD,
  });
  expect(created.test.ok).toBe(true);
  const archive = created.provider.id;

  // Browse and filter on the Stored files page.
  await signIn(page.context(), ownerEmail);
  await page.goto("/settings?section=files");
  await page.getByRole("searchbox", { name: "File name" }).fill(tag);
  const rows = page.getByRole("checkbox", { name: new RegExp(`^Select ${tag}-`) });
  await expect(rows).toHaveCount(4);
  await page.getByRole("combobox", { name: "Type" }).click();
  await page.getByRole("option", { name: "Text", exact: true }).click();
  await expect(rows).toHaveCount(3);
  await expect(page.getByText(/^3 matching files · /)).toBeVisible();

  // Select the page and move it.
  await page.getByRole("checkbox", { name: "Select this page" }).click();
  await expect(page.getByText(/^3 files selected · /)).toBeVisible();
  await page.getByRole("button", { name: "Move…" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("radio", { name: new RegExp(name) }).check();
  await dialog.getByRole("radio", { name: "Delete the old copy once each file is moved" }).check();
  await dialog.getByLabel(/to confirm/).fill(name);
  await dialog.getByLabel("Your password").fill(PASSWORD);
  await dialog.getByRole("button", { name: "Move 3 files" }).click();
  await expect(dialog).toBeHidden();

  // It runs to the end; the history and the list show where the files are now.
  const history = page.getByRole("table").filter({ hasText: "Old copies" });
  await expect(history.getByRole("row").filter({ hasText: name }).getByText("Completed")).toBeVisible({ timeout: 60_000 });
  await expect(page.getByRole("row").filter({ hasText: `${tag}-0.txt` })).toContainText(name);

  const moved = await files(`q=${tag}&provider_id=${archive}`);
  expect(moved.map((f) => f.filename).sort()).toEqual([0, 1, 2].map((i) => `${tag}-${i}.txt`));
  expect((await files(`q=${tag}&type=image`))[0].provider_id).toBe(source);

  // Downloads still work, from the new bucket.
  for (const f of moved) {
    const i = Number(f.filename.match(/-(\d)\.txt$/)![1]);
    expect(await world.user.client.get<string>(`/emails/${f.email_id}/attachments/${f.id}/content`)).toBe(contents[i]);
    const link = await world.user.client.get<{ url: string }>(`/emails/${f.email_id}/attachments/${f.id}`);
    expect(link.url).toContain(`/${ARCHIVE_BUCKET}/`);
  }

  // Audited, and the owner was emailed when it started and when it finished.
  const audit = await owner.get<{ data: { action: string; resource_name: string }[] }>("/admin/audit?action=admin.storage_migration_started");
  expect(audit.data.some((e) => e.resource_name === name)).toBe(true);
  await waitForMail(ownerEmail, new RegExp(`Stored files move started: ${name}`));
  await waitForMail(ownerEmail, new RegExp(`Stored files move completed: ${name}`));

  // The source copies are only queued for deletion after a safety window, and
  // the archive now holds files, so it cannot be removed.
  const removal = await call("DELETE", `/admin/storage/providers/${archive}`, { confirm: name, password: PASSWORD }, { token: owner.token }, [409]);
  expect((removal.data as { code: string }).code).toBe("provider_in_use");
});

test("storage: the owner role moves to another system admin and back, with both emailed", async ({ page }) => {
  const owner = await adminClient();
  const { email: ownerEmail } = adminCredentials();
  const next = await newSystemAdmin(owner, "next-owner");
  const before = await owner.get<{ owner: { user_id: string } }>("/admin/storage/owner");

  expect(
    await status(owner.post("/admin/storage/owner/transfer", { user_id: next.id, confirm: "someone@else.test", password: PASSWORD })),
  ).toMatchObject({ status: 400, code: "confirmation_mismatch" });
  expect(
    (await status(owner.post("/admin/storage/owner/transfer", { user_id: next.id, confirm: next.email, password: "wrong" }))).status,
  ).toBe(403);
  const moved = await owner.post<{ owner: { email: string; assigned_via: string } }>("/admin/storage/owner/transfer", {
    user_id: next.id,
    confirm: next.email.toUpperCase(),
    password: PASSWORD,
  });
  expect(moved.owner).toMatchObject({ email: next.email, assigned_via: "transfer" });

  try {
    await waitForMail(next.email, /platform owner/i);
    await waitForMail(ownerEmail, /platform owner/i);
    // The previous owner is now an ordinary system admin.
    expect(
      await status(owner.post(`/admin/storage/providers/${BOOTSTRAP}/test`)),
    ).toMatchObject({ status: 403, code: "not_platform_owner" });
    // The owner cannot be demoted or deleted while they hold the role.
    expect(await status(owner.patch(`/admin/users/${next.id}`, { is_system_admin: false }))).toMatchObject({
      status: 409,
      code: "platform_owner",
    });

    // Settings shows the storage summary to every system admin.
    await signIn(page.context(), next.email);
    await page.goto("/settings?section=system");
    await expect(page.getByText("Only the platform owner can change storage providers.")).toBeVisible();
    await page.getByRole("button", { name: "Test Connection", exact: true }).click();
    await expect(page.getByText(/^Connected to the active (minio|local) storage$/)).toBeVisible();
  } finally {
    // Hand it back so the rest of the suite runs as before.
    await next.client.post("/admin/storage/owner/transfer", {
      user_id: before.owner.user_id,
      confirm: ownerEmail,
      password: PASSWORD,
    });
  }
  const finalOwner = await owner.get<{ you_are_owner: boolean }>("/admin/storage/owner");
  expect(finalOwner.you_are_owner).toBe(true);
});

/** The provider's card in Settings → Storage. */
function card(page: Page, name: string) {
  return page.getByTestId("storage-provider").filter({ has: page.getByRole("heading", { name, exact: true }) });
}

/** Fills the typed confirmation, when asked, and the password, then confirms. */
async function confirmIn(page: Page, action: string, phrase?: string) {
  const dialog = page.getByRole("dialog").last();
  if (phrase !== undefined) await dialog.getByLabel(/to confirm/).fill(phrase);
  await dialog.getByLabel("Your password").fill(PASSWORD);
  await dialog.getByRole("button", { name: action, exact: true }).click();
}

test("storage UI: the owner adds a second MinIO bucket, makes it active, and mail is stored and downloaded from it", async ({
  page,
  browser,
  world,
}) => {
  test.setTimeout(120_000);
  const owner = await adminClient();
  const { email: ownerEmail } = adminCredentials();
  const { providers } = await owner.get<{ providers: Provider[] }>("/admin/storage/providers");
  const boot = providers.find((p) => p.id === BOOTSTRAP)!;
  const name = `Second bucket ${world.uid}`;
  const bucket = `bb-e2e-${world.uid}`;

  await signIn(page.context(), ownerEmail);
  await page.goto("/settings?section=storage");
  await expect(page.getByRole("button", { name: "Transfer ownership" })).toBeVisible();
  await expect(card(page, boot.name).getByText("Active", { exact: true })).toBeVisible();

  // Add: the form tests the settings for real before it can save them.
  await page.getByRole("button", { name: "Add provider" }).click();
  const form = page.getByRole("dialog");
  // The options are cards around visually hidden radio buttons.
  await form.getByText("MinIO", { exact: true }).click();
  await expect(form.getByRole("radio", { name: /^MinIO/ })).toBeChecked();
  await form.getByLabel("Name", { exact: true }).fill(name);
  await form.getByLabel("Endpoint", { exact: true }).fill(STORAGE_ENDPOINT);
  await form.getByLabel("Bucket", { exact: true }).fill(bucket);
  await form.getByLabel("Access key ID", { exact: true }).fill(STORAGE_ACCESS_KEY);
  await form.getByLabel("Secret access key", { exact: true }).fill(STORAGE_SECRET_KEY);
  await form.getByRole("switch", { name: "Create the bucket if it is missing" }).click();
  const save = form.getByRole("button", { name: "Save provider" });
  await expect(save).toBeDisabled();
  await form.getByRole("button", { name: "Test connection" }).click();
  await expect(form.getByText("Connection test passed")).toBeVisible({ timeout: 20_000 });
  await expect(form.getByRole("list", { name: "Test steps" }).getByRole("listitem")).toHaveCount(5);
  await save.click();
  await confirmIn(page, "Confirm and save");
  await expect(page.getByRole("dialog")).toHaveCount(0);

  const added = card(page, name);
  await expect(added).toBeVisible();
  await expect(added.getByText("Secret set: secret access key")).toBeVisible();
  await expect(page.locator("body")).not.toContainText(STORAGE_SECRET_KEY);

  // Activate: explained, the name typed back, the password re-entered.
  await added.getByRole("button", { name: "Activate" }).click();
  const activate = page.getByRole("dialog");
  await expect(activate.getByText("New files go here.")).toBeVisible();
  await expect(activate.getByText(/Existing files stay where they are/)).toBeVisible();
  await expect(activate.getByRole("button", { name: "Activate", exact: true })).toBeDisabled();
  await confirmIn(page, "Activate", name);
  await expect(page.getByText(`${name} is now active`)).toBeVisible({ timeout: 20_000 });
  await expect(added.getByText("Active", { exact: true })).toBeVisible();
  const second = (await owner.get<{ providers: Provider[] }>("/admin/storage/providers")).providers.find((p) => p.name === name)!;

  try {
    // Mail through smtpd lands in the new bucket, and the API serves it back.
    const inbox = await world.newInbox(`second-${world.uid}`);
    const content = `stored in ${bucket}\n`;
    const subject = `Second bucket ${world.uid}`;
    await sendMail({ to: inbox.address, subject, text: "See the attachment.", attachments: [{ filename: "where.txt", content }] });
    await expect
      .poll(async () => {
        const usage = await owner.get<{ providers: { id: string; objects: number }[] }>("/admin/storage/usage");
        return usage.providers.find((u) => u.id === second.id)?.objects ?? 0;
      }, { timeout: 20_000 })
      .toBeGreaterThan(0);

    const reader = await browser.newContext();
    try {
      await signIn(reader, world.user.email);
      const mail = await reader.newPage();
      await mail.goto(`/inboxes/${inbox.id}`);
      await mail.getByRole("button", { name: new RegExp(subject) }).click();
      const download = mail.waitForEvent("download");
      await mail.getByRole("button", { name: "Download where.txt" }).click();
      expect(fs.readFileSync(await (await download).path(), "utf8")).toBe(content);
    } finally {
      await reader.close();
    }
  } finally {
    // The bundled storage takes new files again, through the UI.
    await card(page, boot.name).getByRole("button", { name: "Activate" }).click();
    await confirmIn(page, "Activate", boot.name);
    await expect(page.getByText(`${boot.name} is now active`)).toBeVisible({ timeout: 20_000 });
  }
  const after = await owner.get<{ providers: Provider[] }>("/admin/storage/providers");
  expect(after.providers.find((p) => p.active)!.id).toBe(BOOTSTRAP);

  // It holds a file now, so it cannot be removed; the dialog says why.
  await card(page, name).getByRole("button", { name: "Remove" }).click();
  const remove = page.getByRole("dialog");
  await expect(remove.getByText(/cannot be removed yet/)).toBeVisible();
  await expect(remove.getByRole("button", { name: "Remove provider" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(remove).toHaveCount(0);
});

test("storage UI: another system admin sees it all read-only, with the owner named", async ({ page }) => {
  const owner = await adminClient();
  const { email: ownerEmail } = adminCredentials();
  const other = await newSystemAdmin(owner, "storage-reader");

  await signIn(page.context(), other.email);
  await page.goto("/settings?section=storage");
  await expect(page.getByText(/Read-only\./)).toBeVisible();
  await expect(page.getByText(ownerEmail).first()).toBeVisible();
  await expect(card(page, (await owner.get<{ providers: Provider[] }>("/admin/storage/providers")).providers.find((p) => p.id === BOOTSTRAP)!.name)).toBeVisible();
  for (const action of ["Add provider", "Transfer ownership", "Activate", "Remove", "Edit", "Test"]) {
    await expect(page.getByRole("button", { name: action, exact: true })).toHaveCount(0);
  }

  // Users management marks the owner and says why they cannot be deleted.
  await owner.post(`/orgs/${await orgId()}/members/add`, { user_id: other.id, role: "member" });
  await page.goto("/settings?section=users");
  await page.getByRole("searchbox").or(page.getByPlaceholder(/search/i)).first().fill(ownerEmail);
  const row = page.getByRole("row").filter({ hasText: ownerEmail });
  // The search narrows the page on screen, newest accounts first: the owner,
  // the oldest account, is on the last page once the suite has made more
  // accounts than a page holds.
  const next = page.getByRole("button", { name: "Next", exact: true });
  await expect(async () => {
    if ((await row.count()) === 0 && (await next.isVisible()) && (await next.isEnabled())) await next.click();
    await expect(row).toHaveCount(1, { timeout: 1_000 });
  }).toPass();
  await expect(row.getByTitle("Platform owner", { exact: true })).toHaveText("Owner");
  await expect(row.getByRole("button", { name: /Delete user \(unavailable/ })).toBeDisabled();
});

test("storage UI: the owner hands the role to another system admin with the password, and the page turns read-only", async ({ page }) => {
  const owner = await adminClient();
  const { email: ownerEmail } = adminCredentials();
  const next = await newSystemAdmin(owner, "ui-next-owner");
  const before = await owner.get<{ owner: { user_id: string } }>("/admin/storage/owner");

  await signIn(page.context(), ownerEmail);
  await page.goto("/settings?section=storage");
  await page.getByRole("button", { name: "Transfer ownership" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("combobox", { name: "New owner" }).click();
  await page.getByRole("option", { name: new RegExp(next.email) }).click();
  try {
    // A wrong password is refused and announced; nothing moves.
    await dialog.getByLabel(/to confirm/).fill(next.email);
    await dialog.getByLabel("Your password").fill("not-the-password");
    await dialog.getByRole("button", { name: "Transfer ownership" }).click();
    await expect(dialog.getByRole("alert")).toContainText("That password is not correct.");
    expect((await owner.get<{ you_are_owner: boolean }>("/admin/storage/owner")).you_are_owner).toBe(true);

    await confirmIn(page, "Transfer ownership");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(page.getByText(/Read-only\./)).toBeVisible();
    await expect(page.getByRole("button", { name: "Add provider" })).toHaveCount(0);
    await expect(page.getByText(next.email).first()).toBeVisible();
  } finally {
    const now = await owner.get<{ owner: { user_id: string } }>("/admin/storage/owner");
    if (now.owner.user_id !== before.owner.user_id) {
      await next.client.post("/admin/storage/owner/transfer", { user_id: before.owner.user_id, confirm: ownerEmail, password: PASSWORD });
    }
  }
  expect((await owner.get<{ you_are_owner: boolean }>("/admin/storage/owner")).you_are_owner).toBe(true);
});
