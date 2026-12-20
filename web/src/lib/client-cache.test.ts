import { describe, it, expect, vi, afterEach } from "vitest";
import { clearClientCaches } from "./client-cache";

describe("clearClientCaches", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    delete (navigator as any).serviceWorker;
  });

  it("deletes every Cache Storage entry and messages the service worker", async () => {
    const deleted: string[] = [];
    vi.stubGlobal("caches", {
      keys: vi.fn(async () => ["burnerbyte-v3", "burnerbyte-v4"]),
      delete: vi.fn(async (k: string) => {
        deleted.push(k);
        return true;
      }),
    });
    const postMessage = vi.fn();
    Object.defineProperty(navigator, "serviceWorker", {
      value: { controller: { postMessage } },
      configurable: true,
    });

    await clearClientCaches();

    expect(deleted).toEqual(["burnerbyte-v3", "burnerbyte-v4"]);
    expect(postMessage).toHaveBeenCalledWith({ type: "CLEAR_CACHES" });
  });

  it("does not throw when Cache Storage and service workers are unavailable", async () => {
    vi.stubGlobal("caches", undefined);
    await expect(clearClientCaches()).resolves.toBeUndefined();
  });

  it("does not throw when Cache Storage rejects", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.stubGlobal("caches", { keys: vi.fn(async () => { throw new Error("SecurityError"); }) });
    await expect(clearClientCaches()).resolves.toBeUndefined();
    expect(warn).toHaveBeenCalled();
    warn.mockRestore();
  });
});
