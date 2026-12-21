import { describe, it, expect } from "vitest";
import { accessLabel, assignmentForm, assignmentPatch, isValidTTL, parseTTL } from "./assignments";
import { teamSettingsPatch } from "./team-settings";
import { parseEmailList, summarizeBulkResult } from "./team-members";
import type { DomainAssignment } from "@/types";

describe("TTL parsing", () => {
  it("accepts Go-style durations", () => {
    expect(parseTTL("24h")).toBe(86400);
    expect(parseTTL("1h30m")).toBe(5400);
    expect(parseTTL("45s")).toBe(45);
    expect(isValidTTL("30m")).toBe(true);
  });
  it("rejects zero, empty and malformed values", () => {
    expect(isValidTTL("0h")).toBe(false);
    expect(isValidTTL("")).toBe(false);
    expect(isValidTTL("1d")).toBe(false);
    expect(isValidTTL("h")).toBe(false);
    expect(isValidTTL("-1h")).toBe(false);
  });
});

describe("assignmentPatch", () => {
  const a = { id: "a", team_id: "t", domain_id: "d", access_level: "full", settings: { max_inbox_ttl: "24h" }, created_at: "" } as DomainAssignment;
  const before = assignmentForm(a);

  it("starts from the assignment's current values", () => {
    expect(before).toEqual({ accessLevel: "full", attachments: "inherit", maxTTL: "24h" });
    expect(accessLabel("create_inbox")).toBe("Create inbox");
  });

  it("sends nothing when nothing changed", () => {
    expect(assignmentPatch(before, before, { orgLevel: true, teamLevel: true })).toBeNull();
  });

  it("lets an org admin change access level and attachments", () => {
    expect(assignmentPatch(before, { ...before, accessLevel: "read_only", attachments: "disabled" }, { orgLevel: true, teamLevel: true }))
      .toEqual({ access_level: "read_only", settings: { attachments_enabled: "disabled" } });
  });

  it("limits a team lead to the max TTL, as the server does", () => {
    const after = { accessLevel: "read_only", attachments: "disabled", maxTTL: "12h" };
    expect(assignmentPatch(before, after, { orgLevel: false, teamLevel: true })).toEqual({ settings: { max_inbox_ttl: "12h" } });
  });

  it("clears the TTL override with an empty string", () => {
    expect(assignmentPatch(before, { ...before, maxTTL: " " }, { orgLevel: false, teamLevel: true })).toEqual({ settings: { max_inbox_ttl: "" } });
  });
});

describe("teamSettingsPatch", () => {
  const before = { name: "Eng", description: "", attachments: "inherit", maxTTL: "72h" };

  it("sends null to clear the max TTL", () => {
    expect(teamSettingsPatch(before, { ...before, maxTTL: "" })).toEqual({ settings: { max_inbox_ttl: null } });
  });

  it("sends only changed fields, trimmed", () => {
    expect(teamSettingsPatch(before, { ...before, name: " Platform ", attachments: "enabled" }))
      .toEqual({ name: "Platform", settings: { attachments_enabled: "enabled" } });
    expect(teamSettingsPatch(before, { ...before })).toBeNull();
  });
});

describe("bulk member helpers", () => {
  it("splits, lower-cases and de-duplicates pasted addresses", () => {
    expect(parseEmailList("A@x.io, b@x.io\nb@x.io; not-an-email  c@y.org")).toEqual({
      emails: ["a@x.io", "b@x.io", "c@y.org"],
      invalid: ["not-an-email"],
    });
    expect(parseEmailList("  ")).toEqual({ emails: [], invalid: [] });
  });

  it("summarises a bulk result", () => {
    expect(summarizeBulkResult({ added_count: 2, skipped: [{ identifier: "x", reason: "already a member" }], failed: [] }, "added"))
      .toBe("2 members added, 1 skipped");
    expect(summarizeBulkResult({ removed_count: 1, skipped: null, failed: [{ identifier: "y", reason: "rank" }] }, "removed"))
      .toBe("1 member removed, 1 failed");
    expect(summarizeBulkResult(undefined, "added")).toBe("0 members added");
  });
});
