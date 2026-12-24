import { test, expect } from "../fixtures/test";
import { API_URL } from "../fixtures/env";
import { sendMail } from "../fixtures/smtp";
import { signedWith, startReceiver, v1Signatures, webhookReceiverConfigured } from "../fixtures/webhook-receiver";

test("API keys: create one, call the API with it, revoke it", async ({ signedIn: page, world }) => {
  const inbox = await world.newInbox(`keyed-${world.uid}`);
  const name = `CI key ${world.uid}`;

  await page.goto("/api-keys");
  await page.getByRole("button", { name: "Create API Key" }).click();
  const dialog = page.getByRole("dialog", { name: "Create an API key" });
  await dialog.getByLabel("Name").fill(name);
  await dialog.getByRole("button", { name: "All", exact: true }).first().click();
  await dialog.getByRole("button", { name: "Create API Key" }).click();

  const created = page.getByRole("dialog", { name: "API Key Created" });
  const secret = created.getByRole("button", { name: /^bb_/ });
  await expect(secret).toBeVisible();
  const key = (await secret.textContent())!.trim();
  expect(key).toMatch(/^bb_\S+$/);
  await created.getByRole("button", { name: "Done" }).click();
  await expect(page.getByRole("button", { name: `View API key ${name}` })).toBeVisible();

  // The key reads its team's inboxes, and nothing outside its team.
  const teamInboxes = `${API_URL}/orgs/${world.orgId}/teams/${world.team.id}/inboxes`;
  const asKey = { headers: { Authorization: `Bearer ${key}` } };
  const ok = await page.request.get(teamInboxes, asKey);
  expect(ok.status(), await ok.text()).toBe(200);
  expect(await ok.text()).toContain(inbox.address);
  const elsewhere = await page.request.get(`${API_URL}/orgs/${world.orgId}/members`, asKey);
  expect(elsewhere.status()).toBe(403);

  // Revoked, it is refused at once.
  await page.getByRole("button", { name: `Revoke API key "${name}"` }).click();
  await page.getByRole("alertdialog", { name: "Revoke API key?" }).getByRole("button", { name: "Confirm" }).click();
  await expect.poll(async () => (await page.request.get(teamInboxes, asKey)).status()).toBe(401);
});

test("webhooks: signed delivery for real mail, then both signatures during a rotation overlap", async ({
  signedIn: page,
  world,
}) => {
  test.skip(!webhookReceiverConfigured(), "the webhook receiver needs E2E_WEBHOOK_HOST and its TLS files (scripts/e2e.sh sets them)");
  const receiver = await startReceiver(`/hooks/${world.uid}`);
  try {
    const inbox = await world.newInbox(`hooked-${world.uid}`);

    await page.goto("/webhooks");
    await page.getByRole("button", { name: "Add Webhook" }).click();
    const dialog = page.getByRole("dialog", { name: "Create a webhook" });
    await dialog.getByLabel("Endpoint URL").fill(receiver.url);
    await expect(dialog.getByRole("switch", { name: "Subscribe to Email Received" })).toBeChecked();
    await dialog.getByRole("button", { name: "Create Webhook" }).click();
    const created = page.getByRole("dialog", { name: "Webhook Created" });
    const secretButton = created.getByRole("button", { name: /^[0-9a-f]{64}$/ });
    const secret = (await secretButton.textContent())!.trim();
    await created.getByRole("button", { name: "Done" }).click();
    await expect(page.getByText(receiver.url).first()).toBeVisible();

    // Real mail over SMTP produces a signed email.received delivery.
    const first = `Hook one ${world.uid}`;
    await sendMail({ to: inbox.address, subject: first, text: "hello" });
    const d1 = await receiver.waitFor((d) => d.json.data.subject === first, first);
    expect(d1.headers["x-burnerbyte-event"]).toBe("email.received");
    expect(d1.json.event).toBe("email.received");
    expect(d1.json.data.inbox_id).toBe(inbox.id);
    // The event id: in the body and a header, and the delivery id is built
    // from it, so a redelivered event is recognisable.
    expect(d1.json.id).toMatch(/^[0-9a-f-]{36}$/);
    expect(d1.headers["x-burnerbyte-event-id"]).toBe(d1.json.id);
    expect(d1.headers["x-burnerbyte-delivery-id"].startsWith(`${d1.json.id}:`)).toBe(true);
    expect(Math.abs(Date.now() / 1000 - Number(d1.headers["x-burnerbyte-timestamp"]))).toBeLessThan(300);
    expect(v1Signatures(d1)).toHaveLength(1);
    expect(signedWith(d1, secret)).toBe(true);
    expect(signedWith(d1, "0".repeat(64))).toBe(false);

    // Rotate with the default one-day overlap: deliveries carry a v1= entry
    // for each secret, new first.
    await page.getByRole("button", { name: "Rotate signing secret" }).first().click();
    const rotate = page.getByRole("dialog", { name: "Rotate signing secret" });
    await expect(rotate.getByRole("button", { name: "1 day" })).toHaveAttribute("aria-pressed", "true");
    await rotate.getByRole("button", { name: "Continue" }).click();
    await rotate.getByRole("button", { name: "Rotate secret" }).click();
    const rotated = page.getByRole("dialog", { name: "New signing secret" });
    const newSecret = (await rotated.getByRole("button", { name: /^[0-9a-f]{64}$/ }).textContent())!.trim();
    expect(newSecret).not.toBe(secret);
    await expect(rotated.getByText(/deliveries carry a v1= signature for each secret/)).toBeVisible();
    await rotated.getByRole("button", { name: "Done" }).click();

    const second = `Hook two ${world.uid}`;
    await sendMail({ to: inbox.address, subject: second, text: "again" });
    const d2 = await receiver.waitFor((d) => d.json.data.subject === second, second);
    const sigs = v1Signatures(d2);
    expect(sigs).toHaveLength(2);
    expect(signedWith(d2, newSecret)).toBe(true);
    expect(signedWith(d2, secret)).toBe(true);
    expect(d2.headers["x-burnerbyte-signature-v1"].startsWith(`v1=${sigs[0]}`)).toBe(true);
    // The first entry is the new secret's.
    expect(signedWith({ ...d2, headers: { ...d2.headers, "x-burnerbyte-signature-v1": `v1=${sigs[0]}` } }, newSecret)).toBe(true);
  } finally {
    await receiver.close();
  }
});
