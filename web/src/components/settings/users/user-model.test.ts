import { describe, it, expect } from "vitest";
import { adminUsersQuery, lastActiveLabel, mergeUsers, userInitial, userLabel } from "./user-model";
import { allowedAuth, nextTeamAssignment } from "./invite-access";
import { parseEmailList } from "./invite-dialogs";
import { inviteDaysLeft } from "./pending-invites";
import type { Membership, User } from "@/types";

const user = (id: string, over: Partial<User> = {}): User => ({
  id, email: `${id}@acme.test`, display_name: id.toUpperCase(), is_system_admin: false, email_verified: true,
  created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z", ...over,
});
const member = (userId: string, role: string, over: Partial<Membership> = {}): Membership => ({
  id: `m-${userId}`, org_id: "o1", user_id: userId, role, created_at: "2026-02-01T00:00:00Z",
  email: `${userId}@acme.test`, display_name: userId.toUpperCase(), ...over,
} as Membership);

describe("mergeUsers", () => {
  it("gives a system admin the platform users with the memberships the server joined", () => {
    const rows = mergeUsers(true, [
      { ...user("a", { last_login_at: "2026-03-01T00:00:00Z" }), org_role: "admin", membership_id: "m-a", member_created_at: "2026-02-01T00:00:00Z" },
      user("c"),
    ], [member("c", "owner")]);
    expect(rows.map((r) => [r.id, r.org_role, r.membership_id, r.last_login_at])).toEqual([
      ["a", "admin", "m-a", "2026-03-01T00:00:00Z"],
      // The member list is not consulted: the platform row says c is not a member.
      ["c", undefined, undefined, undefined],
    ]);
  });

  it("gives anyone else the organization's members", () => {
    const rows = mergeUsers(false, [user("ignored")], [member("a", "owner")]);
    expect(rows).toHaveLength(1);
    expect(rows[0]).toMatchObject({ id: "a", email: "a@acme.test", org_role: "owner", email_verified: true, is_system_admin: false });
  });
});

describe("adminUsersQuery", () => {
  it("asks for a page of 50 with this org's memberships", () => {
    expect(adminUsersQuery("o1", 1, "", "all")).toEqual({ page: "1", per_page: "50", org_id: "o1" });
  });

  it("sends the trimmed search and each filter under its API name", () => {
    expect(adminUsersQuery("o1", 4, "  Ann Lee ", "all")).toEqual({ page: "4", per_page: "50", org_id: "o1", search: "Ann Lee" });
    expect(adminUsersQuery("o1", 1, "", "members").filter).toBe("members");
    expect(adminUsersQuery("o1", 1, "", "non-members").filter).toBe("non_members");
    expect(adminUsersQuery("o1", 1, "", "unverified").filter).toBe("unverified");
    expect(adminUsersQuery("o1", 1, "", "admin").filter).toBe("system_admins");
    expect(adminUsersQuery("o1", 1, "   ", "all")).not.toHaveProperty("search");
  });
});

describe("labels", () => {
  it("names a user by display name, else address", () => {
    expect(userLabel({ display_name: "Ann", email: "a@x.test" })).toBe("Ann");
    expect(userLabel({ display_name: "", email: "a@x.test" })).toBe("a@x.test");
    expect(userInitial({ display_name: "", email: "zed@x.test" })).toBe("Z");
  });

  it("shows last activity in minutes, hours, then days", () => {
    const now = Date.parse("2026-12-23T12:00:00Z");
    expect(lastActiveLabel("2026-12-23T11:59:30Z", now)).toBe("0m ago");
    expect(lastActiveLabel("2026-12-23T11:15:00Z", now)).toBe("45m ago");
    expect(lastActiveLabel("2026-12-23T07:00:00Z", now)).toBe("5h ago");
    expect(lastActiveLabel("2026-11-23T12:00:00Z", now)).toBe("30d ago");
  });

  it("counts whole days until an invite expires", () => {
    const now = Date.parse("2026-12-23T12:00:00Z");
    expect(inviteDaysLeft("2026-12-30T11:00:00Z", now)).toBe(7);
    expect(inviteDaysLeft("2026-12-23T13:00:00Z", now)).toBe(1);
    expect(inviteDaysLeft("2026-12-22T12:00:00Z", now)).toBe(0);
  });
});

describe("invite helpers", () => {
  const providers = [
    { name: "okta", provider_type: "oidc", label: "Okta", enabled: true },
    { name: "google", provider_type: "oidc", label: "Google", enabled: true },
  ];

  it("allows any method, or exactly the methods picked", () => {
    expect(allowedAuth(true, true, { okta: true }, providers)).toEqual(["any"]);
    expect(allowedAuth(false, true, { okta: true }, providers)).toEqual(["password", "sso:okta"]);
    expect(allowedAuth(false, false, { google: true, gone: true }, providers)).toEqual(["sso:google"]);
    expect(allowedAuth(false, false, {}, providers)).toEqual(["any"]);
  });

  it("assigns the next unused team as a member", () => {
    const teams = [{ id: "t1" }, { id: "t2" }];
    expect(nextTeamAssignment(teams, [])).toEqual({ team_id: "t1", team_role: "member" });
    expect(nextTeamAssignment(teams, [{ team_id: "t1", team_role: "lead" }])).toEqual({ team_id: "t2", team_role: "member" });
    expect(nextTeamAssignment(teams, [{ team_id: "t1", team_role: "lead" }, { team_id: "t2", team_role: "member" }])).toBeNull();
  });

  it("reads addresses one per line or separated by commas or semicolons", () => {
    expect(parseEmailList("a@x.test\n b@x.test , c@x.test;d@x.test\n\n")).toEqual(["a@x.test", "b@x.test", "c@x.test", "d@x.test"]);
    expect(parseEmailList("  \n , ")).toEqual([]);
  });
});
