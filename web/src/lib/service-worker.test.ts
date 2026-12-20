/**
 * Exercises public/sw.js in a minimal fake ServiceWorkerGlobalScope. The worker
 * is plain JS served as-is, so it is loaded from disk and evaluated with the
 * globals a real worker would see.
 */
import { describe, it, expect, vi, beforeEach } from "vitest";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

const SOURCE = readFileSync(resolve(__dirname, "../../public/sw.js"), "utf8");
const ORIGIN = "https://app.example.com";

type Listener = (event: unknown) => void;

function loadWorker(opts: { existingCaches?: string[]; network?: (req: Request) => Promise<Response> } = {}) {
  const listeners: Record<string, Listener> = {};
  const stores = new Map<string, Map<string, Response>>();
  for (const k of opts.existingCaches ?? []) stores.set(k, new Map());

  const cacheFor = (name: string) => {
    if (!stores.has(name)) stores.set(name, new Map());
    const m = stores.get(name)!;
    return {
      addAll: vi.fn(async (urls: string[]) => urls.forEach((u) => m.set(new URL(u, ORIGIN).href, new Response(u)))),
      put: vi.fn(async (req: Request, res: Response) => void m.set(req.url, res)),
      match: vi.fn(async (req: Request | string) => m.get(typeof req === "string" ? new URL(req, ORIGIN).href : req.url)),
    };
  };
  const caches = {
    open: vi.fn(async (name: string) => cacheFor(name)),
    keys: vi.fn(async () => [...stores.keys()]),
    delete: vi.fn(async (name: string) => stores.delete(name)),
    match: vi.fn(async (req: Request | string) => {
      const key = typeof req === "string" ? new URL(req, ORIGIN).href : req.url;
      for (const m of stores.values()) if (m.has(key)) return m.get(key);
      return undefined;
    }),
  };
  const fetchMock = vi.fn(opts.network ?? (async () => new Response("net", { status: 200 })));
  const self = {
    location: new URL(ORIGIN + "/sw.js"),
    addEventListener: (type: string, fn: Listener) => void (listeners[type] = fn),
    skipWaiting: vi.fn(async () => {}),
    clients: { claim: vi.fn(async () => {}) },
  };
  new Function("self", "caches", "fetch", SOURCE)(self, caches, fetchMock);

  async function dispatchFetch(url: string, init: { mode?: string; method?: string } = {}) {
    let responded: Promise<Response> | undefined;
    const request = { url, method: init.method ?? "GET", mode: init.mode ?? "cors" } as unknown as Request;
    listeners.fetch({ request, respondWith: (p: Promise<Response>) => (responded = Promise.resolve(p)) });
    return responded ? await responded : undefined;
  }
  async function dispatch(type: string, extra: Record<string, unknown> = {}) {
    const waits: Promise<unknown>[] = [];
    listeners[type]({ ...extra, waitUntil: (p: Promise<unknown>) => waits.push(p) });
    await Promise.all(waits);
  }
  return { listeners, stores, caches, fetchMock, dispatchFetch, dispatch };
}

describe("service worker", () => {
  beforeEach(() => vi.clearAllMocks());

  it("never answers API requests itself, same-origin or not", async () => {
    const w = loadWorker();
    expect(await w.dispatchFetch(`${ORIGIN}/api/v1/inboxes`)).toBeUndefined();
    expect(await w.dispatchFetch(`${ORIGIN}/api/v1/inboxes/abc`)).toBeUndefined();
    expect(await w.dispatchFetch("https://api.example.com/api/v1/inboxes")).toBeUndefined();
    expect(await w.dispatchFetch("https://api.example.com/whatever.js")).toBeUndefined();
    expect(w.caches.open).not.toHaveBeenCalled();
  });

  it("purges every cache from older versions on activate", async () => {
    const w = loadWorker({ existingCaches: ["burnerbyte-v3", "other-cache"] });
    await w.dispatch("install");
    await w.dispatch("activate");
    expect([...w.stores.keys()]).toEqual(["burnerbyte-v4"]);
  });

  it("serves the offline page for navigations when the network is down", async () => {
    const w = loadWorker({ network: async () => Promise.reject(new TypeError("offline")) });
    await w.dispatch("install");
    const res = await w.dispatchFetch(`${ORIGIN}/inboxes/abc`, { mode: "navigate" });
    expect(await res!.text()).toBe("/offline.html");
  });

  it("caches same-origin static assets cache-first", async () => {
    const w = loadWorker({
      network: async () => {
        const res = new Response("js");
        Object.defineProperty(res, "type", { value: "basic" });
        return res;
      },
    });
    const url = `${ORIGIN}/_next/static/chunks/app.js`;
    await w.dispatchFetch(url);
    await new Promise((r) => setTimeout(r, 0));
    await w.dispatchFetch(url);
    expect(w.fetchMock).toHaveBeenCalledTimes(1);
  });

  it("clears all caches on CLEAR_CACHES and restores only the precache", async () => {
    const w = loadWorker({ existingCaches: ["burnerbyte-v4"] });
    w.stores.get("burnerbyte-v4")!.set(`${ORIGIN}/_next/static/x.js`, new Response("x"));
    await w.dispatch("message", { data: { type: "CLEAR_CACHES" } });
    const store = w.stores.get("burnerbyte-v4")!;
    expect(store.has(`${ORIGIN}/_next/static/x.js`)).toBe(false);
    expect(store.has(`${ORIGIN}/offline.html`)).toBe(true);
  });
});
