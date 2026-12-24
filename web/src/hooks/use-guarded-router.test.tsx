import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHook } from "@testing-library/react";

const nav = vi.hoisted(() => ({
  push: vi.fn(), replace: vi.fn(), back: vi.fn(), forward: vi.fn(), refresh: vi.fn(), prefetch: vi.fn(),
}));
vi.mock("next/navigation", () => ({ useRouter: () => nav }));

import { useGuardedRouter } from "./use-guarded-router";
import { guardNavigation, setNavigationGuard, type NavigationGuard } from "@/lib/navigation-guard";

describe("guardNavigation", () => {
  it("runs straight away with no guard registered", () => {
    const proceed = vi.fn();
    guardNavigation(proceed);
    expect(proceed).toHaveBeenCalledOnce();
  });

  it("hands the navigation to the registered guard, which decides", () => {
    const held: Array<() => void> = [];
    const off = setNavigationGuard((proceed) => held.push(proceed));
    const proceed = vi.fn();
    guardNavigation(proceed);
    expect(proceed).not.toHaveBeenCalled();
    held[0]();
    expect(proceed).toHaveBeenCalledOnce();
    off();
  });

  it("only the guard that registered can remove itself", () => {
    const first: NavigationGuard = vi.fn();
    const second: NavigationGuard = vi.fn();
    const offFirst = setNavigationGuard(first);
    const offSecond = setNavigationGuard(second);
    offFirst(); // stale: the second page's guard stays
    guardNavigation(() => {});
    expect(second).toHaveBeenCalledOnce();
    offSecond();
    const proceed = vi.fn();
    guardNavigation(proceed);
    expect(proceed).toHaveBeenCalledOnce();
  });
});

describe("useGuardedRouter", () => {
  beforeEach(() => Object.values(nav).forEach((f) => f.mockReset()));

  it("passes navigation through unchanged when nothing guards it", () => {
    const { result } = renderHook(() => useGuardedRouter());
    result.current.push("/domains");
    result.current.replace("/teams", { scroll: false });
    result.current.back();
    result.current.forward();
    expect(nav.push).toHaveBeenCalledWith("/domains");
    expect(nav.replace).toHaveBeenCalledWith("/teams", { scroll: false });
    expect(nav.back).toHaveBeenCalledOnce();
    expect(nav.forward).toHaveBeenCalledOnce();
  });

  it("holds push, replace, back and forward until the guard lets them go", () => {
    const held: Array<() => void> = [];
    const off = setNavigationGuard((proceed) => held.push(proceed));
    const { result } = renderHook(() => useGuardedRouter());
    result.current.push("/domains");
    result.current.replace("/teams");
    result.current.back();
    result.current.forward();
    expect(nav.push).not.toHaveBeenCalled();
    expect(nav.replace).not.toHaveBeenCalled();
    expect(nav.back).not.toHaveBeenCalled();
    expect(nav.forward).not.toHaveBeenCalled();
    held.forEach((p) => p());
    expect(nav.push).toHaveBeenCalledWith("/domains");
    expect(nav.replace).toHaveBeenCalledWith("/teams");
    expect(nav.back).toHaveBeenCalledOnce();
    expect(nav.forward).toHaveBeenCalledOnce();
    off();
  });

  it("tells the guard about discard and keeps it out of the router's options", () => {
    const guard = vi.fn<NavigationGuard>((proceed) => proceed());
    const off = setNavigationGuard(guard);
    const { result } = renderHook(() => useGuardedRouter());
    result.current.push("/", { discard: true });
    expect(guard).toHaveBeenCalledWith(expect.any(Function), { discard: true });
    expect(nav.push).toHaveBeenCalledWith("/");
    result.current.push("/x", { discard: true, scroll: false });
    expect(nav.push).toHaveBeenLastCalledWith("/x", { scroll: false });
    off();
  });

  it("keeps refresh and prefetch as they are", () => {
    const { result } = renderHook(() => useGuardedRouter());
    expect(result.current.refresh).toBe(nav.refresh);
    expect(result.current.prefetch).toBe(nav.prefetch);
  });
});
