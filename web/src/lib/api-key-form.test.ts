import { describe, it, expect } from "vitest";
import { apiKeyCreateBody, apiKeyStatus, apiKeyUpdateBody, parseIpList } from "./api-key-form";

describe("parseIpList", () => {
  it("splits on commas and drops blanks", () => {
    expect(parseIpList(" 10.0.0.1, 192.168.0.0/24 ,, ")).toEqual(["10.0.0.1", "192.168.0.0/24"]);
    expect(parseIpList("")).toEqual([]);
  });
});

describe("apiKeyCreateBody", () => {
  it("trims the name and omits an empty expiry and allowlist", () => {
    expect(apiKeyCreateBody({ name: "  CI ", scopes: new Set(["a"]), expiresIn: "", allowedIps: "" })).toEqual({ name: "CI", scopes: ["a"] });
    expect(apiKeyCreateBody({ name: "CI", scopes: ["a"], expiresIn: "none", allowedIps: " " })).toEqual({ name: "CI", scopes: ["a"] });
  });

  it("includes an expiry and the allowlist when given", () => {
    expect(apiKeyCreateBody({ name: "CI", scopes: ["a", "b"], expiresIn: "720h", allowedIps: "1.2.3.4, 10.0.0.0/8" }))
      .toEqual({ name: "CI", scopes: ["a", "b"], expires_in: "720h", allowed_ips: ["1.2.3.4", "10.0.0.0/8"] });
  });
});

describe("apiKeyUpdateBody", () => {
  const key = { name: "CI", is_active: true, scopes: ["b", "a"], allowed_ips: ["1.1.1.1", "2.2.2.2"] };

  it("is empty when nothing changed, whatever the order of scopes and IPs", () => {
    expect(apiKeyUpdateBody(key, { name: "CI", isActive: true, scopes: ["a", "b"], allowedIps: "2.2.2.2, 1.1.1.1" })).toEqual({});
  });

  it("sends only the changed fields", () => {
    expect(apiKeyUpdateBody(key, { name: " CI 2 ", isActive: false, scopes: ["a", "b"], allowedIps: "1.1.1.1, 2.2.2.2" }))
      .toEqual({ name: "CI 2", is_active: false });
    expect(apiKeyUpdateBody(key, { name: "CI", isActive: true, scopes: ["c", "a"], allowedIps: "" }))
      .toEqual({ scopes: ["a", "c"], allowed_ips: [] });
  });
});

describe("apiKeyStatus", () => {
  const now = new Date("2026-12-23T00:00:00Z");
  it("orders revoked, expired, inactive, active", () => {
    expect(apiKeyStatus({ revoked_at: "x", expires_at: "2020-01-01T00:00:00Z", is_active: false }, now)).toBe("revoked");
    expect(apiKeyStatus({ expires_at: "2026-01-01T00:00:00Z", is_active: false }, now)).toBe("expired");
    expect(apiKeyStatus({ expires_at: "2027-01-01T00:00:00Z", is_active: false }, now)).toBe("inactive");
    expect(apiKeyStatus({ is_active: true }, now)).toBe("active");
  });
});
