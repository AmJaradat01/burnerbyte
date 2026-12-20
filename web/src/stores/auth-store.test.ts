import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { useAuthStore } from "./auth-store";
import { setSessionHint, hasSession } from "@/lib/api";
import type { User } from "@/types";

describe("auth store logout", () => {
  let replace: ReturnType<typeof vi.fn>;
  const originalLocation = window.location;

  beforeEach(() => {
    replace = vi.fn();
    vi.stubGlobal("fetch", vi.fn(async () => new Response(null, { status: 204 })));
    vi.stubGlobal("caches", { keys: vi.fn(async () => ["burnerbyte-v4"]), delete: vi.fn(async () => true) });
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...originalLocation, origin: "http://localhost:3000", replace },
    });
    useAuthStore.setState({ user: { id: "u1" } as User, loading: false });
    setSessionHint(true);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    Object.defineProperty(window, "location", { configurable: true, value: originalLocation });
  });

  it("clears the session and caches, then reloads at /login without a history entry", async () => {
    await useAuthStore.getState().logout();
    expect(useAuthStore.getState().user).toBeNull();
    expect(hasSession()).toBe(false);
    expect((caches as unknown as { delete: ReturnType<typeof vi.fn> }).delete).toHaveBeenCalledWith("burnerbyte-v4");
    expect(replace).toHaveBeenCalledWith("http://localhost:3000/login");
  });

  it("returns to a validated in-app path", async () => {
    await useAuthStore.getState().logout({ redirectTo: "/invite?token=abc" });
    expect(replace).toHaveBeenCalledWith("http://localhost:3000/invite?token=abc");
  });

  it("refuses an off-site redirect target", async () => {
    await useAuthStore.getState().logout({ redirectTo: "//evil.example/x" });
    expect(replace).toHaveBeenCalledWith("http://localhost:3000/");
  });
});
