import { describe, expect, it } from "vitest";
import type { PermissionInfo } from "@/hooks/use-roles";
import { grantablePermissions, permissionCoverage } from "./role-permissions";

const perm = (scope: string, key: string): PermissionInfo => ({ id: key, scope, key, label: key, description: "" });

const org = ["org.settings.view", "org.members.view", "org.audit.view"].map((k) => perm("org", k));
const team = ["team.inboxes.create", "team.webhooks.manage"].map((k) => perm("team", k));

describe("grantablePermissions", () => {
  it("gives org roles the org and team permissions", () => {
    expect(grantablePermissions("org", org, team).map((p) => p.key)).toEqual([
      "org.settings.view",
      "org.members.view",
      "org.audit.view",
      "team.inboxes.create",
      "team.webhooks.manage",
    ]);
  });

  it("gives team roles the team permissions only", () => {
    expect(grantablePermissions("team", org, team)).toEqual(team);
  });

  it("lists a key once even if both lists carry it", () => {
    expect(grantablePermissions("org", org, [...team, org[0]])).toHaveLength(5);
  });
});

describe("permissionCoverage", () => {
  it("counts an org role's team permissions against the full grantable set", () => {
    const all = [...org, ...team].map((p) => p.key);
    expect(permissionCoverage(all, grantablePermissions("org", org, team))).toEqual({ granted: 5, total: 5, percent: 100 });
  });

  it("never exceeds 100% when a role holds keys outside the set", () => {
    const keys = [...org, ...team].map((p) => p.key);
    expect(permissionCoverage(keys, org)).toEqual({ granted: 3, total: 3, percent: 100 });
  });

  it("ignores duplicate keys", () => {
    expect(permissionCoverage(["team.inboxes.create", "team.inboxes.create"], team)).toEqual({ granted: 1, total: 2, percent: 50 });
  });

  it("handles a role with no permissions and an empty set", () => {
    expect(permissionCoverage(undefined, team)).toEqual({ granted: 0, total: 2, percent: 0 });
    expect(permissionCoverage(["x"], [])).toEqual({ granted: 0, total: 0, percent: 0 });
  });

  it("rounds to a whole percent", () => {
    expect(permissionCoverage(["org.settings.view"], org).percent).toBe(33);
  });
});
