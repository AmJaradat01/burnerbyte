import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api, ApiError } from "@/lib/api";
import { consumeReauthResult, isReauthRequired, startSSOReauth, userHasPassword } from "./reauth";

describe("userHasPassword", () => {
  it("uses has_password when the server sends it", () => {
    expect(userHasPassword({ has_password: true, sso_provider: "okta" })).toBe(true);
    expect(userHasPassword({ has_password: false, sso_provider: "okta" })).toBe(false);
  });
  it("falls back to the absence of sso_provider", () => {
    expect(userHasPassword({ sso_provider: "okta" })).toBe(false);
    expect(userHasPassword({})).toBe(true);
  });
});

describe("isReauthRequired", () => {
  it("matches only 403 reauth_required", () => {
    expect(isReauthRequired(new ApiError("x", 403, { code: "reauth_required" }))).toBe(true);
    expect(isReauthRequired(new ApiError("incorrect password", 403, { code: "forbidden" }))).toBe(false);
    expect(isReauthRequired(new ApiError("x", 400, { code: "reauth_required" }))).toBe(false);
    expect(isReauthRequired(new Error("x"))).toBe(false);
  });
});

describe("consumeReauthResult", () => {
  beforeEach(() => window.history.replaceState(null, "", "/settings"));

  it("reads ?reauth=ok and clears it, keeping other parameters", () => {
    window.history.replaceState(null, "", "/settings?tab=general&reauth=ok");
    expect(consumeReauthResult()).toEqual({ ok: true });
    expect(window.location.pathname + window.location.search).toBe("/settings?tab=general");
  });

  it("reads ?reauth_error", () => {
    window.history.replaceState(null, "", "/settings?reauth_error=wrong+account");
    expect(consumeReauthResult()).toEqual({ ok: false, error: "wrong account" });
    expect(window.location.search).toBe("");
  });

  it("is null without a re-authentication outcome", () => {
    expect(consumeReauthResult()).toBeNull();
  });
});

describe("startSSOReauth", () => {
  it("asks to come back to the given page", async () => {
    const assign = vi.fn();
    const original = window.location;
    Object.defineProperty(window, "location", { configurable: true, value: { ...original, assign } });
    (api.post as unknown as ReturnType<typeof vi.fn>).mockResolvedValue({ redirect_url: "https://idp.example.com/a" });
    try {
      await startSSOReauth("okta", "/settings");
      expect(api.post).toHaveBeenCalledWith("/auth/sso/okta/reauth", { return_to: "/settings" });
      expect(assign).toHaveBeenCalledWith("https://idp.example.com/a");
    } finally {
      Object.defineProperty(window, "location", { configurable: true, value: original });
    }
  });
});
