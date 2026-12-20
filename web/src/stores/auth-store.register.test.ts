import { describe, it, expect, vi, beforeEach } from "vitest";

const post = vi.fn();
const setAccessToken = vi.fn();
const setSessionHint = vi.fn();

vi.mock("@/lib/api", () => ({
  api: { post: (...args: unknown[]) => post(...args), get: vi.fn() },
  ApiError: class ApiError extends Error {},
  setAccessToken: (t: string | null) => setAccessToken(t),
  getAccessToken: () => null,
  setSessionHint: (on: boolean) => setSessionHint(on),
  hasSession: () => false,
  onSessionExpired: vi.fn(),
  API_BASE: "http://localhost:8080/api/v1",
}));

import { useAuthStore } from "./auth-store";

describe("auth-store register", () => {
  beforeEach(() => {
    post.mockReset();
    setAccessToken.mockReset();
    setSessionHint.mockReset();
    useAuthStore.setState({ user: null, loading: false });
  });

  it("does not start a session when verification is required", async () => {
    post.mockResolvedValue({
      user: { id: "u1", email: "a@b.co" },
      tokens: null,
      verification_required: true,
      message: "check your inbox",
    });

    const result = await useAuthStore.getState().register("a@b.co", "pw", "A");

    expect(result).toEqual({ verificationRequired: true, message: "check your inbox" });
    expect(setAccessToken).not.toHaveBeenCalled();
    expect(setSessionHint).not.toHaveBeenCalled();
    expect(useAuthStore.getState().user).toBeNull();
  });

  it("starts a session when tokens are issued", async () => {
    post.mockResolvedValue({
      user: { id: "u1", email: "a@b.co" },
      tokens: { access_token: "at" },
      verification_required: false,
    });

    const result = await useAuthStore.getState().register("a@b.co", "pw", "A");

    expect(result.verificationRequired).toBe(false);
    expect(setAccessToken).toHaveBeenCalledWith("at");
    expect(setSessionHint).toHaveBeenCalledWith(true);
    expect(useAuthStore.getState().user?.id).toBe("u1");
  });
});
