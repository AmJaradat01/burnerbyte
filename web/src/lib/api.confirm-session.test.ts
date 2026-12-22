import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { confirmSession, setAccessToken, getAccessToken, setSessionHint, hasSession, onSessionExpired } from "./api";

function mockFetch(responses: Array<{ status: number; json?: unknown } | "network">) {
  const fn = vi.fn();
  for (const r of responses) {
    if (r === "network") {
      fn.mockRejectedValueOnce(new TypeError("Failed to fetch"));
      continue;
    }
    fn.mockResolvedValueOnce({
      ok: r.status >= 200 && r.status < 300,
      status: r.status,
      json: async () => r.json ?? {},
      headers: { get: () => null },
    } as unknown as Response);
  }
  vi.stubGlobal("fetch", fn);
  return fn;
}

// A live socket closed with 4401 asks this before doing anything else.
describe("confirmSession", () => {
  beforeEach(() => {
    setAccessToken(null);
    localStorage.clear();
  });
  afterEach(() => vi.unstubAllGlobals());

  it("reports a working session as valid", async () => {
    setAccessToken("at");
    mockFetch([{ status: 200, json: { id: "u1" } }]);
    await expect(confirmSession()).resolves.toBe("valid");
  });

  it("refreshes a revoked access token through the normal path", async () => {
    setAccessToken("old");
    setSessionHint(true);
    const fetchMock = mockFetch([
      { status: 401 }, // /auth/me with the old token
      { status: 200, json: { access_token: "new" } }, // /auth/refresh
      { status: 200, json: { id: "u1" } }, // /auth/me again
    ]);
    await expect(confirmSession()).resolves.toBe("valid");
    expect(getAccessToken()).toBe("new");
    expect(fetchMock.mock.calls[1][0]).toContain("/auth/refresh");
  });

  it("signs out when the session is gone", async () => {
    setAccessToken("old");
    setSessionHint(true);
    const expired = vi.fn();
    const off = onSessionExpired(expired);
    mockFetch([{ status: 401 }, { status: 401 }]);
    await expect(confirmSession()).resolves.toBe("signed-out");
    expect(expired).toHaveBeenCalledTimes(1);
    expect(getAccessToken()).toBeNull();
    expect(hasSession()).toBe(false);
    off();
  });

  it("keeps the session when the server cannot be reached", async () => {
    setAccessToken("at");
    setSessionHint(true);
    mockFetch(["network"]);
    await expect(confirmSession()).resolves.toBe("unavailable");
    expect(hasSession()).toBe(true);
  });
});
