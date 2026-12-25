// The suite's test object. Every test gets its own world, built through the
// real API by the platform owner the setup project created: fresh users, a
// team they lead, and a verified domain assigned to that team. BurnerByte runs
// one organization per install, so the team (and its domain) is the unit of
// isolation: tests never share users, teams, domains or inboxes, and assert
// only on names they created. A test that needs the organization switcher
// asks for a second organization of its own (World.secondOrg); nobody else
// is a member of it, so no other test sees it.

import { randomBytes } from "node:crypto";
import { test as base, expect, type Page, type BrowserContext } from "@playwright/test";
import { adminClient, orgId as getOrgId } from "./admin";
import { Client, login, register, type User } from "./api";
import { insertOrganization, markDomainVerified } from "./db";
import { API_URL, PASSWORD, WEB_URL } from "./env";

export { expect };

export interface Person extends User {
  client: Client;
}

export interface Inbox {
  id: string;
  address: string;
  alias: string;
}

export interface World {
  /** Short random suffix that makes this test's names unique. */
  uid: string;
  orgId: string;
  /** The platform owner (system admin, org owner). */
  admin: Client;
  /** The test's main user: lead of `team`, with `orgRole` in the org. */
  user: Person;
  team: { id: string; name: string };
  domain: { id: string; name: string; assignmentId: string };
  /** Registers another account and adds it to the org (not to the team). */
  newPerson(label: string, orgRole?: string): Promise<Person>;
  /** Adds a domain to the org, verified, optionally assigned to the team. */
  newDomain(label: string, opts?: { assign?: boolean }): Promise<{ id: string; name: string }>;
  /** Creates an inbox as `user` on the team's domain. */
  newInbox(alias: string, ttl?: string): Promise<Inbox>;
  /**
   * Makes `user` a member of a second organization of this test's own, with
   * `role` there, so the organization switcher offers both. Its name sorts
   * after the setup's organization, which stays the one the app opens first.
   * `teams` are created in it through the API.
   */
  secondOrg(opts?: { role?: string; teams?: string[] }): Promise<SecondOrg>;
}

export interface SecondOrg {
  id: string;
  name: string;
  teams: { id: string; name: string }[];
}

type Options = { orgRole: string };

export function uid(): string {
  return randomBytes(4).toString("hex");
}

/** Signs a browser context in as `email` without the login form: the API
 *  sets its refresh cookie on the context, and the app's session hint tells
 *  it to use the cookie on first load. */
export async function signIn(context: BrowserContext, email: string, password = PASSWORD): Promise<void> {
  const res = await context.request.post(`${API_URL}/auth/login`, {
    data: { email, password, use_cookie: true },
    headers: { Origin: WEB_URL },
  });
  expect(res.status(), await res.text()).toBe(200);
  await context.addInitScript(() => {
    if (!sessionStorage.getItem("e2e-hint-set")) {
      localStorage.setItem("bb_has_session", "1");
      sessionStorage.setItem("e2e-hint-set", "1");
    }
  });
}

export const test = base.extend<Options & { world: World; signedIn: Page }>({
  orgRole: ["member", { option: true }],

  world: async ({ orgRole }, use) => {
    const id = uid();
    const admin = await adminClient();
    const orgId = await getOrgId();
    const O = `/orgs/${orgId}`;

    const newPerson = async (label: string, role = "member"): Promise<Person> => {
      const email = `${label}-${id}-${uid()}@people.e2e.test`;
      const u = await register(email, `${label[0].toUpperCase()}${label.slice(1)} ${id}`);
      await admin.post(`${O}/members/add`, { user_id: u.id, role });
      return { ...u, client: await login(email) };
    };

    const newDomain = async (label: string, opts: { assign?: boolean } = {}) => {
      const name = `${label}-${id}.e2e.test`;
      const d = await admin.post<{ id: string }>(`${O}/domains`, { domain_name: name });
      await markDomainVerified(d.id);
      if (opts.assign) {
        await admin.post(`${O}/teams/${team.id}/domains`, { domain_id: d.id, access_level: "full" });
      }
      return { id: d.id, name };
    };

    const user = await newPerson("user", orgRole);
    const domainName = `mail-${id}.e2e.test`;
    const d = await admin.post<{ id: string }>(`${O}/domains`, { domain_name: domainName });
    await markDomainVerified(d.id);
    const teamName = `Team ${id}`;
    const created = await admin.post<{ team?: { id: string }; id?: string }>(`${O}/teams`, {
      name: teamName,
      domains: [{ domain_id: d.id, access_level: "full" }],
      members: [{ user_id: user.id, role: "lead" }],
    });
    const team = { id: (created.team?.id ?? created.id)!, name: teamName };
    // The creator is made a lead; step out so the user leads the team alone.
    await admin.post(`${O}/teams/${team.id}/leave`);
    const mine = await user.client.get<{ data: { id: string; domain_id: string; team_id: string }[] }>("/my/domains");
    const assignment = mine.data.find((a) => a.domain_id === d.id && a.team_id === team.id);
    if (!assignment) throw new Error(`no assignment of ${domainName} to ${teamName} in /my/domains`);

    const newInbox = async (alias: string, ttl = "1h"): Promise<Inbox> => {
      const ib = await user.client.post<{ id: string; full_address?: string; address?: string }>("/inboxes", {
        domain_assignment_id: assignment.id,
        alias,
        ttl,
      });
      return { id: ib.id, alias, address: ib.full_address ?? ib.address ?? `${alias}@${domainName}` };
    };

    const secondOrg = async ({ role = "admin", teams = [] }: { role?: string; teams?: string[] } = {}): Promise<SecondOrg> => {
      // "Second", after the setup's "E2E Org": the app opens the first by name.
      const name = `Second Org ${id}`;
      const orgId2 = await insertOrganization(name, `second-org-${id}`);
      const O2 = `/orgs/${orgId2}`;
      await admin.post(`${O2}/members/add`, { user_id: user.id, role });
      const made: { id: string; name: string }[] = [];
      for (const t of teams) {
        const created = await admin.post<{ team?: { id: string }; id?: string }>(`${O2}/teams`, {
          name: t,
          members: [{ user_id: user.id, role: "lead" }],
        });
        const teamId = (created.team?.id ?? created.id)!;
        // As in the main organization, the creator is made a lead; step out.
        await admin.post(`${O2}/teams/${teamId}/leave`);
        made.push({ id: teamId, name: t });
      }
      const mine = await user.client.get<{ data: { id: string }[] }>("/orgs");
      if (!mine.data.some((o) => o.id === orgId2)) throw new Error(`${user.email} is not listed as a member of ${name}`);
      return { id: orgId2, name, teams: made };
    };

    await use({
      uid: id,
      orgId,
      admin,
      user,
      team,
      domain: { id: d.id, name: domainName, assignmentId: assignment.id },
      newPerson,
      newDomain,
      newInbox,
      secondOrg,
    });
  },

  /** A page signed in as the world's user. */
  signedIn: async ({ page, world }, use) => {
    await signIn(page.context(), world.user.email);
    await use(page);
  },
});
