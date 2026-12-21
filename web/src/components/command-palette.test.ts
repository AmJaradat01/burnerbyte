import { describe, it, expect } from "vitest";
import { buildPaletteItems } from "./command-palette";

describe("command palette items", () => {
  it("offers exactly the management pages the navigation shows", () => {
    const items = buildPaletteItems(["/teams", "/webhooks"]);
    const paths = items.filter((i) => i.group === "Navigation").map((i) => i.path);
    expect(paths).toEqual(["/teams", "/webhooks", "/", "/inboxes", "/profile", "/profile/sessions"]);
    expect(paths).not.toContain("/settings");
    expect(paths).not.toContain("/admin/orgs");
  });

  it("includes the platform org list only when the navigation does", () => {
    const items = buildPaletteItems(["/settings", "/admin/orgs"]);
    expect(items.find((i) => i.path === "/admin/orgs")?.label).toBe("Organizations");
  });

  it("always keeps the actions", () => {
    const actions = buildPaletteItems([]).filter((i) => i.group === "Actions").map((i) => i.action);
    expect(actions).toEqual(["create-inbox", "logout"]);
  });
});
