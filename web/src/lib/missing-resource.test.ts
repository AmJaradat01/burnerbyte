import { describe, it, expect } from "vitest";
import { ApiError } from "@/lib/api";
import { isForbiddenResource, isMissingResource, retryUnlessMissing } from "./missing-resource";

describe("missing resources", () => {
  it.each([
    [new ApiError("not found", 404, { code: "not_found" }), true],
    [new ApiError("domain not found", 404), true],
    [new ApiError("invalid inbox ID", 400, { code: "validation_error" }), true],
    [new ApiError("invalid email ID", 400), true],
    [new ApiError("invalid domain ID", 400), true],
    [new ApiError("name is required", 400), false],
    [new ApiError("forbidden", 403), false],
    [new ApiError("internal error", 500), false],
    [new Error("network"), false],
    [null, false],
  ])("%s -> %s", (err, want) => {
    expect(isMissingResource(err)).toBe(want);
  });

  it("recognises forbidden items", () => {
    expect(isForbiddenResource(new ApiError("forbidden", 403))).toBe(true);
    expect(isForbiddenResource(new ApiError("not found", 404))).toBe(false);
  });

  it("retries other failures once and missing or forbidden items never", () => {
    expect(retryUnlessMissing(0, new ApiError("boom", 500))).toBe(true);
    expect(retryUnlessMissing(1, new ApiError("boom", 500))).toBe(false);
    expect(retryUnlessMissing(0, new TypeError("Failed to fetch"))).toBe(true);
    expect(retryUnlessMissing(0, new ApiError("not found", 404))).toBe(false);
    expect(retryUnlessMissing(0, new ApiError("invalid inbox ID", 400))).toBe(false);
    expect(retryUnlessMissing(0, new ApiError("forbidden", 403))).toBe(false);
  });
});
