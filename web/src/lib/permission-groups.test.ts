import { describe, it, expect } from "vitest";
import type { PermissionInfo } from "@/hooks/use-roles";
import { buildScopeLabelMap, extractGroupKey, groupLabel, groupPermissions } from "./permission-groups";

const perm = (key: string, label = key): PermissionInfo => ({ id: key, scope: "team", key, label, description: "" });

describe("permission groups", () => {
  it("takes the area from the second segment of the key", () => {
    expect(extractGroupKey("team.inboxes.view")).toBe("inboxes");
    expect(extractGroupKey("org.apikeys.manage")).toBe("apikeys");
    expect(extractGroupKey("single")).toBe("other");
  });

  it("labels known areas and capitalises unknown ones", () => {
    expect(groupLabel("apikeys")).toBe("API Keys");
    expect(groupLabel("widgets")).toBe("Widgets");
  });

  it("groups by area, sorted by area key, keeping permission order", () => {
    const groups = groupPermissions([
      perm("team.webhooks.view"), perm("team.inboxes.create"), perm("team.inboxes.view"), perm("team.apikeys.view"),
    ]);
    expect(groups.map((g) => [g.key, g.name, g.permissions.map((p) => p.key)])).toEqual([
      ["apikeys", "API Keys", ["team.apikeys.view"]],
      ["inboxes", "Inboxes", ["team.inboxes.create", "team.inboxes.view"]],
      ["webhooks", "Webhooks", ["team.webhooks.view"]],
    ]);
  });

  it("maps keys to labels", () => {
    const m = buildScopeLabelMap([perm("team.emails.view", "View emails")]);
    expect(m.get("team.emails.view")).toBe("View emails");
    expect(m.get("missing")).toBeUndefined();
  });
});
