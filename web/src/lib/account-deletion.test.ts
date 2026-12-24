import { describe, it, expect } from "vitest";
import { ApiError } from "@/lib/api";
import { deletionBlockers, describeDeletionBlockers, formatRetryAfter, lockedRetryAfter } from "./account-deletion";

const blocked = new ApiError("this account cannot be deleted yet", 409, {
  code: "account_deletion_blocked",
  blockers: {
    orgs: [{ id: "o1", name: "Acme" }],
    teams: [{ id: "t1", name: "Ops", org_id: "o1", org_name: "Acme" }],
    last_system_admin: true,
    platform_owner: true,
  },
});

describe("deletionBlockers", () => {
  it("reads the blockers of a refused deletion", () => {
    expect(deletionBlockers(blocked)).toEqual({
      orgs: [{ id: "o1", name: "Acme" }],
      teams: [{ id: "t1", name: "Ops", org_id: "o1", org_name: "Acme" }],
      last_system_admin: true,
      platform_owner: true,
    });
  });

  it("fills in missing lists", () => {
    const err = new ApiError("x", 409, { code: "account_deletion_blocked", blockers: { last_system_admin: true } });
    expect(deletionBlockers(err)).toEqual({ orgs: [], teams: [], last_system_admin: true, platform_owner: false });
  });

  it("ignores other errors", () => {
    expect(deletionBlockers(new ApiError("conflict", 409, { code: "conflict" }))).toBeNull();
    expect(deletionBlockers(new ApiError("nope", 400, { code: "account_deletion_blocked", blockers: {} }))).toBeNull();
    expect(deletionBlockers(new Error("x"))).toBeNull();
  });
});

describe("describeDeletionBlockers", () => {
  it("words each blocker for the account holder", () => {
    const lines = describeDeletionBlockers(deletionBlockers(blocked)!, true);
    expect(lines).toEqual([
      "You are the last owner of Acme: make another member an owner, or delete the organization.",
      "You are the last lead of Ops (Acme): make another member a lead, or delete the team.",
      "You are the only system admin: make another user a system admin first.",
      "You are the platform owner: transfer the owner role to another system admin first.",
    ]);
  });

  it("words them for an admin acting on another account", () => {
    expect(describeDeletionBlockers({ orgs: [{ id: "o", name: "Beta" }], teams: [], last_system_admin: false, platform_owner: false }, false))
      .toEqual(["This user is the last owner of Beta: make another member an owner, or delete the organization."]);
  });
});

describe("lockout", () => {
  it("reads retry_after from a 423", () => {
    expect(lockedRetryAfter(new ApiError("locked", 423, { code: "locked", retry_after: 840 }))).toBe(840);
    expect(lockedRetryAfter(new ApiError("bad", 400, { retry_after: 3 }))).toBeNull();
    expect(lockedRetryAfter(new ApiError("locked", 423, {}))).toBeNull();
  });

  it("formats the wait", () => {
    expect(formatRetryAfter(840)).toBe("14 minutes");
    expect(formatRetryAfter(60)).toBe("1 minute");
    expect(formatRetryAfter(61)).toBe("2 minutes");
    expect(formatRetryAfter(45)).toBe("45 seconds");
    expect(formatRetryAfter(1)).toBe("1 second");
  });
});
