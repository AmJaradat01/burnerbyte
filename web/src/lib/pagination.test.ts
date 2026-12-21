import { describe, it, expect, vi } from "vitest";
import { clampPage, fetchAllPages, MAX_PER_PAGE } from "./pagination";
import { chunk, revocableKeyIds, setMany } from "./selection";
import type { APIKey } from "@/types";

function pages<T>(items: T[], size: number, withTotals = true) {
  return vi.fn(async (page: number, perPage: number) => {
    expect(perPage).toBe(size);
    const data = items.slice((page - 1) * perPage, page * perPage);
    return withTotals
      ? { data, total: items.length, page, per_page: perPage, total_pages: Math.ceil(items.length / perPage) }
      : { data };
  });
}

describe("fetchAllPages", () => {
  const items = Array.from({ length: 250 }, (_, i) => i);

  it("walks every page up to total_pages", async () => {
    const f = pages(items, 100);
    expect(await fetchAllPages(f)).toEqual(items);
    expect(f).toHaveBeenCalledTimes(3);
  });

  it("stops on a short page when the server gives no totals", async () => {
    const f = pages(items, 100, false);
    expect(await fetchAllPages(f)).toEqual(items);
    expect(f).toHaveBeenCalledTimes(3);
  });

  it("asks one extra page only when the count is an exact multiple and totals are missing", async () => {
    const f = pages(items.slice(0, 200), 100, false);
    expect(await fetchAllPages(f)).toHaveLength(200);
    expect(f).toHaveBeenCalledTimes(3);
  });

  it("never requests more than the API's maximum page size", async () => {
    const f = pages(items, MAX_PER_PAGE);
    await fetchAllPages(f, { perPage: 500 });
    expect(f).toHaveBeenCalledWith(1, MAX_PER_PAGE);
  });

  it("handles an empty list and a missing body", async () => {
    expect(await fetchAllPages(async () => ({ data: [], total: 0, total_pages: 0 }))).toEqual([]);
    expect(await fetchAllPages(async () => undefined)).toEqual([]);
  });

  it("is bounded by maxPages", async () => {
    const f = vi.fn(async () => ({ data: [1], total_pages: 1000 }));
    expect(await fetchAllPages(f, { perPage: 1, maxPages: 5 })).toHaveLength(5);
  });
});

describe("clampPage", () => {
  it("keeps pages within range", () => {
    expect(clampPage(3, 2)).toBe(2);
    expect(clampPage(0, 2)).toBe(1);
    expect(clampPage(2, 0)).toBe(1);
    expect(clampPage(2, undefined)).toBe(1);
    expect(clampPage(NaN, 4)).toBe(1);
    expect(clampPage(2, 4)).toBe(2);
  });
});

describe("selection helpers", () => {
  it("lists only keys that are not revoked", () => {
    const keys = [{ id: "a" }, { id: "b", revoked_at: "2026-01-01" }, { id: "c" }] as APIKey[];
    expect(revocableKeyIds(keys)).toEqual(["a", "c"]);
  });

  it("chunks ids for bulk endpoints", () => {
    expect(chunk([1, 2, 3, 4, 5], 2)).toEqual([[1, 2], [3, 4], [5]]);
    expect(chunk([], 50)).toEqual([]);
  });

  it("toggles many ids at once without mutating the input", () => {
    const start = new Set(["a"]);
    const on = setMany(start, ["b", "c"], true);
    expect([...on].sort()).toEqual(["a", "b", "c"]);
    expect([...setMany(on, ["a", "c"], false)]).toEqual(["b"]);
    expect([...start]).toEqual(["a"]);
  });
});
