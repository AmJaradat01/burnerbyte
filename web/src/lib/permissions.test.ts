import { describe, it, expect } from "vitest";
import {
  canAnyTeam,
  canOrg,
  canTeam,
  dashboardRedirect,
  orgFallbackHref,
  pickTeam,
  resolveTeamPermissions,
  teamsWith,
  visibleManageHrefs,
  type PermissionContext,
} from "./permissions";

const teamRoles = [
  { value: "lead", permissions: ["team.view", "team.webhooks.view", "team.webhooks.manage", "team.apikeys.view", "team.apikeys.manage", "team.members.manage"] },
  { value: "member", permissions: ["team.view", "team.webhooks.view"] },
];

const memberships = [
  { team_id: "t-lead", team_name: "Lead", team_slug: "lead", role: "lead", is_archived: false },
  { team_id: "t-member", team_name: "Member", team_slug: "member", role: "member", is_archived: false },
  { team_id: "t-custom", team_name: "Custom", team_slug: "custom", role: "gone-role", is_archived: false },
];

function ctx(over: Partial<PermissionContext> = {}): PermissionContext {
  return {
    isSystemAdmin: false,
    orgPermissions: ["org.view"],
    teamPermissions: resolveTeamPermissions(memberships, teamRoles),
    ...over,
  };
}

describe("resolveTeamPermissions", () => {
  it("maps each team to the permissions of the role held there", () => {
    const tp = resolveTeamPermissions(memberships, teamRoles);
    expect(tp["t-lead"]).toContain("team.apikeys.manage");
    expect(tp["t-member"]).toEqual(["team.view", "team.webhooks.view"]);
  });

  it("grants nothing for a role missing from the catalogue", () => {
    expect(resolveTeamPermissions(memberships, teamRoles)["t-custom"]).toEqual([]);
  });

  it("returns copies, so callers cannot mutate the catalogue", () => {
    const tp = resolveTeamPermissions(memberships, teamRoles);
    tp["t-lead"].push("x");
    expect(teamRoles[0].permissions).not.toContain("x");
  });
});

describe("canTeam mirrors RequireTeamPermission", () => {
  it("grants by the team role in that team only", () => {
    const c = ctx();
    expect(canTeam(c, "t-lead", "team.webhooks.manage")).toBe(true);
    expect(canTeam(c, "t-member", "team.webhooks.manage")).toBe(false);
    expect(canTeam(c, "t-member", "team.webhooks.view")).toBe(true);
    expect(canTeam(c, "t-other", "team.webhooks.view")).toBe(false);
  });

  it("uses the org fallback only for team keys the org role explicitly holds", () => {
    const admin = ctx({ orgPermissions: ["org.settings.manage", "team.apikeys.manage"], teamPermissions: {} });
    expect(canTeam(admin, "t-any", "team.apikeys.manage")).toBe(true);
    // Org-level power without the explicit team key grants nothing.
    expect(canTeam(admin, "t-any", "team.webhooks.manage")).toBe(false);
  });

  it("never lets an org role borrow a same-named team role", () => {
    // Org role "lead" with no team keys: no team access anywhere.
    const c = ctx({ orgPermissions: ["org.view"], teamPermissions: {} });
    expect(canTeam(c, "t-lead", "team.webhooks.view")).toBe(false);
  });

  it("lets a system admin through everywhere", () => {
    const c = ctx({ isSystemAdmin: true, orgPermissions: [], teamPermissions: {} });
    expect(canTeam(c, "t-any", "team.apikeys.manage")).toBe(true);
    expect(canOrg(c, "org.delete")).toBe(true);
  });

  it("denies when no team is selected", () => {
    expect(canTeam(ctx({ orgPermissions: ["team.view"] }), null, "team.view")).toBe(false);
  });
});

describe("canAnyTeam and teamsWith", () => {
  it("finds a grant in any team or the org fallback", () => {
    expect(canAnyTeam(ctx(), "team.apikeys.view")).toBe(true);
    expect(canAnyTeam(ctx({ teamPermissions: {} }), "team.apikeys.view")).toBe(false);
    expect(canAnyTeam(ctx({ teamPermissions: {}, orgPermissions: ["team.apikeys.view"] }), "team.apikeys.view")).toBe(true);
  });

  it("filters teams to those granting the key, keeping order", () => {
    const teams = [{ id: "t-member" }, { id: "t-other" }, { id: "t-lead" }];
    expect(teamsWith(ctx(), teams, "team.webhooks.view").map((t) => t.id)).toEqual(["t-member", "t-lead"]);
    expect(teamsWith(ctx(), teams, "team.apikeys.view").map((t) => t.id)).toEqual(["t-lead"]);
  });
});

describe("pickTeam", () => {
  const allowed = [{ id: "a" }, { id: "b" }];
  it("keeps the current team when allowed", () => expect(pickTeam(allowed, { id: "b" })?.id).toBe("b"));
  it("falls back to the first allowed team", () => expect(pickTeam(allowed, { id: "z" })?.id).toBe("a"));
  it("returns null when nothing is allowed", () => expect(pickTeam([], { id: "a" })).toBeNull());
});

describe("visibleManageHrefs", () => {
  it("gives a plain org member with a team lead role the pages they can use", () => {
    const c = ctx({ orgPermissions: ["org.view", "org.analytics.view", "org.domains.view", "org.members.view"] });
    expect(visibleManageHrefs(c, true)).toEqual(["/dashboard", "/domains", "/teams", "/webhooks", "/api-keys", "/analytics"]);
  });

  it("hides team pages from a member without team grants", () => {
    const c = ctx({ orgPermissions: ["org.view"], teamPermissions: {} });
    expect(visibleManageHrefs(c, true)).toEqual(["/teams"]);
  });

  it("shows the full set plus the org list to a system admin", () => {
    const c = ctx({ isSystemAdmin: true, orgPermissions: [], teamPermissions: {} });
    expect(visibleManageHrefs(c, true)).toEqual([
      "/dashboard", "/domains", "/teams", "/webhooks", "/api-keys", "/audit", "/analytics", "/settings", "/admin/orgs",
    ]);
  });

  it("keeps only platform pages for a system admin without an org", () => {
    const c = ctx({ isSystemAdmin: true, orgPermissions: [], teamPermissions: {} });
    expect(visibleManageHrefs(c, false)).toEqual(["/audit", "/settings", "/admin/orgs"]);
  });

  it("shows nothing to a user with no org", () => {
    expect(visibleManageHrefs(ctx({ orgPermissions: [], teamPermissions: {} }), false)).toEqual([]);
  });
});

describe("members whose role lacks org.view", () => {
  // A custom org role may leave org.view out; the member still has teams.
  const noView = () => ctx({ orgPermissions: ["org.members.view"] });

  it("keeps the teams page in the navigation, and nothing org-level they cannot use", () => {
    expect(visibleManageHrefs(noView(), true)).toEqual(["/teams", "/webhooks", "/api-keys"]);
    // Without any team either, there is nothing to manage.
    expect(visibleManageHrefs(ctx({ orgPermissions: [], teamPermissions: {} }), true)).toEqual([]);
  });

  it("sends them from the org landing page to their teams", () => {
    expect(dashboardRedirect(noView())).toBe("/teams");
    expect(orgFallbackHref(noView())).toBe("/teams");
  });

  it("sends a member without org.view and without teams to the inbox home", () => {
    const c = ctx({ orgPermissions: [], teamPermissions: {} });
    expect(dashboardRedirect(c)).toBe("/");
    expect(orgFallbackHref(c)).toBe("/");
  });

  it("sends other members without analytics to the inbox home, as before", () => {
    expect(dashboardRedirect(ctx({ orgPermissions: ["org.view"] }))).toBe("/");
    expect(orgFallbackHref(ctx({ orgPermissions: ["org.view"] }))).toBe("/");
  });

  it("lets roles with org.analytics.view and system admins stay on the dashboard", () => {
    expect(dashboardRedirect(ctx({ orgPermissions: ["org.view", "org.analytics.view"] }))).toBeNull();
    expect(dashboardRedirect(ctx({ isSystemAdmin: true, orgPermissions: [] }))).toBeNull();
  });
});
