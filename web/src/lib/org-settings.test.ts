import { describe, it, expect } from "vitest";
import { diffOrgIdentity, diffOrgSettings } from "./org-settings";

describe("diffOrgSettings", () => {
  const stored = { max_domains: 50, max_teams: 5, attachments_enabled: true, max_inbox_ttl: "72h", default_inbox_ttl: "1h" };

  it("never echoes unchanged fields, quotas included", () => {
    expect(diffOrgSettings(stored, { ...stored })).toEqual({});
    expect(diffOrgSettings(stored, { ...stored, enforce_sso: true })).toEqual({ enforce_sso: true });
  });

  it("sends an emptied TTL as an explicit clear", () => {
    expect(diffOrgSettings(stored, { ...stored, default_inbox_ttl: "" })).toEqual({ default_inbox_ttl: "" });
    expect(diffOrgSettings(stored, { ...stored, max_inbox_ttl: " 48h " })).toEqual({ max_inbox_ttl: "48h" });
  });

  it("ignores whitespace-only edits and new empty fields", () => {
    expect(diffOrgSettings(stored, { ...stored, renewal_ttl: "" })).toEqual({});
    expect(diffOrgSettings(stored, { ...stored, default_inbox_ttl: " 1h" })).toEqual({});
  });

  it("includes policy changes", () => {
    expect(diffOrgSettings(stored, { ...stored, renewal_policy: "fixed", renewal_ttl: "2h", attachments_enabled: false })).toEqual({
      renewal_policy: "fixed", renewal_ttl: "2h", attachments_enabled: false,
    });
  });
});

describe("diffOrgIdentity", () => {
  const org = { name: "Acme", logo_url: "https://cdn.example.com/a.png" };
  it("sends only changed fields and clears a removed logo", () => {
    expect(diffOrgIdentity(org, "Acme", "https://cdn.example.com/a.png")).toEqual({});
    expect(diffOrgIdentity(org, "Acme Inc ", "https://cdn.example.com/a.png")).toEqual({ name: "Acme Inc" });
    expect(diffOrgIdentity(org, "Acme", "")).toEqual({ logo_url: "" });
    expect(diffOrgIdentity({ name: "Acme" }, "Acme", "")).toEqual({});
  });
});
