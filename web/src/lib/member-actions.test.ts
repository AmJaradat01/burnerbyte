import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api, ApiError } from "@/lib/api";
import { deactivateMember } from "./member-actions";
import { errorMessage } from "./errors";

const post = api.post as unknown as ReturnType<typeof vi.fn>;
const del = api.del as unknown as ReturnType<typeof vi.fn>;

describe("deactivateMember", () => {
  beforeEach(() => {
    post.mockReset();
    del.mockReset();
  });

  it("reports full success when both steps succeed", async () => {
    post.mockResolvedValue(undefined);
    del.mockResolvedValue(undefined);
    await expect(deactivateMember("o1", "u1")).resolves.toEqual({ sessionsRevoked: true });
    expect(post).toHaveBeenCalledWith("/orgs/o1/members/u1/deactivate");
    expect(del).toHaveBeenCalledWith("/admin/users/u1/sessions");
  });

  it("returns the server's reason when session revocation is refused", async () => {
    post.mockResolvedValue(undefined);
    del.mockRejectedValue(new ApiError("forbidden: system admin required", 403));
    await expect(deactivateMember("o1", "u1")).resolves.toEqual({
      sessionsRevoked: false,
      sessionError: "forbidden: system admin required",
    });
  });

  it("throws and skips revocation when deactivation itself fails", async () => {
    post.mockRejectedValue(new ApiError("cannot deactivate the last owner", 400));
    await expect(deactivateMember("o1", "u1")).rejects.toThrow("cannot deactivate the last owner");
    expect(del).not.toHaveBeenCalled();
  });
});

describe("errorMessage", () => {
  it("prefers the error's message and falls back otherwise", () => {
    expect(errorMessage(new ApiError("nope", 400), "Failed")).toBe("nope");
    expect(errorMessage(new Error(""), "Failed")).toBe("Failed");
    expect(errorMessage("text", "Failed")).toBe("text");
    expect(errorMessage({}, "Failed")).toBe("Failed");
  });
});
