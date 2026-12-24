import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { api, setAccessToken, getAccessToken, setSessionHint, hasSession, ApiError, isCredentialEndpoint, onSessionExpired, isSessionRevokedReauth } from "./api";

type MockResp = { status?: number; ok?: boolean; json?: unknown };

function mockFetchSequence(responses: MockResp[]) {
  const fn = vi.fn();
  for (const r of responses) {
    const status = r.status ?? 200;
    fn.mockResolvedValueOnce({
      ok: r.ok ?? (status >= 200 && status < 300),
      status,
      json: async () => r.json ?? {},
      headers: { get: () => null },
    } as unknown as Response);
  }
  vi.stubGlobal("fetch", fn);
  return fn;
}

const authHeader = (call: unknown[]) =>
  ((call[1] as RequestInit).headers as Record<string, string>).Authorization;
const bodyOf = (call: unknown[]) => JSON.parse((call[1] as RequestInit).body as string);
const credentialsOf = (call: unknown[]) => (call[1] as RequestInit).credentials;

describe("api request / token refresh", () => {
  beforeEach(() => {
    setAccessToken(null);
    localStorage.clear();
    // Default to a non-public path so the failure case would attempt a redirect.
    window.history.pushState({}, "", "/inboxes");
  });
  afterEach(() => vi.unstubAllGlobals());

  it("sends the bearer token and returns parsed JSON", async () => {
    setAccessToken("tok-123");
    const fetchMock = mockFetchSequence([{ json: { ok: true } }]);
    const out = await api.get<{ ok: boolean }>("/me");
    expect(out).toEqual({ ok: true });
    expect(authHeader(fetchMock.mock.calls[0])).toBe("Bearer tok-123");
  });

  it("refreshes via the httpOnly cookie and retries once on 401", async () => {
    setAccessToken("expired");
    setSessionHint(true);
    const fetchMock = mockFetchSequence([
      { status: 401 }, // initial request rejected
      { json: { access_token: "new-at" } }, // /auth/refresh (cookie mode: no refresh_token in body)
      { json: { data: 42 } }, // retried request
    ]);
    const out = await api.get<{ data: number }>("/data");
    expect(out).toEqual({ data: 42 });
    expect(getAccessToken()).toBe("new-at");
    expect(fetchMock).toHaveBeenCalledTimes(3);
    // The refresh call must carry the cookie and ask for cookie mode.
    const refreshCall = fetchMock.mock.calls[1];
    expect(refreshCall[0]).toContain("/auth/refresh");
    expect(credentialsOf(refreshCall)).toBe("include");
    expect(bodyOf(refreshCall)).toEqual({ use_cookie: true });
    expect(authHeader(fetchMock.mock.calls[2])).toBe("Bearer new-at");
  });

  it("migrates a legacy localStorage refresh token into cookie mode", async () => {
    setAccessToken("expired");
    localStorage.setItem("refresh_token", "rt-legacy"); // pre-cookie deploy
    const fetchMock = mockFetchSequence([
      { status: 401 },
      { json: { access_token: "new-at" } },
      { json: { ok: true } },
    ]);
    await api.get("/data");
    // The stored token is handed in once, with the cookie opt-in…
    expect(bodyOf(fetchMock.mock.calls[1])).toEqual({ refresh_token: "rt-legacy", use_cookie: true });
    // …and never persists again: the rotated token lives in the cookie now.
    expect(localStorage.getItem("refresh_token")).toBeNull();
    expect(hasSession()).toBe(true);
  });

  it("bootstraps from the session hint on reload (no in-memory token)", async () => {
    // Hard refresh: the access token is gone, the cookie + hint persist.
    setAccessToken(null);
    setSessionHint(true);
    const fetchMock = mockFetchSequence([
      { json: { access_token: "boot-at" } },
      { json: { user: "x" } },
    ]);
    const out = await api.get<{ user: string }>("/auth/me");
    expect(out).toEqual({ user: "x" });
    expect(getAccessToken()).toBe("boot-at");
    // The refresh goes first, so the request is never sent without a token
    // (an expected 401 the browser would log on every page load).
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock.mock.calls[0][0]).toContain("/auth/refresh");
    expect(authHeader(fetchMock.mock.calls[1])).toBe("Bearer boot-at");
  });

  it("signs out after one refused refresh when bootstrapping", async () => {
    setAccessToken(null);
    setSessionHint(true);
    window.history.pushState({}, "", "/login"); // public path -> no navigation attempt
    const expired = vi.fn();
    const off = onSessionExpired(expired);
    const fetchMock = mockFetchSequence([
      { status: 401 }, // refresh refused: the session is gone
      { status: 401 }, // the request itself, now without a session hint
    ]);
    await expect(api.get("/auth/me")).rejects.toMatchObject({ status: 401 });
    expect(fetchMock).toHaveBeenCalledTimes(2); // no second refresh
    expect(fetchMock.mock.calls[0][0]).toContain("/auth/refresh");
    expect(hasSession()).toBe(false);
    expect(expired).toHaveBeenCalledOnce();
    off();
  });

  it("does not refresh first for a credential endpoint", async () => {
    setAccessToken(null);
    setSessionHint(true);
    const fetchMock = mockFetchSequence([{ json: { access_token: "a" } }]);
    await api.post("/auth/login", { email: "a@example.com", password: "x" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock.mock.calls[0][0]).toContain("/auth/login");
  });

  it("does not attempt a refresh without any session signal", async () => {
    setAccessToken("expired"); // no hint, no legacy token
    window.history.pushState({}, "", "/login"); // public path -> no navigation attempt
    const fetchMock = mockFetchSequence([{ status: 401 }]);
    await expect(api.get("/data")).rejects.toBeInstanceOf(ApiError);
    expect(fetchMock).toHaveBeenCalledTimes(1); // no network refresh fired
    expect(getAccessToken()).toBeNull();
    expect(hasSession()).toBe(false);
  });

  it("clears all session state when the cookie refresh fails", async () => {
    setAccessToken("expired");
    setSessionHint(true);
    localStorage.setItem("refresh_token", "rt-dead");
    window.history.pushState({}, "", "/login"); // public path -> no navigation attempt
    mockFetchSequence([
      { status: 401 }, // initial request
      { status: 401 }, // refresh rejected (session revoked server-side)
    ]);
    await expect(api.get("/data")).rejects.toBeInstanceOf(ApiError);
    expect(getAccessToken()).toBeNull();
    expect(localStorage.getItem("refresh_token")).toBeNull();
    expect(hasSession()).toBe(false);
  });

  it("surfaces non-401 errors as ApiError without refreshing", async () => {
    setAccessToken("tok");
    const fetchMock = mockFetchSequence([{ status: 400, json: { error: "bad input" } }]);
    await expect(api.get("/data")).rejects.toMatchObject({ status: 400, message: "bad input" });
    expect(fetchMock).toHaveBeenCalledTimes(1); // no refresh attempt
  });

  it("attaches credentials only to auth and setup endpoints", async () => {
    setAccessToken("tok");
    const fetchMock = mockFetchSequence([{ json: {} }, { json: {} }]);
    await api.get("/inboxes");
    await api.get("/auth/sessions");
    expect(credentialsOf(fetchMock.mock.calls[0])).toBeUndefined();
    expect(credentialsOf(fetchMock.mock.calls[1])).toBe("include");
  });
});

describe("credential endpoints", () => {
  beforeEach(() => {
    setAccessToken(null);
    localStorage.clear();
    window.history.pushState({}, "", "/login");
  });
  afterEach(() => vi.unstubAllGlobals());

  it("classifies credential-exchange endpoints", () => {
    for (const p of [
      "/auth/login",
      "/auth/login/resolve",
      "/auth/login/pending-sessions",
      "/auth/sso/exchange",
      "/auth/register",
      "/auth/refresh",
      "/auth/logout",
      "/auth/forgot-password",
      "/auth/reset-password",
      "/auth/verify-email",
      "/auth/verify-email/abc123",
      "/auth/login?x=1",
    ]) {
      expect(isCredentialEndpoint(p), p).toBe(true);
    }
    for (const p of ["/auth/me", "/auth/sessions", "/auth/me/password", "/auth/loginx", "/inboxes", "/auth/sso-status"]) {
      expect(isCredentialEndpoint(p), p).toBe(false);
    }
  });

  it("surfaces the server message for a wrong password instead of 'session expired'", async () => {
    // A stale session hint must not turn a failed login into a refresh attempt.
    setSessionHint(true);
    const expired = vi.fn();
    const off = onSessionExpired(expired);
    const fetchMock = mockFetchSequence([{ status: 401, json: { error: "invalid email or password" } }]);

    await expect(api.post("/auth/login", { email: "a@b.c", password: "nope" })).rejects.toMatchObject({
      status: 401,
      message: "invalid email or password",
    });
    expect(fetchMock).toHaveBeenCalledTimes(1); // no /auth/refresh
    expect(expired).not.toHaveBeenCalled();
    expect(hasSession()).toBe(true); // session state untouched
    off();
  });

  it.each([
    ["/auth/login/resolve", "invalid or expired pending token"],
    ["/auth/sso/exchange", "invalid or expired code"],
    ["/auth/reset-password", "invalid or expired token"],
    ["/auth/verify-email/tok", "invalid verification token"],
  ])("does not refresh on 401 from %s", async (path, msg) => {
    setSessionHint(true);
    const fetchMock = mockFetchSequence([{ status: 401, json: { error: msg } }]);
    await expect(api.post(path, {})).rejects.toMatchObject({ status: 401, message: msg });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("notifies session-expired listeners instead of hard-navigating", async () => {
    window.history.pushState({}, "", "/inboxes");
    setAccessToken("expired");
    setSessionHint(true);
    const expired = vi.fn();
    const off = onSessionExpired(expired);
    mockFetchSequence([{ status: 401 }, { status: 401 }]);
    await expect(api.get("/inboxes")).rejects.toMatchObject({ status: 401, message: "session expired" });
    expect(expired).toHaveBeenCalledTimes(1);
    expect(window.location.pathname).toBe("/inboxes"); // routing is the app shell's job
    off();
  });

  it("ends the session at once on session_revoked_reauth, without trying a refresh", async () => {
    setAccessToken("live");
    setSessionHint(true);
    const ended = vi.fn();
    const off = onSessionExpired(ended);
    const msg = "too many incorrect passwords: this session has been signed out";
    const fetchMock = mockFetchSequence([{ status: 401, json: { error: msg, code: "session_revoked_reauth" } }]);
    const err = await api.put("/auth/me/password", { current_password: "x" }).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 401, message: msg });
    expect(isSessionRevokedReauth(err)).toBe(true);
    // No /auth/refresh: the sign-in is revoked, refreshing cannot revive it.
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(ended).toHaveBeenCalledWith("reauth_revoked");
    expect(getAccessToken()).toBeNull();
    expect(hasSession()).toBe(false);
    off();
  });

  it("reports an ordinary expiry with the 'expired' reason", async () => {
    setAccessToken("expired");
    setSessionHint(true);
    const ended = vi.fn();
    const off = onSessionExpired(ended);
    mockFetchSequence([{ status: 401 }, { status: 401 }]);
    const err = await api.get("/inboxes").catch((e) => e);
    expect(ended).toHaveBeenCalledWith("expired");
    expect(isSessionRevokedReauth(err)).toBe(false);
    off();
  });

  it("does not treat other 401 or lockout answers as a reauth sign-out", () => {
    expect(isSessionRevokedReauth(new ApiError("locked", 423, { code: "locked" }))).toBe(false);
    expect(isSessionRevokedReauth(new ApiError("x", 401, { code: "other" }))).toBe(false);
    expect(isSessionRevokedReauth(new Error("x"))).toBe(false);
  });
});

describe("api error messages", () => {
  beforeEach(() => {
    setAccessToken("tok");
    window.history.pushState({}, "", "/settings");
  });
  afterEach(() => vi.unstubAllGlobals());

  it("words a 409 concurrent_changes for the user and keeps the body", async () => {
    mockFetchSequence([{ status: 409, json: { error: "the data being changed kept changing while the operation ran; try again", code: "concurrent_changes" } }]);
    const err = await api.del("/orgs/o1/teams/t1").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).status).toBe(409);
    expect((err as ApiError).message).toBe("Someone else changed this at the same time; try again.");
    expect((err as ApiError).data).toMatchObject({ code: "concurrent_changes" });
  });

  it("keeps the server's message for the last-owner and last-lead 409s", async () => {
    for (const msg of ["cannot deactivate the last owner", "cannot deactivate the last lead of Platform: make another member lead of that team first"]) {
      mockFetchSequence([{ status: 409, json: { error: msg } }]);
      await expect(api.post("/orgs/o1/members/u1/deactivate")).rejects.toThrow(msg);
    }
  });
});


describe("api.getConditional", () => {
  beforeEach(() => {
    setAccessToken("tok");
    window.history.pushState({}, "", "/settings");
  });
  afterEach(() => vi.unstubAllGlobals());

  const respond = (status: number, json: unknown, etag: string | null) => ({
    ok: status >= 200 && status < 300,
    status,
    json: async () => json,
    headers: { get: (h: string) => (h.toLowerCase() === "etag" ? etag : null) },
  }) as unknown as Response;

  it("returns the body with its ETag, then sends it back and reports a 304 as unchanged", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(respond(200, { n: 1 }, '"v1"'))
      .mockResolvedValueOnce(respond(304, {}, '"v1"'));
    vi.stubGlobal("fetch", fetchMock);

    const first = await api.getConditional<{ n: number }>("/admin/storage/migrations/m1");
    expect(first).toEqual({ modified: true, data: { n: 1 }, etag: '"v1"' });
    const init0 = fetchMock.mock.calls[0][1] as RequestInit;
    expect((init0.headers as Record<string, string>)["If-None-Match"]).toBeUndefined();
    expect(init0.cache).toBe("no-store");

    const second = await api.getConditional<{ n: number }>("/admin/storage/migrations/m1", '"v1"');
    expect(second).toEqual({ modified: false });
    expect(((fetchMock.mock.calls[1][1] as RequestInit).headers as Record<string, string>)["If-None-Match"]).toBe('"v1"');
  });

  it("still throws server errors", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(respond(404, { error: "not found" }, null)));
    await expect(api.getConditional("/admin/storage/migrations/gone", '"v1"')).rejects.toBeInstanceOf(ApiError);
  });
});
