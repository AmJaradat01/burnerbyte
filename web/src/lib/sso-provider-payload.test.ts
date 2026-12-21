import { describe, it, expect } from "vitest";
import { buildSSOProviderPayload } from "./sso-provider-payload";

const base = {
  name: " corp ", provider_type: "google", client_id: "cid", client_secret: "sec",
  redirect_url: "https://app.example.com/cb", default_team_id: "", claim_mappings: [],
};

describe("buildSSOProviderPayload", () => {
  it("sends no default team as null, never an empty string", () => {
    const p = buildSSOProviderPayload(base);
    expect(p.default_team_id).toBeNull();
    expect(buildSSOProviderPayload({ ...base, default_team_id: undefined }).default_team_id).toBeNull();
    expect(buildSSOProviderPayload({ ...base, default_team_id: "6f1c" }).default_team_id).toBe("6f1c");
    expect(p.name).toBe("corp");
  });

  it("omits read-only fields", () => {
    const p = buildSSOProviderPayload({ ...base, id: "x" } as never);
    expect(p).not.toHaveProperty("id");
    expect(p).not.toHaveProperty("linked_user_count");
    expect(p).not.toHaveProperty("created_at");
  });

  it("normalises claim mappings", () => {
    const p = buildSSOProviderPayload({
      ...base,
      claim_mappings: [
        { claim_name: " groups ", claim_value: "eng", org_role: "", team_id: "t1", team_role: "" },
        { claim_name: "dept", claim_value: "ops", org_role: "admin", team_id: " ", team_role: "lead" },
      ],
    });
    expect(p.claim_mappings).toEqual([
      { claim_name: "groups", claim_value: "eng", org_role: "member", team_id: "t1", team_role: "member" },
      { claim_name: "dept", claim_value: "ops", org_role: "admin", team_id: "", team_role: "" },
    ]);
  });
});
