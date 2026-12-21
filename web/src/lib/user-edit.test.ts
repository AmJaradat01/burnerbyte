import { describe, it, expect } from "vitest";
import { buildAdminUserPatch, buildProfilePatch, formFromUser, maxSessionsError, userEditMode } from "./user-edit";

const user = {
  display_name: "Ann", is_system_admin: false, email_verified: true,
  timezone: "Europe/Berlin", date_format: "DD/MM/YYYY", time_format: "24h",
  auth_method_lock: undefined, max_sessions: 3,
};

describe("userEditMode", () => {
  it("never lets an org admin edit another member's profile", () => {
    expect(userEditMode(true, false)).toBe("platform-admin");
    expect(userEditMode(true, true)).toBe("platform-admin");
    expect(userEditMode(false, true)).toBe("self");
    expect(userEditMode(false, false)).toBe("org-member");
  });
});

describe("buildAdminUserPatch", () => {
  const before = formFromUser(user);

  it("sends nothing when nothing changed", () => {
    expect(buildAdminUserPatch(before, { ...before })).toEqual({});
  });

  it("clears the session limit with an explicit null", () => {
    expect(buildAdminUserPatch(before, { ...before, maxSessions: "" })).toEqual({ max_sessions: null });
    expect(buildAdminUserPatch(before, { ...before, maxSessions: "8" })).toEqual({ max_sessions: 8 });
  });

  it("sends the timezone and date/time formats it shows", () => {
    expect(buildAdminUserPatch(before, { ...before, timezone: "UTC", dateFormat: "YYYY-MM-DD", timeFormat: "12h" })).toEqual({
      timezone: "UTC", date_format: "YYYY-MM-DD", time_format: "12h",
    });
    expect(buildAdminUserPatch(before, { ...before, timezone: " " })).toEqual({ timezone: null });
  });

  it("maps the auth lock and flags", () => {
    expect(buildAdminUserPatch(before, { ...before, authMethodLock: "sso", isSystemAdmin: true, emailVerified: false, displayName: " Bo " })).toEqual({
      auth_method_lock: "sso", is_system_admin: true, email_verified: false, display_name: "Bo",
    });
    const locked = formFromUser({ ...user, auth_method_lock: "password" });
    expect(buildAdminUserPatch(locked, { ...locked, authMethodLock: "any" })).toEqual({ auth_method_lock: null });
  });
});

describe("buildProfilePatch", () => {
  it("sends only changed self-editable fields", () => {
    const before = formFromUser(user);
    expect(buildProfilePatch(before, { ...before })).toEqual({});
    expect(buildProfilePatch(before, { ...before, displayName: "Annie", timeFormat: "12h", maxSessions: "9", isSystemAdmin: true })).toEqual({
      display_name: "Annie", time_format: "12h",
    });
  });
});

describe("maxSessionsError", () => {
  it("accepts empty and 1-100 only", () => {
    expect(maxSessionsError("")).toBeNull();
    expect(maxSessionsError("1")).toBeNull();
    expect(maxSessionsError("100")).toBeNull();
    expect(maxSessionsError("0")).not.toBeNull();
    expect(maxSessionsError("101")).not.toBeNull();
    expect(maxSessionsError("2.5")).not.toBeNull();
    expect(maxSessionsError("abc")).not.toBeNull();
  });
});
