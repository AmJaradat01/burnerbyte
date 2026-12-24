import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { HistorySentinel, SENTINEL_KEY, type LeaveRequest } from "./history-sentinel";

// jsdom fires popstate asynchronously after history.back()/go(), as browsers do.
function nextPopState(): Promise<PopStateEvent> {
  return new Promise((resolve) => window.addEventListener("popstate", (e) => resolve(e), { once: true }));
}
const settle = () => new Promise((r) => setTimeout(r, 30));

describe("HistorySentinel", () => {
  let routerSaw: string[];
  const router = () => routerSaw.push(window.location.pathname + window.location.search);
  let requests: LeaveRequest[];
  let sentinel: HistorySentinel;

  beforeEach(async () => {
    window.history.replaceState({ page: "previous" }, "", "/domains");
    window.history.pushState({ page: "settings" }, "", "/settings?section=general");
    routerSaw = [];
    requests = [];
    // Stands in for the router's own listener: registered first, bubble phase.
    window.addEventListener("popstate", router);
    sentinel = new HistorySentinel(window, (r) => requests.push(r));
    sentinel.start();
  });

  afterEach(() => {
    sentinel.stop();
    window.removeEventListener("popstate", router);
  });

  it("does nothing until armed: Back goes straight to the router", async () => {
    const pop = nextPopState();
    window.history.back();
    await pop;
    expect(requests).toHaveLength(0);
    expect(routerSaw).toEqual(["/domains"]);
  });

  it("arms by pushing one entry for the same URL that keeps the existing state", async () => {
    const before = window.history.length;
    await sentinel.arm();
    await sentinel.arm(); // only once
    expect(window.history.length).toBe(before + 1);
    expect(window.location.pathname + window.location.search).toBe("/settings?section=general");
    expect(window.history.state).toEqual({ page: "settings", [SENTINEL_KEY]: true });
    expect(sentinel.isArmed).toBe(true);
  });

  it("holds Back while armed and asks; the router never sees the step", async () => {
    await sentinel.arm();
    window.history.back();
    await settle();
    expect(requests).toHaveLength(1);
    expect(routerSaw).toEqual([]);
    expect(window.location.pathname + window.location.search).toBe("/settings?section=general");
    expect(sentinel.isArmed).toBe(false);
  });

  it("stay puts the sentinel back so the next Back is held too", async () => {
    await sentinel.arm();
    window.history.back();
    await settle();
    requests[0].stay();
    await settle();
    expect(sentinel.isArmed).toBe(true);
    expect(window.history.state[SENTINEL_KEY]).toBe(true);

    window.history.back();
    await settle();
    expect(requests).toHaveLength(2);
    expect(routerSaw).toEqual([]);
  });

  it("proceed takes the step the user asked for, through the router", async () => {
    await sentinel.arm();
    window.history.back();
    await settle();
    requests[0].proceed();
    await settle();
    expect(routerSaw).toEqual(["/domains"]);
    expect(window.location.pathname).toBe("/domains");
  });

  it("disarm removes the sentinel without the router noticing", async () => {
    const before = window.history.length;
    await sentinel.arm();
    await sentinel.disarm();
    expect(sentinel.isArmed).toBe(false);
    expect(window.history.state).toEqual({ page: "settings" });
    expect(routerSaw).toEqual([]);
    expect(requests).toEqual([]);
    // Back now leaves normally: history is as it was before arming.
    window.history.back();
    await settle();
    expect(routerSaw).toEqual(["/domains"]);
    expect(window.history.length).toBe(before + 1); // the forward entry is the old sentinel
  });

  it("disarm is a no-op when not armed", async () => {
    await sentinel.disarm();
    await settle();
    expect(window.location.pathname).toBe("/settings");
    expect(routerSaw).toEqual([]);
  });

  it("arm and disarm in quick succession run in order", async () => {
    void sentinel.arm();
    void sentinel.disarm();
    await sentinel.arm();
    expect(sentinel.isArmed).toBe(true);
    expect(window.history.state[SENTINEL_KEY]).toBe(true);
    window.history.back();
    await settle();
    expect(requests).toHaveLength(1);
  });

  it("removes a sentinel left behind by a reload on start", async () => {
    await sentinel.arm();
    sentinel.stop();
    // A reload keeps the current history entry (the sentinel) and its state.
    const reloaded = new HistorySentinel(window, (r) => requests.push(r));
    reloaded.start();
    await settle();
    expect(window.history.state).toEqual({ page: "settings" });
    expect(routerSaw).toEqual([]);
    reloaded.stop();
  });

  it("a jump of several entries is held; proceed lets the router show where the browser went", async () => {
    window.history.pushState({ page: "settings-sso" }, "", "/settings?section=sso");
    await sentinel.arm();
    window.history.go(-3); // sentinel -> sso -> general -> domains
    await settle();
    expect(requests).toHaveLength(1);
    expect(routerSaw).toEqual([]);
    requests[0].proceed();
    await settle();
    expect(routerSaw).toEqual(["/domains"]);
  });

  it("without the Navigation API, stay after a jump puts the page's URL back on top", async () => {
    await sentinel.arm();
    window.history.go(-2);
    await settle();
    requests[0].stay();
    await settle();
    expect(window.location.pathname + window.location.search).toBe("/settings?section=general");
    expect(window.history.state).toEqual({ page: "settings", [SENTINEL_KEY]: true });
    expect(sentinel.isArmed).toBe(true);
    expect(routerSaw).toEqual([]);
  });

  it("with the Navigation API, stay after a jump returns to the sentinel itself", async () => {
    // Model entry indexes: domains 0, general 1, sentinel 2.
    let fake = 1;
    Object.defineProperty(window, "navigation", {
      configurable: true,
      value: { get currentEntry() { return { index: fake }; } },
    });
    try {
      fake = 2;
      await sentinel.arm();
      const go = vi.spyOn(window.history, "go");
      fake = 0;
      window.history.go(-2);
      await settle();
      requests[0].stay();
      await settle();
      expect(go).toHaveBeenLastCalledWith(2);
      expect(sentinel.isArmed).toBe(true);
      expect(routerSaw).toEqual([]);
      go.mockRestore();
    } finally {
      delete (window as unknown as { navigation?: unknown }).navigation;
    }
  });

  it("stop removes the listener", async () => {
    await sentinel.arm();
    sentinel.stop();
    window.history.back();
    await settle();
    expect(requests).toHaveLength(0);
    expect(routerSaw).toEqual(["/settings?section=general"]);
  });
});
