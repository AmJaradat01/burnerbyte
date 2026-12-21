import { describe, it, expect } from "vitest";
import { canStreamPlatformStats, parseAdminStatsMessage } from "./admin-stats";
import { isTerminalCloseCode } from "./reconnecting-socket";

describe("parseAdminStatsMessage", () => {
  it("reads an admin.stats message", () => {
    const s = parseAdminStatsMessage({ type: "admin.stats", data: { total_users: 4, total_emails: 10, storage_used_bytes: 2048 } });
    expect(s).not.toBeNull();
    expect(s?.total_users).toBe(4);
    expect(s?.total_emails).toBe(10);
    expect(s?.storage_used_bytes).toBe(2048);
    expect(s?.total_teams).toBe(0);
  });

  it("ignores other messages and malformed values", () => {
    expect(parseAdminStatsMessage({ type: "email.received", data: {} })).toBeNull();
    expect(parseAdminStatsMessage(null)).toBeNull();
    expect(parseAdminStatsMessage("admin.stats")).toBeNull();
    expect(parseAdminStatsMessage({ type: "admin.stats" })).toBeNull();
    expect(parseAdminStatsMessage({ type: "admin.stats", data: { total_users: "9" } })?.total_users).toBe(0);
  });
});

describe("canStreamPlatformStats", () => {
  it("is limited to system admins", () => {
    expect(canStreamPlatformStats({ is_system_admin: true })).toBe(true);
    expect(canStreamPlatformStats({ is_system_admin: false })).toBe(false);
    expect(canStreamPlatformStats(null)).toBe(false);
  });

  it("treats the server's 4403 refusal as final", () => {
    expect(isTerminalCloseCode(4403)).toBe(true);
  });
});
