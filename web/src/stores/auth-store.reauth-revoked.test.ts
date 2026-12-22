import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { useAuthStore, REAUTH_REVOKED_NOTICE } from "./auth-store";
import { api, getAccessToken, setAccessToken, setSessionHint } from "@/lib/api";
import type { User } from "@/types";

// A password re-verification refused with 401 session_revoked_reauth signs
// the user out with a notice for the sign-in page.

function respond(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

describe("auth store: signed out for repeated wrong passwords", () => {
  beforeEach(() => {
    vi.stubGlobal("caches", { keys: vi.fn(async () => []), delete: vi.fn(async () => true) });
    useAuthStore.setState({ user: { id: "u1" } as User, loading: false, reconnecting: false, signedOutNotice: null });
    setAccessToken("live");
    setSessionHint(true);
  });
  afterEach(() => vi.unstubAllGlobals());

  it("drops the user and leaves the notice", async () => {
    const fetchMock = vi.fn(async () => respond(401, { error: "signed out", code: "session_revoked_reauth" }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(api.del("/auth/me", { password: "wrong" })).rejects.toMatchObject({ status: 401 });
    const state = useAuthStore.getState();
    expect(state.user).toBeNull();
    expect(state.signedOutNotice).toBe(REAUTH_REVOKED_NOTICE);
    expect(getAccessToken()).toBeNull();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("does not set the notice for an ordinary expiry", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => respond(401, { error: "unauthorized" })));
    await expect(api.get("/inboxes")).rejects.toMatchObject({ status: 401 });
    expect(useAuthStore.getState().user).toBeNull();
    expect(useAuthStore.getState().signedOutNotice).toBeNull();
  });

  it("clears the notice on the next sign-in", async () => {
    useAuthStore.setState({ user: null, signedOutNotice: REAUTH_REVOKED_NOTICE });
    vi.stubGlobal("fetch", vi.fn(async () => respond(200, { user: { id: "u1" }, tokens: { access_token: "at" } })));
    await useAuthStore.getState().login("a@example.com", "pw");
    expect(useAuthStore.getState().signedOutNotice).toBeNull();
    useAuthStore.getState().clearSignedOutNotice();
  });
});
