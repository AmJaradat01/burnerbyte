import { describe, it, expect } from "vitest";
import { chunk, pageSelectionState, pruneSelection, selectRange, setMany } from "./selection";

const ids = ["a", "b", "c", "d", "e"];

describe("selection helpers", () => {
  it("selects a range in either direction from the anchor", () => {
    expect([...selectRange(new Set(), ids, "b", "d", true)].sort()).toEqual(["b", "c", "d"]);
    expect([...selectRange(new Set(), ids, "d", "b", true)].sort()).toEqual(["b", "c", "d"]);
    expect([...selectRange(new Set(ids), ids, "a", "c", false)].sort()).toEqual(["d", "e"]);
  });

  it("selects only the target without an anchor on the page", () => {
    expect([...selectRange(new Set(["x"]), ids, null, "c", true)].sort()).toEqual(["c", "x"]);
    expect([...selectRange(new Set(), ids, "gone", "c", true)]).toEqual(["c"]);
    expect([...selectRange(new Set(["a"]), ids, "a", "zz", true)]).toEqual(["a"]);
  });

  it("reports how much of the page is selected", () => {
    expect(pageSelectionState(new Set(), ids)).toBe("none");
    expect(pageSelectionState(new Set(["a", "x"]), ids)).toBe("some");
    expect(pageSelectionState(new Set([...ids, "x"]), ids)).toBe("all");
    expect(pageSelectionState(new Set(["a"]), [])).toBe("none");
  });

  it("prunes, toggles and chunks without mutating the input", () => {
    const s = new Set(["a", "b"]);
    expect([...pruneSelection(s, ["a"])]).toEqual(["b"]);
    expect([...setMany(s, ["c"], true)].sort()).toEqual(["a", "b", "c"]);
    expect([...s]).toEqual(["a", "b"]);
    expect(chunk(ids, 2)).toEqual([["a", "b"], ["c", "d"], ["e"]]);
  });
});
