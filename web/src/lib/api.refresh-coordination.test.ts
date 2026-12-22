import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";

type ApiModule = typeof import("./api");

/** A fresh copy of the api module: each one behaves like a separate tab
 *  (own in-memory token and in-tab single flight) sharing localStorage. */
async function openTab(): Promise<ApiModule> {
  vi.resetModules();
  return import("./api");
}

/** /auth/refresh that takes a while and records how many run at once, the
 *  way the server sees two tabs presenting the same cookie together. */
function slowRefreshServer(status = 200) {
  const state = { inFlight: 0, maxInFlight: 0, calls: 0 };
  const fetchMock = vi.fn(async (url: string) => {
    if (!String(url).includes("/auth/refresh")) throw new Error(`unexpected ${url}`);
    state.calls++;
    state.inFlight++;
    state.maxInFlight = Math.max(state.maxInFlight, state.inFlight);
    await new Promise((r) => setTimeout(r, 40));
    state.inFlight--;
    return {
      ok: status >= 200 && status < 300,
      status,
      json: async () => ({ access_token: `at-${state.calls}` }),
      headers: { get: () => null },
    } as unknown as Response;
  });
  vi.stubGlobal("fetch", fetchMock);
  return state;
}

/** Minimal Web Locks: exclusive, FIFO, shared by every "tab". */
function fakeLocks() {
  let tail: Promise<unknown> = Promise.resolve();
  return {
    request: (_name: string, _opts: unknown, cb: () => Promise<unknown>) => {
      const run = tail.then(() => cb());
      tail = run.catch(() => undefined);
      return run;
    },
  };
}

describe("cross-tab refresh single flight", () => {
  beforeEach(() => {
    localStorage.clear();
    localStorage.setItem("bb_has_session", "1");
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    Reflect.deleteProperty(navigator, "locks");
  });

  it("serialises refreshes from several tabs with the Web Locks API", async () => {
    Object.defineProperty(navigator, "locks", { value: fakeLocks(), configurable: true });
    const server = slowRefreshServer();
    const tabs = [await openTab(), await openTab(), await openTab()];
    const outcomes = await Promise.all(tabs.map((t) => t.tryRefresh()));
    expect(outcomes).toEqual(["refreshed", "refreshed", "refreshed"]);
    expect(server.maxInFlight).toBe(1);
    // Each tab holds its own token.
    expect(new Set(tabs.map((t) => t.getAccessToken())).size).toBe(3);
  });

  it("serialises refreshes with the localStorage lease when Web Locks is missing", async () => {
    expect((navigator as Navigator & { locks?: unknown }).locks).toBeUndefined();
    const server = slowRefreshServer();
    const [a, b] = [await openTab(), await openTab()];
    const outcomes = await Promise.all([a.tryRefresh(), b.tryRefresh()]);
    expect(outcomes).toEqual(["refreshed", "refreshed"]);
    expect(server.maxInFlight).toBe(1);
    expect(localStorage.getItem("bb_refresh_lock")).toBeNull(); // released
  });

  it("takes over a lease left behind by a tab that closed mid-refresh", async () => {
    localStorage.setItem("bb_refresh_lock", JSON.stringify({ owner: "gone", exp: Date.now() - 1 }));
    slowRefreshServer();
    const tab = await openTab();
    await expect(tab.tryRefresh()).resolves.toBe("refreshed");
  });

  it("shares one attempt between concurrent callers in the same tab", async () => {
    const server = slowRefreshServer();
    const tab = await openTab();
    await Promise.all([tab.tryRefresh(), tab.tryRefresh(), tab.tryRefresh()]);
    expect(server.calls).toBe(1);
  });
});

describe("refresh failures that are not a sign-out", () => {
  beforeEach(() => {
    localStorage.clear();
    localStorage.setItem("bb_has_session", "1");
    window.history.pushState({}, "", "/inboxes");
  });
  afterEach(() => vi.unstubAllGlobals());

  for (const status of [429, 500, 503]) {
    it(`keeps the session when the refresh answers ${status}`, async () => {
      const tab = await openTab();
      const expired = vi.fn();
      tab.onSessionExpired(expired);
      // Every refresh answers `status`; the request itself, sent without a
      // token while the refresh is unavailable, is refused.
      const fetchMock = vi.fn((url: string) =>
        Promise.resolve(
          url.includes("/auth/refresh")
            ? { ok: false, status, json: async () => ({ error: "rate limit exceeded" }), headers: { get: () => null } }
            : { ok: false, status: 401, json: async () => ({}), headers: { get: () => null } },
        ),
      );
      vi.stubGlobal("fetch", fetchMock);

      const err = (await tab.api.get("/auth/me").catch((e: unknown) => e)) as InstanceType<ApiModule["ApiError"]>;
      expect(err).toBeInstanceOf(tab.ApiError);
      expect(tab.isTransientError(err)).toBe(true);
      expect(expired).not.toHaveBeenCalled();
      expect(tab.hasSession()).toBe(true);
    });
  }

  it("still signs out when the refresh is refused", async () => {
    const tab = await openTab();
    const expired = vi.fn();
    tab.onSessionExpired(expired);
    vi.stubGlobal("fetch", vi.fn()
      .mockResolvedValueOnce({ ok: false, status: 401, json: async () => ({}), headers: { get: () => null } })
      .mockResolvedValueOnce({ ok: false, status: 401, json: async () => ({}), headers: { get: () => null } }));
    const err = (await tab.api.get("/auth/me").catch((e: unknown) => e)) as InstanceType<ApiModule["ApiError"]>;
    expect(err.status).toBe(401);
    expect(tab.isTransientError(err)).toBe(false);
    expect(expired).toHaveBeenCalledOnce();
    expect(tab.hasSession()).toBe(false);
  });

  it("reports a network failure as a transient ApiError", async () => {
    const tab = await openTab();
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("Failed to fetch")));
    const err = (await tab.api.get("/auth/me").catch((e: unknown) => e)) as InstanceType<ApiModule["ApiError"]>;
    expect(err).toBeInstanceOf(tab.ApiError);
    expect(err.status).toBe(0);
    expect(tab.isTransientError(err)).toBe(true);
    expect(tab.hasSession()).toBe(true);
  });
});
