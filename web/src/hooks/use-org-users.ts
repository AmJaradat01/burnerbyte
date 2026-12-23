"use client";

import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { deactivateMember } from "@/lib/member-actions";
import type { Invite, Membership, PaginatedResponse, User } from "@/types";

/**
 * Requests and cache updates of the Users & Members settings section. The
 * mutations refresh what they change; what to tell the user is left to the
 * caller, since the table and the user dialog word it differently.
 */

export interface SSOStatusProvider { name: string; provider_type: string; label: string; enabled: boolean }
export interface SSOStatus { enabled: boolean; allow_registration: boolean; enforce_sso?: boolean; providers?: SSOStatusProvider[] }
export interface TeamAssignmentRow { team_id: string; team_role: string }
export interface BulkInviteResult { created: number; skipped: { email: string; reason: string }[]; failed: { email: string; reason: string }[] }
export interface InvitePayload {
  org_role: string;
  allowed_auth: string[];
  team_assignments?: TeamAssignmentRow[];
}

export const usersKeys = {
  adminUsers: (page: number) => ["admin-users", page] as const,
  allAdminUsers: ["admin-users"] as const,
  members: (orgId: string, page: number) => ["org-members", orgId, page] as const,
  allMembers: ["org-members"] as const,
  invites: (orgId: string) => ["org-invites", orgId] as const,
  ssoStatus: ["sso-status"] as const,
};

const MEMBERS_PER_PAGE = 100;

function refreshPeople(qc: QueryClient) {
  qc.invalidateQueries({ queryKey: usersKeys.allMembers });
  qc.invalidateQueries({ queryKey: usersKeys.allAdminUsers });
}

/** Every platform user, a page at a time (system admins only). */
export function useAdminUsers(page: number, enabled: boolean) {
  return useQuery({
    queryKey: usersKeys.adminUsers(page),
    queryFn: () => api.get<PaginatedResponse<User>>("/admin/users", { page: String(page), per_page: "50" }),
    enabled,
  });
}

export function useOrgMembers(orgId: string, page: number) {
  return useQuery({
    queryKey: usersKeys.members(orgId, page),
    queryFn: () => api.get<{ data: Membership[]; total: number; total_pages?: number }>(`/orgs/${orgId}/members`, { page: String(page), per_page: String(MEMBERS_PER_PAGE) }),
  });
}

/** Pages of the member list, from the server's count when it gives none. */
export function memberPageCount(data: { total: number; total_pages?: number }): number {
  return data.total_pages ?? Math.ceil((data.total ?? 0) / MEMBERS_PER_PAGE);
}

export function useOrgInvites(orgId: string) {
  return useQuery({
    queryKey: usersKeys.invites(orgId),
    queryFn: () => api.get<{ data: Invite[] }>(`/orgs/${orgId}/invites`),
  });
}

/** The enabled SSO providers, for the invite forms' sign-in choices. */
export function useEnabledSSOProviders(): SSOStatusProvider[] {
  const { data } = useQuery({
    queryKey: usersKeys.ssoStatus,
    queryFn: () => api.get<SSOStatus>("/auth/sso-status"),
    staleTime: 60000,
  });
  return (data?.providers ?? []).filter((p) => p.enabled);
}

/** Changes a member's organization role (the role select in the table). */
export function useChangeMemberRole(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ userId, role }: { userId: string; role: string }) => api.patch(`/orgs/${orgId}/members/${userId}`, { role }),
    onSuccess: () => { qc.invalidateQueries({ queryKey: usersKeys.allMembers }); },
  });
}

export function useDeactivateMember(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (userId: string) => deactivateMember(orgId, userId),
    onSuccess: () => refreshPeople(qc),
  });
}

/** Adds an existing platform user to the organization as a member. */
export function useAddOrgMember(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (userId: string) => api.post(`/orgs/${orgId}/members/add`, { user_id: userId, role: "member" }),
    onSuccess: () => refreshPeople(qc),
  });
}

export function useDeleteUser() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (userId: string) => api.del(`/admin/users/${userId}`),
    onSuccess: () => refreshPeople(qc),
  });
}

/** Signs a user out everywhere. */
export function useRevokeUserSessions() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (userId: string) => api.del(`/admin/users/${userId}/sessions`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: usersKeys.allAdminUsers }); },
  });
}

export type UserProfileTarget = "platform-admin" | "self";

/**
 * Saves the user dialog: the profile (through the admin endpoint, or the
 * viewer's own) and the organization role, whichever changed.
 */
export function useUpdateUser(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({ userId, profile, profileTarget, role }: {
      userId: string;
      profile?: object;
      profileTarget?: UserProfileTarget;
      role?: string;
    }) => {
      if (profile && profileTarget === "platform-admin") await api.patch(`/admin/users/${encodeURIComponent(userId)}`, profile);
      else if (profile && profileTarget === "self") await api.patch("/auth/me", profile);
      if (role !== undefined) await api.patch(`/orgs/${encodeURIComponent(orgId)}/members/${encodeURIComponent(userId)}`, { role });
    },
    onSuccess: () => refreshPeople(qc),
  });
}

/** Moves a user to SSO-only sign-in, or to a password they are given. */
export function useMigrateUserAuth() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ userId, ...body }: { userId: string; target: "sso" } | { userId: string; target: "password"; new_password: string }) =>
      api.post(`/admin/users/${userId}/migrate-auth`, body),
    onSuccess: () => refreshPeople(qc),
  });
}

export function useSendInvite(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: InvitePayload & { email: string }) => api.post(`/orgs/${orgId}/invites`, payload),
    onSuccess: () => { qc.invalidateQueries({ queryKey: usersKeys.invites(orgId) }); },
  });
}

export function useSendBulkInvites(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (payload: InvitePayload & { emails: string[] }) => api.post<BulkInviteResult>(`/orgs/${orgId}/invites/bulk`, payload),
    onSuccess: () => { qc.invalidateQueries({ queryKey: usersKeys.invites(orgId) }); },
  });
}

export function useRevokeInvite(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (inviteId: string) => api.del(`/orgs/${orgId}/invites/${inviteId}`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: usersKeys.invites(orgId) }); },
  });
}

/**
 * Sends an invite again. The resend endpoint keeps the invite's team
 * assignments and allowed sign-in methods; re-creating it from email and role
 * dropped them.
 */
export function useResendInvite(orgId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (inviteId: string) => api.post<Invite>(`/orgs/${orgId}/invites/${inviteId}/resend`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: usersKeys.invites(orgId) }); },
  });
}
