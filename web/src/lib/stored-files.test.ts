import { describe, it, expect } from "vitest";
import {
  EMPTY_FILTER, EMPTY_SELECTION, availableActions, confirmWord, filterBody, filterKey, filterParams, formatDuration, isFiltered,
  moveBody, newFilesOnlyBody, pageState, progressPercent, selectionTotals, targetChoices, togglePage, toggleRow,
  type MoveForm, type StorageMigration, type StorageProviderSummary,
} from "./stored-files";

const F = { ...EMPTY_FILTER, orgId: "o1", type: "pdf" as const, providerId: "p1", age: "older:90", search: "  report " };
const form: MoveForm = { targetId: "t1", sourceDeletion: "delayed", deletionDays: 7, includeNewFiles: true, activateTarget: false, concurrency: null, bandwidthMBps: 0 };

describe("filters", () => {
  it("turns the filter into query parameters and a move's selection filter", () => {
    expect(filterParams(F)).toEqual({ org_id: "o1", type: "pdf", provider_id: "p1", older_than_days: "90", q: "report" });
    expect(filterBody(F)).toEqual({ org_ids: ["o1"], type_groups: ["pdf"], provider_ids: ["p1"], older_than_days: 90, search: "report" });
    expect(filterParams({ ...EMPTY_FILTER, age: "newer:7" })).toEqual({ newer_than_days: "7" });
    expect(filterParams({ ...EMPTY_FILTER, age: "older:x" })).toEqual({});
    expect(filterParams(EMPTY_FILTER)).toEqual({});
  });

  it("knows whether anything narrows the list, and keys a filter with its sort", () => {
    expect(isFiltered(EMPTY_FILTER)).toBe(false);
    expect(isFiltered({ ...EMPTY_FILTER, search: "   " })).toBe(false);
    expect(isFiltered(F)).toBe(true);
    expect(filterKey(F)).toBe(filterKey({ ...F, search: "report" }));
    expect(filterKey(F, "size_desc")).not.toBe(filterKey(F));
  });
});

describe("selection", () => {
  const rows = [{ id: "a", size_bytes: 10 }, { id: "b", size_bytes: 30 }];

  it("toggles rows and pages and adds up their sizes", () => {
    let sel = toggleRow(EMPTY_SELECTION, rows[0]);
    expect(pageState(sel, rows)).toBe("some");
    expect(selectionTotals(sel, undefined)).toEqual({ count: 1, bytes: 10 });
    sel = togglePage(sel, rows);
    expect(pageState(sel, rows)).toBe("all");
    expect(selectionTotals(sel, undefined)).toEqual({ count: 2, bytes: 40 });
    sel = togglePage(sel, rows);
    expect(pageState(sel, rows)).toBe("none");
    sel = toggleRow(toggleRow(sel, rows[1]), rows[1]);
    expect(selectionTotals(sel, undefined)).toEqual({ count: 0, bytes: 0 });
  });

  it("takes the totals of every matching file for 'select all matching'", () => {
    const all = { kind: "all" as const, filter: F };
    expect(selectionTotals(all, undefined)).toBeNull();
    expect(selectionTotals(all, { count: 1234, bytes: 99, by_provider: [] })).toEqual({ count: 1234, bytes: 99 });
    expect(pageState(all, rows)).toBe("all");
    expect(pageState(all, [])).toBe("none");
  });
});

describe("request bodies", () => {
  it("moves selected IDs without new arrivals, and a filter with them", () => {
    const ids = toggleRow(toggleRow(EMPTY_SELECTION, { id: "a", size_bytes: 1 }), { id: "b", size_bytes: 1 });
    expect(moveBody(ids, form, "pw", "Target")).toEqual({
      mode: "move", target_provider_id: "t1", selection: { ids: ["a", "b"] }, include_new_files: false, activate_target: false,
      source_deletion: { mode: "delayed", days: 7 }, password: "pw", confirm: "Target",
    });
    const body = moveBody({ kind: "all", filter: F }, { ...form, sourceDeletion: "keep", concurrency: 8, bandwidthMBps: 2, activateTarget: true }, "", "Target");
    expect(body).toMatchObject({
      selection: { filter: filterBody(F) }, include_new_files: true, activate_target: true, source_deletion: { mode: "keep" },
      concurrency: 8, bandwidth_bytes_per_sec: 2 * 1024 * 1024,
    });
  });

  it("switches new files only, and names each control's confirmation word", () => {
    expect(newFilesOnlyBody("t1", "pw", "T")).toEqual({ mode: "new_files_only", target_provider_id: "t1", include_new_files: false, activate_target: true, password: "pw", confirm: "T" });
    expect(confirmWord("release-sources")).toBe("delete");
    expect(confirmWord("pause")).toBe("pause");
  });
});

describe("controls and display", () => {
  const job = (over: Partial<StorageMigration>) => ({ state: "running", failed_items: 0, mode: "move", ...over }) as StorageMigration;

  it("offers the controls that apply in each state", () => {
    expect(availableActions(job({}), 0)).toEqual(["pause", "cancel"]);
    expect(availableActions(job({ state: "paused", failed_items: 2 }), 0)).toEqual(["resume", "cancel", "retry"]);
    expect(availableActions(job({ state: "completed_with_errors", failed_items: 1 }), 3)).toEqual(["retry", "release-sources"]);
    expect(availableActions(job({ state: "cancelling" }), 0)).toEqual([]);
    expect(availableActions(job({ state: "completed", mode: "new_files_only" }), 5)).toEqual([]);
  });

  it("formats durations and progress", () => {
    expect(formatDuration(null)).toBe("—");
    expect(formatDuration(42)).toBe("42s");
    expect(formatDuration(600)).toBe("10 min");
    expect(formatDuration(3 * 3600 + 300)).toBe("3 h 5 min");
    expect(formatDuration(2 * 86400 + 4 * 3600)).toBe("2 d 4 h");
    const base = { total_items: 4, total_bytes: 0, moved_items: 1, moved_bytes: 0, failed_items: 1, skipped_items: 0, cancelled_items: 0 };
    expect(progressPercent(base)).toBe(50);
    expect(progressPercent({ ...base, total_bytes: 200, moved_bytes: 150 })).toBe(75);
    expect(progressPercent({ ...base, total_items: 0 })).toBe(0);
  });

  it("offers only providers whose last connection test passed", () => {
    const p = (id: string, last_test: StorageProviderSummary["last_test"]) => ({ id, kind: "minio", name: id, active: false, managed_by_config: false, last_test });
    const out = targetChoices([p("ok", { at: "", ok: true, message: "" }), p("bad", { at: "", ok: false, message: "x" }), p("new", null)]);
    expect(out.map((c) => [c.provider.id, c.eligible, c.reason])).toEqual([
      ["ok", true, ""], ["bad", false, "Last connection test failed"], ["new", false, "Not tested yet"],
    ]);
  });
});
