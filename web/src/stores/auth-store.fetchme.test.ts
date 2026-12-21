import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { useAuthStore, reconnectDelay } from "./auth-store";
import { setAccessToken, setSessionHint, hasSession } from "@/lib/api";
import type { User } from "@/types";

const me = { id: "u1", email: "u@example.com" } as User;

function respond(status: number, body: unknown = {}) {
  return { ok: status >= 200 && status < 300, status, json: async () => body, headers: { get: () => null } } as unknown as Response;
}

describe("fetchMe", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    localStorage.clear();
    setSessionHint(true);
    setAccessToken("at");
    useAuthStore.setState({ user: me, loading: false, reconnecting: false });
    window.history.pushState({}, "", "/inboxes");
    // Cross-tab coordination is covered in lib/api; here a single tab.
    Object.defineProperty(navigator, "locks", {
      configurable: true,
      value: { request: (_n: string, _o: unknown, cb: () => Promise<unknown>) => cb() },
    });
  });
  afterEach(() => {
    Reflect.deleteProperty(navigator, "locks");
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  for (const [name, reply] of [
    ["rate limited", () => Promise.resolve(respond(429, { error: "rate limit exceeded" }))],
    ["server error", () => Promise.resolve(respond(502))],
    ["network down", () => Promise.reject(new TypeError("Failed to fetch"))],
  ] as const) {
    it(`keeps the session and reconnects when ${name}`, async () => {
      const fetchMock = vi.fn(reply);
      vi.stubGlobal("fetch", fetchMock);
      await expect(useAuthStore.getState().fetchMe()).resolves.toBeUndefined();
      expect(useAuthStore.getState()).toMatchObject({ user: me, loading: false, reconnecting: true });
      expect(hasSession()).toBe(true);

      // The retry succeeds once the server is back.
      fetchMock.mockImplementation(() => Promise.resolve(respond(200, me)));
      await vi.advanceTimersByTimeAsync(reconnectDelay(0) * 1.25);
      expect(useAuthStore.getState()).toMatchObject({ user: me, reconnecting: false });
    });
  }

  it("keeps the session when the refresh behind /auth/me is unavailable", async () => {
    vi.stubGlobal("fetch", vi.fn()
      .mockResolvedValueOnce(respond(401)) // access token expired
      .mockResolvedValueOnce(respond(503)) // refresh could not be answered
      .mockResolvedValue(respond(503)));
    await useAuthStore.getState().fetchMe();
    expect(useAuthStore.getState()).toMatchObject({ user: me, reconnecting: true });
    expect(hasSession()).toBe(true);
  });

  it("bootstrapping during an outage reconnects instead of signing out", async () => {
    useAuthStore.setState({ user: null, loading: true });
    setAccessToken(null);
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(respond(503))));
    await useAuthStore.getState().fetchMe();
    expect(useAuthStore.getState()).toMatchObject({ user: null, loading: false, reconnecting: true });
    expect(hasSession()).toBe(true);
  });

  for (const status of [401, 403]) {
    it(`signs out on a definitive ${status}`, async () => {
      vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(respond(status))));
      await useAuthStore.getState().fetchMe();
      expect(useAuthStore.getState()).toMatchObject({ user: null, reconnecting: false });
      expect(hasSession()).toBe(false);
    });
  }

  it("backs off exponentially up to a cap", () => {
    expect([0, 1, 2, 3].map(reconnectDelay)).toEqual([1000, 2000, 4000, 8000]);
    expect(reconnectDelay(20)).toBe(30_000);
  });
});
