import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api, ApiError } from "@/lib/api";
import { SETTINGS_SECTIONS, resolveSection } from "@/components/settings/settings-sections";
import { REAUTH_RETURN_PATHS, consumeReauthResult, isReauthRequired, startSSOReauth, userHasPassword } from "./reauth";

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
      await startSSOReauth("okta", "/settings?section=storage");
      expect(api.post).toHaveBeenCalledWith("/auth/sso/okta/reauth", { return_to: "/settings?section=storage" });
      expect(assign).toHaveBeenCalledWith("https://idp.example.com/a");
    } finally {
      Object.defineProperty(window, "location", { configurable: true, value: original });
    }
  });
});

describe("return paths", () => {
  it("are the server's list, in its order", () => {
    // internal/handler/auth.go reauthReturnPaths; anything else is refused there.
    expect(REAUTH_RETURN_PATHS).toEqual([
      "/profile/delete",
      "/settings?section=general",
      "/settings?section=storage",
      "/settings?section=files",
    ]);
  });

  it("name settings sections the way the settings page addresses them", () => {
    const settings = REAUTH_RETURN_PATHS.filter((p) => p.startsWith("/settings"));
    expect(settings.length).toBeGreaterThan(0);
    for (const path of settings) {
      const url = new URL(path, "https://app.example.com");
      expect(url.pathname).toBe("/settings");
      expect([...url.searchParams.keys()]).toEqual(["section"]);
      const key = url.searchParams.get("section")!;
      expect(SETTINGS_SECTIONS.map((s) => s.key)).toContain(key);
      // A viewer who may open every section lands on exactly that one.
      expect(resolveSection(key, [...SETTINGS_SECTIONS])).toBe(key);
    }
  });

  it("no longer use the /settings/storage redirect page or a bare /settings", () => {
    expect(REAUTH_RETURN_PATHS).not.toContain("/settings/storage");
    expect(REAUTH_RETURN_PATHS).not.toContain("/settings");
  });
});
