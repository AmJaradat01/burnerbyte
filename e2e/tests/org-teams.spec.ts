import { test, expect, uid } from "../fixtures/test";
import { ApiError, call } from "../fixtures/api";
import { PASSWORD, WEB_URL } from "../fixtures/env";
import { linkIn, waitForMail } from "../fixtures/mailpit";

// Org admins manage teams and members.
test.use({ orgRole: "admin" });

test.describe("organization and teams", () => {
  test("create a team, invite someone who accepts in another browser, change their role", async ({
    signedIn: page,
    world,
    browser,
  }) => {
    const teamName = `Squad ${world.uid}`;

    // Create the team.
    await page.goto("/teams");
    await page.getByRole("button", { name: "Create Team" }).click();
    const dialog = page.getByRole("dialog", { name: "Create a team" });
    await dialog.getByLabel("Team name").fill(teamName);
    await dialog.getByLabel(/Description/).fill("End-to-end squad");
    await dialog.getByRole("button", { name: /^Create Team/ }).click();
    await expect(dialog).toBeHidden();
    await page.getByLabel("Search teams by name").fill(teamName);
    await page.getByRole("button", { name: teamName }).click();
    await expect(page.getByRole("heading", { name: teamName, level: 1 })).toBeVisible();
    await expect(page.getByText("Your role: lead")).toBeVisible();
    const teams = await world.user.client.get<{ data: { id: string; name: string }[] }>(
      `/orgs/${world.orgId}/teams?search=${encodeURIComponent(teamName)}`,
    );
    const team = teams.data.find((t) => t.name === teamName)!;
    expect(team).toBeDefined();

    // Invite a newcomer into the org and this team: the same request the
    // settings page's invite dialog sends. The invitation arrives by mail.
    const invitee = `invitee-${uid()}@people.e2e.test`;
    await world.user.client.post(`/orgs/${world.orgId}/invites`, {
      email: invitee,
      org_role: "member",
      team_assignments: [{ team_id: team.id, team_role: "member" }],
    });
    const mail = await waitForMail(invitee, /invite/i);
    const link = linkIn(mail, `${WEB_URL}/invite?token=`);

    // The invitee, in a browser of their own, creates an account from the link.
    const theirs = await browser.newContext();
    const them = await theirs.newPage();
    await them.goto(link);
    const orgName = (await world.admin.get<{ name: string }>(`/orgs/${world.orgId}`)).name;
    await expect(them.getByText(`Join ${orgName}`)).toBeVisible();
    await expect(them.getByText(`${teamName} · member`)).toBeVisible();
    await expect(them.getByLabel("Email")).toHaveValue(invitee);
    await them.getByLabel("Display name").fill("Invited Person");
    await them.getByLabel("Password").fill(PASSWORD);
    await them.getByRole("button", { name: "Create account & join" }).click();
    await expect(them.getByText(`Welcome to ${orgName}!`)).toBeVisible();
    await theirs.close();

    // Back in the admin's browser (through the team's deep link) the newcomer
    // is on the team; promote them.
    await page.goto(`/teams?team=${team.id}`);
    const members = page.getByRole("tabpanel");
    const role = members.getByRole("combobox", { name: "Role of Invited Person" });
    await expect(role).toHaveText(/member/i);
    await role.click();
    await page.getByRole("option", { name: /^Lead$/ }).click();
    await expect(page.getByText(/role updated|updated/i).first()).toBeVisible();
    await expect(role).toHaveText(/lead/i);

    const list = await world.user.client.get<{ data: { email: string; role: string }[] }>(
      `/orgs/${world.orgId}/teams/${team.id}/members`,
    );
    expect(list.data.find((m) => m.email === invitee)?.role).toBe("lead");
  });

  test("deactivating the last lead of a team is refused with the reason", async ({ signedIn: page, world }) => {
    // A colleague who is the only lead of a team of their own.
    const lead = await world.newPerson("lead");
    const soloTeam = `Solo ${world.uid}`;
    await world.user.client.post(`/orgs/${world.orgId}/teams`, {
      name: soloTeam,
      members: [{ user_id: lead.id, role: "lead" }],
    });
    // The creator is added as a lead too; leave so the colleague is the only one.
    const teams = await world.user.client.get<{ data: { id: string; name: string }[] }>(
      `/orgs/${world.orgId}/teams?search=${encodeURIComponent(soloTeam)}`,
    );
    const solo = teams.data.find((t) => t.name === soloTeam)!;
    await world.user.client.post(`/orgs/${world.orgId}/teams/${solo.id}/leave`);

    // The API answers 409 Conflict and names the team.
    const err = await call("POST", `/orgs/${world.orgId}/members/${lead.id}/deactivate`, {}, {
      token: world.user.client.token,
    }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(409);
    const message = ((err as ApiError).body as { error: string }).error;
    expect(message).toContain(`cannot deactivate the last lead of ${soloTeam}`);

    // The settings page shows the same reason. Only the stable parts of the
    // users section are relied on: the section's URL, a search box, the
    // person's address and a "Deactivate user" button beside it.
    await page.goto("/settings?section=users");
    const search = page.getByRole("searchbox").or(page.getByRole("textbox", { name: /search/i })).first();
    await search.fill(lead.email);
    const entry = page
      .getByText(lead.email, { exact: true })
      .locator("xpath=ancestor::*[.//button[@aria-label='Deactivate user']][1]");
    await entry.getByRole("button", { name: "Deactivate user" }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: /deactivate|confirm/i }).click();
    await expect(page.getByText(message).first()).toBeVisible();

    // And the colleague is still an active member.
    const me = await lead.client.get<{ data: { id: string }[] }>("/orgs");
    expect(me.data.map((o) => o.id)).toContain(world.orgId);
  });
});
