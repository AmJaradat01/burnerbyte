import { describe, it, expect } from "vitest";
import { apiKeyActions } from "./api-key-actions";

const key = { created_by: "u1", is_active: true, revoked_at: undefined as string | undefined };

describe("apiKeyActions", () => {
  it("lets the creator edit, rotate and revoke", () => {
    expect(apiKeyActions(key, { userId: "u1", canManage: true })).toEqual({ edit: true, rotate: true, deactivate: false, revoke: true });
  });

  it("limits other managers to deactivate and revoke", () => {
    expect(apiKeyActions(key, { userId: "u2", canManage: true })).toEqual({ edit: false, rotate: false, deactivate: true, revoke: true });
  });

  it("does not offer deactivate for an already inactive key", () => {
    expect(apiKeyActions({ ...key, is_active: false }, { userId: "u2", canManage: true }).deactivate).toBe(false);
  });

  it("offers nothing without manage permission or on a revoked key", () => {
    const none = { edit: false, rotate: false, deactivate: false, revoke: false };
    expect(apiKeyActions(key, { userId: "u1", canManage: false })).toEqual(none);
    expect(apiKeyActions({ ...key, revoked_at: "2026-01-01T00:00:00Z" }, { userId: "u1", canManage: true })).toEqual(none);
  });

  it("never treats a missing user or creator as a match", () => {
    expect(apiKeyActions({ ...key, created_by: "" }, { userId: "", canManage: true }).edit).toBe(false);
    expect(apiKeyActions(key, { userId: null, canManage: true }).edit).toBe(false);
  });
});
