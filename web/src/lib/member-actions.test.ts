import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api, ApiError } from "@/lib/api";
import { deactivateMember, describeDeactivation } from "./member-actions";
import { errorMessage } from "./errors";

const post = api.post as unknown as ReturnType<typeof vi.fn>;
const del = api.del as unknown as ReturnType<typeof vi.fn>;

describe("deactivateMember", () => {
  beforeEach(() => {
    post.mockReset();
    del.mockReset();
  });

  it("reports the server's session result and makes no second request", async () => {
    post.mockResolvedValue({ message: "user deactivated", expired_inboxes: 2, sessions_revoked: true, sessions_status: "revoked" });
    await expect(deactivateMember("o1", "u1")).resolves.toEqual({ sessionsRevoked: true, sessionsStatus: "revoked", expiredInboxes: 2 });
    expect(post).toHaveBeenCalledWith("/orgs/o1/members/u1/deactivate");
    expect(del).not.toHaveBeenCalled();
  });

  it("reports retained sessions for a user who belongs to another org", async () => {
    post.mockResolvedValue({ message: "user deactivated", expired_inboxes: 0, sessions_revoked: false, sessions_status: "retained" });
    await expect(deactivateMember("o1", "u1")).resolves.toEqual({ sessionsRevoked: false, sessionsStatus: "retained", expiredInboxes: 0 });
    expect(del).not.toHaveBeenCalled();
  });

  it("falls back to sessions_revoked when the status is missing", async () => {
    post.mockResolvedValue({ message: "user deactivated", sessions_revoked: false });
    await expect(deactivateMember("o1", "u1")).resolves.toMatchObject({ sessionsStatus: "failed", sessionsRevoked: false });
  });

  it("encodes path segments", async () => {
    post.mockResolvedValue({ sessions_status: "revoked", sessions_revoked: true, expired_inboxes: 0 });
    await deactivateMember("o/1", "u?1");
    expect(post).toHaveBeenCalledWith("/orgs/o%2F1/members/u%3F1/deactivate");
  });

  it("throws when deactivation itself fails", async () => {
    post.mockRejectedValue(new ApiError("cannot deactivate the last owner", 409, { error: "cannot deactivate the last owner" }));
    await expect(deactivateMember("o1", "u1")).rejects.toThrow("cannot deactivate the last owner");
    expect(del).not.toHaveBeenCalled();
  });

  it("shows the server's message for the last-owner and last-lead refusals", async () => {
    for (const msg of [
      "cannot deactivate the last owner",
      "cannot deactivate the last lead of Platform: make another member lead of that team first",
    ]) {
      post.mockRejectedValueOnce(new ApiError(msg, 409, { error: msg }));
      const err = await deactivateMember("o1", "u1").catch((e: unknown) => e);
      expect(errorMessage(err, "Failed to deactivate user")).toBe(msg);
    }
  });

  it("explains a deactivation that lost to concurrent changes", async () => {
    post.mockRejectedValue(new ApiError("the member's team roles kept changing while they were being deactivated; try again", 409, { code: "concurrent_changes" }));
    const err = await deactivateMember("o1", "u1").catch((e: unknown) => e);
    expect(errorMessage(err, "Failed to deactivate user")).toBe("Someone else changed this at the same time; try again.");
  });
});

describe("describeDeactivation", () => {
  it("is a success when sessions were revoked or legitimately retained", () => {
    expect(describeDeactivation("Ann", { sessionsRevoked: true, sessionsStatus: "revoked", expiredInboxes: 0 })).toMatchObject({ level: "success", title: "Ann deactivated" });
    const retained = describeDeactivation("Ann", { sessionsRevoked: false, sessionsStatus: "retained", expiredInboxes: 1 });
    expect(retained.level).toBe("success");
    expect(retained.description).toContain("another organization");
    expect(retained.description).toContain("1 inbox");
  });

  it("warns only when revocation actually failed", () => {
    const failed = describeDeactivation("Ann", { sessionsRevoked: false, sessionsStatus: "failed", expiredInboxes: 3 });
    expect(failed.level).toBe("warning");
    expect(failed.description).toContain("3 inboxes");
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
