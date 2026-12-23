import { describe, it, expect } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useSetSelection } from "./use-set-selection";

describe("useSetSelection", () => {
  it("starts from the initial keys", () => {
    const { result } = renderHook(() => useSetSelection(["a", "b"]));
    expect([...result.current.selected]).toEqual(["a", "b"]);
  });

  it("toggles one key on and off", () => {
    const { result } = renderHook(() => useSetSelection());
    act(() => result.current.toggle("x"));
    expect(result.current.selected.has("x")).toBe(true);
    act(() => result.current.toggle("x"));
    expect(result.current.selected.has("x")).toBe(false);
  });

  it("adds and removes whole groups without touching other keys", () => {
    const { result } = renderHook(() => useSetSelection(["keep"]));
    act(() => result.current.selectAll(["a", "b", "keep"]));
    expect([...result.current.selected].sort()).toEqual(["a", "b", "keep"]);
    act(() => result.current.deselectAll(["a", "zzz"]));
    expect([...result.current.selected].sort()).toEqual(["b", "keep"]);
  });

  it("returns a new Set on every change, so React re-renders", () => {
    const { result } = renderHook(() => useSetSelection());
    const before = result.current.selected;
    act(() => result.current.toggle("x"));
    expect(result.current.selected).not.toBe(before);
  });
});
