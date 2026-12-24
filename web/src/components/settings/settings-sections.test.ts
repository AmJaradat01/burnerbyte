import { describe, it, expect } from "vitest";
import { navGroupSizes, resolveSection, sectionHref, visibleSections } from "./settings-sections";

const keys = (s: { key: string }[]) => s.map((x) => x.key);

describe("visibleSections", () => {
  it("shows org sections to an org admin and platform sections only to a system admin", () => {
    expect(keys(visibleSections({ hasOrg: true, isSysAdmin: false }))).toEqual(["general", "users"]);
    expect(keys(visibleSections({ hasOrg: true, isSysAdmin: true }))).toEqual(["general", "users", "roles", "sso", "storage", "files", "events", "system"]);
    expect(keys(visibleSections({ hasOrg: false, isSysAdmin: true }))).toEqual(["roles", "sso", "storage", "files", "events", "system"]);
    expect(visibleSections({ hasOrg: false, isSysAdmin: false })).toEqual([]);
  });
});

describe("resolveSection", () => {
  const all = visibleSections({ hasOrg: true, isSysAdmin: true });
  const orgAdmin = visibleSections({ hasOrg: true, isSysAdmin: false });
  const platformOnly = visibleSections({ hasOrg: false, isSysAdmin: true });

  it("returns the requested section when the viewer may open it", () => {
    expect(resolveSection("sso", all)).toBe("sso");
    expect(resolveSection("users", orgAdmin)).toBe("users");
  });

  it("maps the old tab value 'overview' to System", () => {
    expect(resolveSection("overview", all)).toBe("system");
  });

  it("falls back to General, or to System without an organization", () => {
    expect(resolveSection(null, all)).toBe("general");
    expect(resolveSection("nonsense", all)).toBe("general");
    expect(resolveSection(null, platformOnly)).toBe("system");
    expect(resolveSection("general", platformOnly)).toBe("system");
  });

  it("never opens a section the viewer lacks permission for", () => {
    expect(resolveSection("sso", orgAdmin)).toBe("general");
    expect(resolveSection("system", orgAdmin)).toBe("general");
  });

  it("returns null when nothing is visible", () => {
    expect(resolveSection("general", [])).toBeNull();
  });
});

describe("sectionHref", () => {
  it("sets the section and keeps other query parameters", () => {
    expect(sectionHref("sso")).toBe("/settings?section=sso");
    expect(sectionHref("roles", "section=sso&x=1")).toBe("/settings?section=roles&x=1");
  });
});

describe("navGroupSizes", () => {
  it("counts the sections per group, organization first, and drops empty groups", () => {
    expect(navGroupSizes(visibleSections({ hasOrg: true, isSysAdmin: true }))).toEqual([2, 6]);
    expect(navGroupSizes(visibleSections({ hasOrg: true, isSysAdmin: false }))).toEqual([2]);
    expect(navGroupSizes(visibleSections({ hasOrg: false, isSysAdmin: true }))).toEqual([6]);
    expect(navGroupSizes(visibleSections({ hasOrg: false, isSysAdmin: false }))).toEqual([]);
  });
});
