import { describe, it, expect } from "vitest";
import { platformSettingsPatch, type PlatformSettingsForm } from "./platform-settings";
import { loadOpenAPI, validateBody } from "@/test/openapi-schema";

const before: PlatformSettingsForm = {
  allow_registration: true, email_verification: true,
  password_min_length: 8, password_require_upper: true, password_require_lower: true,
  password_require_number: true, password_require_special: true,
  lockout_max_attempts: 5, lockout_duration_mins: 15,
  timezone: "UTC", date_format: "YYYY-MM-DD", time_format: "24h",
  default_inbox_ttl: "10m0s", max_inbox_ttl: "24h0m0s",
  max_attachment_size_mb: 10, max_domains: 10, max_teams: 10, max_inboxes_per_domain: 100,
  max_sessions_per_user: 5, demo_enabled: false,
};
const doc = loadOpenAPI();

describe("platformSettingsPatch", () => {
  it("is null when nothing changed", () => {
    expect(platformSettingsPatch(before, { ...before })).toBeNull();
    expect(platformSettingsPatch(before, { ...before, timezone: " UTC " })).toBeNull();
  });

  it("sends only the edited fields", () => {
    const body = platformSettingsPatch(before, { ...before, demo_enabled: true, max_domains: 7 });
    expect(body).toEqual({ demo_enabled: true, max_domains: 7 });
    expect(validateBody(doc, "PlatformSettingsUpdate", body)).toEqual([]);
  });

  it("sends an explicit empty max TTL to remove the limit", () => {
    const body = platformSettingsPatch(before, { ...before, max_inbox_ttl: "" });
    expect(body).toEqual({ max_inbox_ttl: "" });
    expect(validateBody(doc, "PlatformSettingsUpdate", body)).toEqual([]);
  });

  it("every field it can send is documented", () => {
    const all = platformSettingsPatch(
      { ...before, allow_registration: false, email_verification: false, password_require_upper: false, password_require_lower: false, password_require_number: false, password_require_special: false },
      { ...before, password_min_length: 12, lockout_max_attempts: 7, lockout_duration_mins: 30, timezone: "Europe/Berlin", date_format: "DD/MM/YYYY", time_format: "12h", default_inbox_ttl: "1h", max_inbox_ttl: "72h", max_attachment_size_mb: 25, max_domains: 5, max_teams: 6, max_inboxes_per_domain: 50, max_sessions_per_user: 3, demo_enabled: true },
    );
    expect(Object.keys(all ?? {})).toHaveLength(20);
    expect(validateBody(doc, "PlatformSettingsUpdate", all)).toEqual([]);
  });
});
