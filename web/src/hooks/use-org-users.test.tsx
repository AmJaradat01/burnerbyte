import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api } from "@/lib/api";
import { createQueryWrapper } from "@/test/query-wrapper";
import {
  memberPageCount, useAddOrgMember, useAdminUsers, useChangeMemberRole, useDeactivateMember, useDeleteUser,
  useEnabledSSOProviders, useMigrateUserAuth, useOrgInvites, useOrgMembers, useResendInvite, useRevokeInvite,
  useRevokeUserSessions, useSendBulkInvites, useSendInvite, useUpdateUser,
} from "./use-org-users";

/** Seeds every list the section shows, so a test can see which ones a mutation marks stale. */
function seeded() {
  const q = createQueryWrapper();
  q.client.setQueryData(["admin-users", "o1", 1, "", "all"], { data: [] });
  q.client.setQueryData(["org-members", "o1", 1, ""], { data: [] });
  q.client.setQueryData(["org-invites", "o1"], { data: [] });
  const stale = () => ({
    users: q.client.getQueryState(["admin-users", "o1", 1, "", "all"])?.isInvalidated ?? false,
    members: q.client.getQueryState(["org-members", "o1", 1, ""])?.isInvalidated ?? false,
    invites: q.client.getQueryState(["org-invites", "o1"])?.isInvalidated ?? false,
  });
  return { ...q, stale };
}

describe("users and members queries", () => {
  beforeEach(() => vi.clearAllMocks());

  it("loads platform users 50 a page with this org's memberships, only when enabled", async () => {
    vi.mocked(api.get).mockResolvedValue({ data: [], total: 0, total_pages: 0, counts: { unverified: 0, system_admins: 0 } });
    const { wrapper } = createQueryWrapper();
    renderHook(() => useAdminUsers("o1", 1, "", "all", false), { wrapper });
    expect(api.get).not.toHaveBeenCalled();
    const { result } = renderHook(() => useAdminUsers("o1", 3, "", "all", true), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(api.get).toHaveBeenCalledWith("/admin/users", { page: "3", per_page: "50", org_id: "o1" });
  });

  it("sends the search and the filter to the server", async () => {
    vi.mocked(api.get).mockResolvedValue({ data: [], total: 0, total_pages: 0, counts: { unverified: 0, system_admins: 0 } });
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useAdminUsers("o1", 2, "ann@", "non-members", true), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(api.get).toHaveBeenCalledWith("/admin/users", { page: "2", per_page: "50", org_id: "o1", search: "ann@", filter: "non_members" });
  });

  it("keeps the previous rows while the next search loads", async () => {
    let resolve: (v: unknown) => void = () => {};
    vi.mocked(api.get)
      .mockResolvedValueOnce({ data: [{ id: "a" }], total: 1, total_pages: 1, counts: { unverified: 0, system_admins: 0 } })
      .mockImplementationOnce(() => new Promise((r) => { resolve = r; }));
    const { wrapper } = createQueryWrapper();
    const { result, rerender } = renderHook(({ search }) => useAdminUsers("o1", 1, search, "all", true), { wrapper, initialProps: { search: "" } });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    rerender({ search: "zed" });
    await waitFor(() => expect(result.current.isPlaceholderData).toBe(true));
    expect(result.current.data?.data.map((u) => u.id)).toEqual(["a"]);
    act(() => resolve({ data: [], total: 0, total_pages: 0, counts: { unverified: 0, system_admins: 0 } }));
    await waitFor(() => expect(result.current.isPlaceholderData).toBe(false));
    expect(result.current.data?.total).toBe(0);
  });

  it("loads members 100 a page, searched on the server, and pending invites", async () => {
    vi.mocked(api.get).mockResolvedValue({ data: [] });
    const { wrapper } = createQueryWrapper();
    const members = renderHook(() => useOrgMembers("o1", 2), { wrapper });
    const searched = renderHook(() => useOrgMembers("o1", 1, "  bob "), { wrapper });
    const invites = renderHook(() => useOrgInvites("o1"), { wrapper });
    await waitFor(() => expect(members.result.current.isSuccess && searched.result.current.isSuccess && invites.result.current.isSuccess).toBe(true));
    expect(api.get).toHaveBeenCalledWith("/orgs/o1/members", { page: "2", per_page: "100" });
    expect(api.get).toHaveBeenCalledWith("/orgs/o1/members", { page: "1", per_page: "100", search: "bob" });
    expect(api.get).toHaveBeenCalledWith("/orgs/o1/invites");
  });

  it("does not load members when disabled (a system admin reads the platform list)", () => {
    const { wrapper } = createQueryWrapper();
    renderHook(() => useOrgMembers("o1", 1, "", false), { wrapper });
    expect(api.get).not.toHaveBeenCalled();
  });

  it("counts member pages from the server, or from the total", () => {
    expect(memberPageCount({ total: 250, total_pages: 4 })).toBe(4);
    expect(memberPageCount({ total: 250 })).toBe(3);
    expect(memberPageCount({ total: 0 })).toBe(0);
  });

  it("offers only the enabled SSO providers", async () => {
    vi.mocked(api.get).mockResolvedValue({ enabled: true, allow_registration: false, providers: [
      { name: "okta", provider_type: "oidc", label: "Okta", enabled: true },
      { name: "old", provider_type: "saml", label: "Old", enabled: false },
    ] });
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useEnabledSSOProviders(), { wrapper });
    await waitFor(() => expect(result.current).toHaveLength(1));
    expect(result.current[0].name).toBe("okta");
    expect(api.get).toHaveBeenCalledWith("/auth/sso-status");
  });
});

describe("users and members mutations", () => {
  beforeEach(() => vi.clearAllMocks());

  it("changes a member's role and refreshes both lists (the platform list carries roles)", async () => {
    vi.mocked(api.patch).mockResolvedValue({});
    const { wrapper, stale } = seeded();
    const { result } = renderHook(() => useChangeMemberRole("o1"), { wrapper });
    await act(() => result.current.mutateAsync({ userId: "u1", role: "admin" }));
    expect(api.patch).toHaveBeenCalledWith("/orgs/o1/members/u1", { role: "admin" });
    expect(stale()).toEqual({ users: true, members: true, invites: false });
  });

  it("deactivates through the deactivate endpoint and refreshes users and members", async () => {
    vi.mocked(api.post).mockResolvedValue({ sessions_status: "retained", expired_inboxes: 2 });
    const { wrapper, stale } = seeded();
    const { result } = renderHook(() => useDeactivateMember("o1"), { wrapper });
    let out: unknown;
    await act(async () => { out = await result.current.mutateAsync("u1"); });
    expect(api.post).toHaveBeenCalledWith("/orgs/o1/members/u1/deactivate");
    expect(out).toEqual({ sessionsRevoked: false, sessionsStatus: "retained", expiredInboxes: 2 });
    expect(stale()).toEqual({ users: true, members: true, invites: false });
  });

  it("passes the server's refusal through (the last lead of a team)", async () => {
    vi.mocked(api.post).mockRejectedValue(new Error("cannot deactivate the last lead of Support: make another member lead of that team first"));
    const { wrapper, stale } = seeded();
    const { result } = renderHook(() => useDeactivateMember("o1"), { wrapper });
    await expect(act(() => result.current.mutateAsync("u1"))).rejects.toThrow(/last lead of Support/);
    expect(stale()).toEqual({ users: false, members: false, invites: false });
  });

  it("adds a platform user back as a member", async () => {
    vi.mocked(api.post).mockResolvedValue({});
    const { wrapper, stale } = seeded();
    const { result } = renderHook(() => useAddOrgMember("o1"), { wrapper });
    await act(() => result.current.mutateAsync("u1"));
    expect(api.post).toHaveBeenCalledWith("/orgs/o1/members/add", { user_id: "u1", role: "member" });
    expect(stale()).toEqual({ users: true, members: true, invites: false });
  });

  it("deletes a user and signs one out everywhere", async () => {
    vi.mocked(api.del).mockResolvedValue(undefined);
    const del = seeded();
    const d = renderHook(() => useDeleteUser(), { wrapper: del.wrapper });
    await act(() => d.result.current.mutateAsync("u1"));
    expect(api.del).toHaveBeenCalledWith("/admin/users/u1");
    expect(del.stale()).toEqual({ users: true, members: true, invites: false });

    const out = seeded();
    const o = renderHook(() => useRevokeUserSessions(), { wrapper: out.wrapper });
    await act(() => o.result.current.mutateAsync("u2"));
    expect(api.del).toHaveBeenCalledWith("/admin/users/u2/sessions");
    expect(out.stale()).toEqual({ users: true, members: false, invites: false });
  });

  it("saves a profile through the admin endpoint and the role through the members endpoint", async () => {
    vi.mocked(api.patch).mockResolvedValue({});
    const { wrapper, stale } = seeded();
    const { result } = renderHook(() => useUpdateUser("o1"), { wrapper });
    await act(() => result.current.mutateAsync({ userId: "u 1", profile: { display_name: "A" }, profileTarget: "platform-admin", role: "admin" }));
    expect(vi.mocked(api.patch).mock.calls).toEqual([
      ["/admin/users/u%201", { display_name: "A" }],
      ["/orgs/o1/members/u%201", { role: "admin" }],
    ]);
    expect(stale()).toEqual({ users: true, members: true, invites: false });
  });

  it("saves the viewer's own profile through /auth/me, and nothing it was not given", async () => {
    vi.mocked(api.patch).mockResolvedValue({});
    const { wrapper } = seeded();
    const { result } = renderHook(() => useUpdateUser("o1"), { wrapper });
    await act(() => result.current.mutateAsync({ userId: "me", profile: { timezone: "UTC" }, profileTarget: "self" }));
    expect(vi.mocked(api.patch).mock.calls).toEqual([["/auth/me", { timezone: "UTC" }]]);
    vi.mocked(api.patch).mockClear();
    await act(() => result.current.mutateAsync({ userId: "u1", role: "member" }));
    expect(vi.mocked(api.patch).mock.calls).toEqual([["/orgs/o1/members/u1", { role: "member" }]]);
  });

  it("migrates sign-in to SSO or to a new password", async () => {
    vi.mocked(api.post).mockResolvedValue({});
    const { wrapper, stale } = seeded();
    const { result } = renderHook(() => useMigrateUserAuth(), { wrapper });
    await act(() => result.current.mutateAsync({ userId: "u1", target: "sso" }));
    await act(() => result.current.mutateAsync({ userId: "u1", target: "password", new_password: "Secret-123" }));
    expect(vi.mocked(api.post).mock.calls).toEqual([
      ["/admin/users/u1/migrate-auth", { target: "sso" }],
      ["/admin/users/u1/migrate-auth", { target: "password", new_password: "Secret-123" }],
    ]);
    expect(stale()).toEqual({ users: true, members: true, invites: false });
  });

  it("sends single and bulk invites and refreshes the pending list", async () => {
    vi.mocked(api.post).mockResolvedValue({ created: 1, skipped: [], failed: [] });
    const one = seeded();
    const s = renderHook(() => useSendInvite("o1"), { wrapper: one.wrapper });
    await act(() => s.result.current.mutateAsync({ email: "a@example.com", org_role: "member", allowed_auth: ["any"] }));
    expect(api.post).toHaveBeenCalledWith("/orgs/o1/invites", { email: "a@example.com", org_role: "member", allowed_auth: ["any"] });
    expect(one.stale()).toEqual({ users: false, members: false, invites: true });

    const many = seeded();
    const b = renderHook(() => useSendBulkInvites("o1"), { wrapper: many.wrapper });
    let res: unknown;
    await act(async () => { res = await b.result.current.mutateAsync({ emails: ["a@example.com"], org_role: "admin", allowed_auth: ["password"], team_assignments: [{ team_id: "t1", team_role: "lead" }] }); });
    expect(api.post).toHaveBeenLastCalledWith("/orgs/o1/invites/bulk", { emails: ["a@example.com"], org_role: "admin", allowed_auth: ["password"], team_assignments: [{ team_id: "t1", team_role: "lead" }] });
    expect(res).toEqual({ created: 1, skipped: [], failed: [] });
    expect(many.stale().invites).toBe(true);
  });

  it("revokes and resends a pending invite", async () => {
    vi.mocked(api.del).mockResolvedValue(undefined);
    vi.mocked(api.post).mockResolvedValue({});
    const { wrapper, stale } = seeded();
    const revoke = renderHook(() => useRevokeInvite("o1"), { wrapper });
    const resend = renderHook(() => useResendInvite("o1"), { wrapper });
    await act(() => revoke.result.current.mutateAsync("i1"));
    await act(() => resend.result.current.mutateAsync("i2"));
    expect(api.del).toHaveBeenCalledWith("/orgs/o1/invites/i1");
    expect(api.post).toHaveBeenCalledWith("/orgs/o1/invites/i2/resend");
    expect(stale()).toEqual({ users: false, members: false, invites: true });
  });
});
