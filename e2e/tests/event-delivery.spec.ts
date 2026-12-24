import AxeBuilder from "@axe-core/playwright";
import { test, expect, signIn } from "../fixtures/test";
import { adminCredentials } from "../fixtures/admin";
import { deadLetterEmailEvent } from "../fixtures/db";
import { sendMail } from "../fixtures/smtp";

// A received email's events go through smtpd's outbox; one whose effects kept
// failing is dead-lettered and shown to the platform owner, who retries or
// discards it from Settings → System → Event delivery.
test("event delivery: the platform owner retries and discards undelivered events", async ({ page, world }) => {
  const inbox = await world.newInbox(`outbox-${world.uid}`);
  const subjects = [`Outbox retry ${world.uid}`, `Outbox discard ${world.uid}`];
  const ids: string[] = [];
  for (const subject of subjects) {
    await sendMail({ to: inbox.address, subject, text: "hello" });
    await expect
      .poll(async () => {
        const list = await world.user.client.get<{ data: { id: string; subject: string }[] }>(`/inboxes/${inbox.id}/emails`);
        return list.data.find((e) => e.subject === subject)?.id ?? "";
      }, { message: `email "${subject}" stored` })
      .not.toBe("");
    const list = await world.user.client.get<{ data: { id: string; subject: string }[] }>(`/inboxes/${inbox.id}/emails`);
    ids.push(list.data.find((e) => e.subject === subject)!.id);
  }
  const retryEvent = await deadLetterEmailEvent(ids[0]);
  const discardEvent = await deadLetterEmailEvent(ids[1]);

  // The counts are in the health view too.
  const health = await world.admin.get<{ event_outbox: { dead: number } }>("/admin/health");
  expect(health.event_outbox.dead).toBeGreaterThanOrEqual(2);
  // Not for anyone but a system admin.
  await expect(world.user.client.get("/admin/outbox/dead")).rejects.toThrow(/403/);

  await signIn(page.context(), adminCredentials().email, adminCredentials().password);
  await page.goto("/settings?section=system");
  const section = page.getByRole("region", { name: "Event delivery" });
  await expect(section.getByRole("status")).toContainText(/could not be delivered/);
  const list = section.getByRole("list", { name: "Undelivered events" });
  const retryRow = list.getByRole("listitem").filter({ hasText: retryEvent });
  const discardRow = list.getByRole("listitem").filter({ hasText: discardEvent });
  await expect(retryRow).toContainText("Live update");
  await expect(retryRow).toContainText("connection refused");

  // Accessible, and usable on a phone: nothing wider than the screen.
  const axe = await new AxeBuilder({ page })
    .include('[role="region"][aria-label="Event delivery"]')
    .withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"])
    .analyze();
  expect(
    axe.violations
      .filter((v) => v.impact === "serious" || v.impact === "critical")
      .map((v) => `${v.id}: ${v.nodes.map((n) => n.target.join(" ")).join(", ")}`),
  ).toEqual([]);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(retryRow.getByRole("button", { name: /^Retry / })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.setViewportSize({ width: 1440, height: 900 });

  // Retry: smtpd's worker publishes the live update and the row completes.
  await retryRow.getByRole("button", { name: /^Retry / }).click();
  await expect(page.getByText("Event queued for delivery")).toBeVisible();
  await expect(retryRow).toHaveCount(0);
  await expect
    .poll(async () => (await world.admin.get<{ data: { id: string }[] }>("/admin/outbox/dead?per_page=100")).data.some((d) => d.id === retryEvent))
    .toBe(false);

  // Discard asks first, then removes the event.
  await discardRow.getByRole("button", { name: /^Discard / }).click();
  const confirm = page.getByRole("alertdialog", { name: "Discard this event?" });
  await expect(confirm).toContainText("live update");
  await confirm.getByRole("button", { name: "Confirm" }).click();
  await expect(page.getByText("Event discarded")).toBeVisible();
  await expect(discardRow).toHaveCount(0);

  // Both actions are on the platform audit log.
  const audit = await world.admin.get<{ data: { action: string; resource_id: string }[] }>("/admin/audit?per_page=100");
  expect(audit.data.some((a) => a.action === "admin.outbox_event_retried" && a.resource_id === retryEvent)).toBe(true);
  expect(audit.data.some((a) => a.action === "admin.outbox_event_discarded" && a.resource_id === discardEvent)).toBe(true);
});
