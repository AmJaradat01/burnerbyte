import { describe, expect, it } from "vitest";
import { ApiError } from "@/lib/api";
import { connectionTestResultFromError } from "@/lib/connection-test";

describe("connectionTestResultFromError", () => {
  it("marks a private-address refusal as not tested", () => {
    const err = new ApiError("This host is on a private network…", 400, { code: "private_address", error: "This host is on a private network…" });
    expect(connectionTestResultFromError(err)).toEqual({
      success: false, notTested: true, message: "This host is on a private network…", response_time: "",
    });
  });

  it("keeps any other error as a failed connection", () => {
    const err = new ApiError("connection refused", 400, { code: "validation_error" });
    const r = connectionTestResultFromError(err);
    expect(r.success).toBe(false);
    expect(r.notTested).toBeUndefined();
    expect(r.message).toBe("connection refused");
  });

  it("falls back to a generic message for non-errors", () => {
    expect(connectionTestResultFromError("boom").message).toBe("Test failed");
  });
});
