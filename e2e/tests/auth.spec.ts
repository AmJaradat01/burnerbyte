import { test, expect, signIn, uid } from "../fixtures/test";
import { call, login } from "../fixtures/api";
import { adminClient, orgId } from "../fixtures/admin";
import { PASSWORD, WEB_URL } from "../fixtures/env";
import { linkIn, waitForMail } from "../fixtures/mailpit";

test.describe("authentication", () => {
  test("register, verify the address from the mail, sign out and sign back in", async ({ page }) => {
    const email = `signup-${uid()}@people.e2e.test`;

    await page.goto("/register");
    await page.getByLabel("Display name").fill("New Person");
    await page.getByLabel("Email").fill(email);
    await page.getByLabel("Password", { exact: true }).fill(PASSWORD);
    await page.getByLabel("Confirm password").fill(PASSWORD);
    await page.getByLabel("Confirm password").blur();
    await expect(page.getByText("Passwords match")).toBeVisible();
    const create = page.getByRole("button", { name: "Create account" });
    await expect(create).toBeDisabled(); // terms not accepted yet
    await page.getByRole("checkbox").check();
    await create.click();

    // Open registration signs the new account in at once. It belongs to no
    // organization yet, so onboarding waits for an invitation.
    await expect(page).toHaveURL(/\/onboarding/);
    await expect(page.getByText("Waiting for an invitation")).toBeVisible();

    // The verification mail went out through the configured relay.
    const mail = await waitForMail(email, /verif/i);
    const link = linkIn(mail, `${WEB_URL}/verify-email?token=`);
    const verifier = await page.context().newPage();
    await verifier.goto(link);
    await expect(verifier.getByText("Email verified")).toBeVisible();
    // A link works once.
    await verifier.goto(link);
    await expect(verifier.getByText("Verification failed")).toBeVisible();
    await verifier.close();

    // An admin adds the account to the organization; onboarding picks it up.
    const admin = await adminClient();
    const me = await call<{ id: string; email_verified: boolean }>("GET", "/auth/me", undefined, {
      token: (await login(email)).token,
    });
    expect(me.data.email_verified).toBe(true);
    await admin.post(`/orgs/${await orgId()}/members/add`, { user_id: me.data.id, role: "member" });
    await page.getByRole("button", { name: "Check again" }).click();
    await expect(page).not.toHaveURL(/\/onboarding/);

    // Sign out from the app shell.
    await page.goto("/profile");
    await page.getByRole("button", { name: "Sign out" }).click();
    await expect(page).toHaveURL(/\/login/);
    await page.goto("/profile");
    await expect(page).toHaveURL(/\/login\?redirect=%2Fprofile/);

    // And back in through the form, landing where the guard was heading.
    await page.getByLabel("Email").fill(email);
    await page.getByLabel("Password", { exact: true }).fill(PASSWORD);
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(page).toHaveURL(/\/profile$/);
    await expect(page.getByText(email).first()).toBeVisible();
  });

  test("repeated wrong passwords lock the address and say so", async ({ page, world }) => {
    await page.goto("/login");
    await page.getByLabel("Email").fill(world.user.email);
    const password = page.getByLabel("Password", { exact: true });
    const submit = page.getByRole("button", { name: "Sign in" });

    // The default policy locks after five failures from one address.
    for (let i = 1; i <= 5; i++) {
      await password.fill(`Wrong-Passw0rd-${i}!`);
      const answered = page.waitForResponse((r) => r.url().endsWith("/auth/login") && r.request().method() === "POST");
      await submit.click();
      expect((await answered).status()).toBe(401);
      await expect(submit).toBeEnabled();
    }
    // Even the right password is refused while the lock lasts, with a reason.
    await password.fill(PASSWORD);
    const locked = page.waitForResponse((r) => r.url().endsWith("/auth/login") && r.request().method() === "POST");
    await submit.click();
    expect((await locked).status()).toBe(423);
    await expect(page.getByText(/too many failed|locked/i).first()).toBeVisible();
    await expect(page).toHaveURL(/\/login/);

    // The lock is per client address and account, not a global outage: the
    // API still answers other accounts.
    const other = await world.newPerson("bystander");
    const { status } = await call("POST", "/auth/login", { email: other.email, password: PASSWORD });
    expect(status).toBe(200);
  });

  test("a session revoked from another device must sign in again", async ({ browser, world }) => {
    // Device A: signed in, reading inboxes.
    const deviceA = await browser.newContext();
    await signIn(deviceA, world.user.email);
    const a = await deviceA.newPage();
    await a.goto("/inboxes");
    await expect(a.getByRole("heading", { name: "Inboxes", level: 1 })).toBeVisible();

    // Device B: the same person signs in and revokes every other session.
    const deviceB = await browser.newContext();
    await signIn(deviceB, world.user.email);
    const b = await deviceB.newPage();
    await b.goto("/profile/sessions");
    const table = b.getByRole("table", { name: "Active sessions" });
    await expect(table.getByText("Current")).toBeVisible();
    const revoke = table.getByRole("button", { name: /^Revoke session from/ });
    await expect(revoke.first()).toBeVisible();
    while ((await revoke.count()) > 0) {
      const before = await revoke.count();
      await revoke.first().click();
      const confirm = b.getByRole("alertdialog");
      if (await confirm.isVisible()) await confirm.getByRole("button", { name: /revoke/i }).click();
      await expect(revoke).toHaveCount(before - 1);
    }
    await expect(table.getByRole("row")).toHaveCount(2); // header + this device

    // Device A is told at once over its live connection, without a reload
    // or a click, and is sent to sign in, keeping the page it was on.
    await expect(a).toHaveURL(/\/login\?redirect=%2Finboxes/);
    await a.getByLabel("Email").fill(world.user.email);
    await a.getByLabel("Password", { exact: true }).fill(PASSWORD);
    await a.getByRole("button", { name: "Sign in" }).click();
    await expect(a).toHaveURL(/\/inboxes$/);
    await expect(a.getByRole("heading", { name: "Inboxes", level: 1 })).toBeVisible();

    // Device B was never affected.
    await b.reload();
    await expect(b.getByRole("heading", { name: "Active Sessions" })).toBeVisible();

    await deviceA.close();
    await deviceB.close();
  });
});
