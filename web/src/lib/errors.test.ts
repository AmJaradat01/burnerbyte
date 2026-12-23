import { describe, it, expect } from "vitest";
import { ApiError, CONCURRENT_CHANGES_MESSAGE, isConcurrentChanges } from "./api";
import { errorMessage } from "./errors";

describe("errorMessage", () => {
  it("explains a 409 concurrent_changes clearly", () => {
    const err = new ApiError("the data being changed kept changing while the operation ran; try again", 409, { code: "concurrent_changes" });
    expect(isConcurrentChanges(err)).toBe(true);
    expect(errorMessage(err, "Failed")).toBe(CONCURRENT_CHANGES_MESSAGE);
    expect(CONCURRENT_CHANGES_MESSAGE).toBe("Someone else changed this at the same time; try again.");
  });

  it("keeps the server's message for other 409s", () => {
    for (const [msg, data] of [
      ["cannot remove the last team lead", { error: "cannot remove the last team lead" }],
      ["domain has active inboxes", { error: "domain has active inboxes", active_inboxes: 2 }],
    ] as const) {
      const err = new ApiError(msg, 409, data);
      expect(isConcurrentChanges(err)).toBe(false);
      expect(errorMessage(err, "Failed")).toBe(msg);
    }
  });

  it("only treats the code as concurrent changes on a 409", () => {
    expect(isConcurrentChanges(new ApiError("x", 400, { code: "concurrent_changes" }))).toBe(false);
    expect(isConcurrentChanges(new Error("x"))).toBe(false);
  });

  it("falls back when there is no message", () => {
    expect(errorMessage(new Error("  "), "Failed")).toBe("Failed");
    expect(errorMessage(undefined, "Failed")).toBe("Failed");
    expect(errorMessage("plain", "Failed")).toBe("plain");
  });
});
