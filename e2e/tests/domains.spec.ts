import { test, expect } from "../fixtures/test";
import { markDomainVerified } from "../fixtures/db";

// Adding domains is an org admin's job.
test.use({ orgRole: "admin" });

test("add a domain, verify it, assign it to a team and create an inbox on it", async ({ signedIn: page, world }) => {
  const name = `added-${world.uid}.e2e.test`;

  await page.goto("/domains");
  await page.getByRole("button", { name: "Add Domain" }).click();
  const dialog = page.getByRole("dialog", { name: "Add a domain" });
  await dialog.getByLabel("Domain name").fill(`https://www.${name}/`);
  await expect(dialog.getByText(`Will be added as: ${name}`)).toBeVisible();
  await dialog.getByRole("button", { name: "Add Domain" }).click();
  await expect(page.getByText("Domain added. Configure DNS records to verify.")).toBeVisible();

  // New and unverified: it shows the records to publish.
  await page.getByLabel("Search domains by name").fill(name);
  const row = page.getByRole("row", { name: new RegExp(name.replace(/\./g, "\\.")) });
  await expect(row).toContainText("Pending");
  const list = await world.user.client.get<{ data: { id: string; domain_name: string }[] }>(
    `/orgs/${world.orgId}/domains?search=${name}`,
  );
  const domain = list.data.find((d) => d.domain_name === name)!;
  await row.getByRole("link", { name }).click();
  await expect(page).toHaveURL(new RegExp(`/domains/${domain.id}$`));
  await expect(page.getByRole("heading", { name, level: 1 })).toBeVisible();
  await expect(page.getByText(`burnerbyte-verify=`).first()).toBeVisible();

  // DNS stands in: the test fixture records what a successful lookup would
  // (*.e2e.test cannot be published in real DNS).
  await markDomainVerified(domain.id);
  await page.reload();
  await expect(page.getByText("Verified", { exact: true }).first()).toBeVisible();

  // Assign it to the team from the domain list's bulk bar.
  await page.goto("/domains");
  await page.getByLabel("Search domains by name").fill(name);
  // Selection starts over when the filter changes: wait for the search to
  // apply (header row plus this domain) before selecting.
  await expect(page.getByRole("table").getByRole("row")).toHaveCount(2);
  await page.getByRole("checkbox", { name: `Select ${name}` }).click();
  await page.getByRole("button", { name: "Assign to team" }).click();
  const assign = page.getByRole("dialog");
  await assign.getByRole("combobox", { name: "Team" }).click();
  await page.getByRole("option", { name: world.team.name }).click();
  await assign.getByRole("button", { name: /^Assign 1 domain/ }).click();
  await expect(page.getByText(new RegExp(`assigned to ${world.team.name}`)).first()).toBeVisible();

  // The domain page lists the team, which can now create inboxes on it.
  await page.goto(`/domains/${domain.id}`);
  await expect(page.getByRole("link", { name: new RegExp(world.team.name) })).toBeVisible();
  const mine = await world.user.client.get<{ data: { id: string; domain_id: string }[] }>("/my/domains");
  const assignment = mine.data.find((a) => a.domain_id === domain.id);
  expect(assignment).toBeDefined();
  const inbox = await world.user.client.post<{ full_address: string }>("/inboxes", {
    domain_assignment_id: assignment!.id,
    alias: "first",
    ttl: "1h",
  });
  expect(inbox.full_address).toBe(`first@${name}`);
});
