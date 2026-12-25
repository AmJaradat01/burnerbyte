import { describe, it, expect } from "vitest";
import { loadOpenAPI, validateBody } from "@/test/openapi-schema";
import { buildSSOProviderPayload } from "./sso-provider-payload";
import { diffOrgIdentity, diffOrgSettings } from "./org-settings";
import { teamSettingsPatch } from "./team-settings";
import { buildAdminUserPatch, formFromUser } from "./user-edit";
import type { ActivityRange } from "./analytics-range";
import { createWebhookBody, rotateSecretBody, updateWebhookBody, ROTATION_OVERLAP_HOURS } from "./webhook-health";
import { EMPTY_SELECTION, controlBody, filterBody, moveBody, newFilesOnlyBody, toggleRow } from "./stored-files";

// The request bodies the web app builds must be valid against the schemas in
// the API document, which a Go test (internal/handler/openapi_contract_test.go)
// in turn pins to the types the handlers decode. Together they catch a body
// the server would reject or silently ignore, as several did in 1.26.0.

const doc = loadOpenAPI();
const valid = (schema: string, body: unknown) => expect(validateBody(doc, schema, body)).toEqual([]);

const TEAM = "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60";

describe("validateBody", () => {
  it("reports undocumented properties, wrong types and bad nulls", () => {
    expect(validateBody(doc, "UpdateOrgInput", { name: "x", logo: "y" })).toEqual([
      "UpdateOrgInput: logo is not a documented property (the server ignores it)",
    ]);
    expect(validateBody(doc, "OrgSettingsUpdate", { enforce_sso: "yes" })).toHaveLength(1);
    expect(validateBody(doc, "UpdateOrgInput", { name: null })).toHaveLength(1);
    expect(validateBody(doc, "SSOProviderInput", { default_team_id: "" })).toEqual([
      'SSOProviderInput.default_team_id: "" is not a UUID',
    ]);
    expect(validateBody(doc, "NoSuchSchema", {})).toHaveLength(1);
  });
});

describe("SSO provider create/update", () => {
  it("is valid without a default team", () => {
    valid("SSOProviderInput", buildSSOProviderPayload({
      name: "Okta", provider_type: "okta", client_id: "id", client_secret: "s",
      redirect_url: "https://app.example.com/cb", issuer_url: "https://x.okta.com", default_team_id: "",
      claim_mappings: [{ claim_name: "groups", claim_value: "eng", org_role: "member" }],
    }));
  });

  it("is valid with a default team and team mappings", () => {
    valid("SSOProviderInput", buildSSOProviderPayload({
      name: "Okta", provider_type: "okta", client_id: "id", redirect_url: "https://app.example.com/cb",
      default_team_id: TEAM, auto_provision: true, custom_claims: ["dept"],
      claim_mappings: [{ claim_name: "groups", claim_value: "eng", org_role: "admin", team_id: TEAM, team_role: "lead" }],
    }));
  });
});

describe("org settings and identity", () => {
  it("is valid for every kind of change", () => {
    const before = { attachments_enabled: true, default_inbox_ttl: "24h", max_inbox_ttl: "168h", enforce_sso: false, max_domains: 5 };
    const after = { attachments_enabled: false, default_inbox_ttl: "", max_inbox_ttl: "72h", enforce_sso: true,
      renewal_policy: "fixed" as const, renewal_ttl: "12h", max_domains: 10, max_teams: 3 };
    const body = diffOrgSettings(before, after);
    expect(Object.keys(body).length).toBeGreaterThan(5);
    valid("OrgSettingsUpdate", body);
    valid("UpdateOrgInput", diffOrgIdentity({ name: "Old", logo_url: "https://x/l.png" }, "New", ""));
  });
});

describe("team settings", () => {
  const before = { name: "Eng", description: "", attachments: "inherit", maxTTL: "24h" };

  it("is valid when the TTL override is removed", () => {
    const body = teamSettingsPatch(before, { name: "Platform", description: "Core", attachments: "disabled", maxTTL: "" });
    expect(body?.settings?.max_inbox_ttl).toBeNull();
    valid("UpdateTeamInput", body);
  });

  it("is valid for every attachments choice", () => {
    for (const attachments of ["enabled", "disabled", "inherit"]) {
      valid("UpdateTeamInput", teamSettingsPatch(before, { ...before, attachments, maxTTL: "48h" }));
    }
    valid("UpdateTeamInput", teamSettingsPatch({ ...before, attachments: "enabled" }, before));
  });
});

describe("admin user patch", () => {
  const user = {
    display_name: "Ann", is_system_admin: false, email_verified: false, timezone: "UTC",
    date_format: "YYYY-MM-DD", time_format: "24h", auth_method_lock: "password", max_sessions: 5,
  } as Parameters<typeof formFromUser>[0];

  it("is valid when setting every field", () => {
    const before = formFromUser(user);
    const body = buildAdminUserPatch(before, {
      ...before, displayName: "Anne", isSystemAdmin: true, emailVerified: true, timezone: "Europe/Berlin",
      dateFormat: "DD/MM/YYYY", timeFormat: "12h", authMethodLock: "sso", maxSessions: "10",
    });
    expect(Object.keys(body)).toHaveLength(8);
    valid("AdminUserUpdate", body);
  });

  it("is valid when clearing every override", () => {
    const before = formFromUser(user);
    const body = buildAdminUserPatch(before, { ...before, timezone: "", dateFormat: "", timeFormat: "", authMethodLock: "any", maxSessions: "" });
    expect(body.max_sessions).toBeNull();
    valid("AdminUserUpdate", body);
  });
});

describe("webhooks", () => {
  it("create, update and rotate bodies are valid", () => {
    valid("CreateWebhookInput", createWebhookBody("https://hooks.example.com/x", ["email.received"]));
    valid("UpdateWebhookInput", updateWebhookBody({ url: "https://a.example.com", events: ["email.received"] }, "https://b.example.com", ["inbox.created"]));
    for (const hours of ROTATION_OVERLAP_HOURS) valid("RotateWebhookSecretInput", rotateSecretBody(hours));
  });
});

describe("analytics range", () => {
  // The web reads the range response with the ActivityRange type; a response
  // of that shape must match the documented schema, required fields and
  // nullable ones included.
  const response: ActivityRange = {
    scope: "team",
    range: {
      preset: "custom", from: "2026-02-28T23:00:00Z", to: "2026-03-31T22:00:00Z", current_until: "2026-03-31T22:00:00Z",
      timezone: "Europe/Berlin", granularity: "day", days: 31,
    },
    previous: { from: "2026-01-28T23:00:00Z", to: "2026-02-28T23:00:00Z", compared_until: "2026-02-28T23:00:00Z", partial: true },
    limits: { earliest: null, max_days: 366 },
    metrics: [
      { key: "emails_received", current: 3, previous: 0, delta: 3, delta_pct: null, change: "new", higher_is_better: true },
      { key: "avg_email_bytes", current: 10, previous: 10, delta: 0, delta_pct: 0, change: "flat", higher_is_better: null },
    ],
    series: [{ start: "2026-02-28T23:00:00Z", emails_received: 3, inboxes_created: 1, storage_bytes: 30 }],
    previous_series: [],
    peak_hours: [{ hour: 0, count: 3 }],
  };

  it("matches the documented response", () => {
    valid("ActivityRange", response);
    valid("ActivityRange", { ...response, limits: { earliest: "2025-01-01T00:00:00Z", max_days: 366 } });
  });

  it("documents every field the web reads", () => {
    const props = (name: string) => Object.keys(doc.components.schemas[name].properties ?? {}).sort();
    expect(props("ActivityRange")).toEqual(Object.keys(response).sort());
    expect(props("ActivityWindow")).toEqual(Object.keys(response.range).sort());
    expect(props("ActivityComparison")).toEqual(Object.keys(response.previous).sort());
    expect(props("ActivityMetric")).toEqual(Object.keys(response.metrics[0]).sort());
    expect(props("ActivitySeriesItem")).toEqual(Object.keys(response.series[0]).sort());
  });
});

describe("stored files and moves", () => {
  const filter = { orgId: TEAM, type: "image" as const, providerId: TEAM, age: "newer:30", search: "scan" };
  const form = { targetId: TEAM, sourceDeletion: "delayed" as const, deletionDays: 14, includeNewFiles: true, activateTarget: true, concurrency: 6, bandwidthMBps: 1.5 };

  it("builds valid move, new-files-only and control bodies", () => {
    valid("StoredFileFilter", filterBody(filter));
    valid("StorageMigrationCreateInput", moveBody({ kind: "all", filter }, form, "pw", "Target"));
    valid("StorageMigrationCreateInput", moveBody(toggleRow(EMPTY_SELECTION, { id: TEAM, size_bytes: 1 }), { ...form, sourceDeletion: "immediate" }, "", "Target"));
    valid("StorageMigrationCreateInput", newFilesOnlyBody(TEAM, "pw", "Target"));
    valid("StorageMigrationControlInput", controlBody("pw", "pause"));
  });
});
