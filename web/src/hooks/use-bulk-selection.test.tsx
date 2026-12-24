import { describe, it, expect } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useBulkSelection } from "./use-bulk-selection";

const page1 = ["a", "b", "c", "d", "e"];

describe("useBulkSelection", () => {
  it("toggles rows, shift-selects a range from the last row clicked, and tracks the page state", () => {
    const { result } = renderHook(() => useBulkSelection(page1));
    act(() => result.current.toggle("b"));
    act(() => result.current.toggle("e", true));
    expect([...result.current.selected].sort()).toEqual(["b", "c", "d", "e"]);
    expect(result.current.pageState).toBe("some");
    // Shift-clicking a selected row clears the range from the anchor (e) to it.
    act(() => result.current.toggle("c", true));
    expect([...result.current.selected]).toEqual(["b"]);
  });

  it("selects and clears the whole page", () => {
    const { result } = renderHook(() => useBulkSelection(page1));
    act(() => result.current.toggle("a"));
    act(() => result.current.togglePage());
    expect(result.current.pageState).toBe("all");
    expect(result.current.count).toBe(5);
    act(() => result.current.togglePage());
    expect(result.current.count).toBe(0);
  });

  it("keeps the selection across pages, prunes ids, and resets when the key changes", () => {
    const { result, rerender } = renderHook(({ ids, k }) => useBulkSelection(ids, k), {
      initialProps: { ids: page1, k: "filter-1" },
    });
    act(() => result.current.togglePage());
    rerender({ ids: ["f", "g"], k: "filter-1" });
    expect(result.current.count).toBe(5);
    expect(result.current.pageState).toBe("none");
    act(() => result.current.prune(["a", "b"]));
    expect(result.current.count).toBe(3);
    rerender({ ids: ["f", "g"], k: "filter-2" });
    expect(result.current.count).toBe(0);
  });
});
