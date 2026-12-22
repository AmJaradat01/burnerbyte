import { beforeEach, describe, expect, it } from "vitest";
import { pickAssignment, readLastAssignment, rememberLastAssignment } from "./last-assignment";

const list = [{ id: "a1" }, { id: "a2" }, { id: "a3" }];

describe("pickAssignment", () => {
  it("defaults to the first entry", () => {
    expect(pickAssignment(list, "", null)).toBe("a1");
  });

  it("prefers the remembered assignment while it is still listed", () => {
    expect(pickAssignment(list, "", "a3")).toBe("a3");
  });

  it("falls back to the default when the remembered one is gone", () => {
    expect(pickAssignment(list, "", "gone")).toBe("a1");
  });

  it("lets a choice on the page win over the remembered one", () => {
    expect(pickAssignment(list, "a2", "a3")).toBe("a2");
  });

  it("ignores a page choice that is no longer listed", () => {
    expect(pickAssignment(list, "gone", "a3")).toBe("a3");
  });

  it("returns nothing for an empty or missing list", () => {
    expect(pickAssignment([], "a1", "a1")).toBe("");
    expect(pickAssignment(undefined, "a1", "a1")).toBe("");
  });
});

describe("remembered assignment storage", () => {
  beforeEach(() => localStorage.clear());

  it("round-trips per user and per organization", () => {
    rememberLastAssignment("u1", "o1", "a2");
    rememberLastAssignment("u1", "o2", "a3");
    rememberLastAssignment("u2", "o1", "a1");
    expect(readLastAssignment("u1", "o1")).toBe("a2");
    expect(readLastAssignment("u1", "o2")).toBe("a3");
    expect(readLastAssignment("u2", "o1")).toBe("a1");
    expect(readLastAssignment("u2", "o2")).toBeNull();
  });

  it("does nothing without a user or an organization", () => {
    rememberLastAssignment(undefined, "o1", "a1");
    rememberLastAssignment("u1", undefined, "a1");
    expect(localStorage.length).toBe(0);
    expect(readLastAssignment(undefined, "o1")).toBeNull();
  });
});
