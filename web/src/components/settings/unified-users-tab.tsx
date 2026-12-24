"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Card, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { ErrorState } from "@/components/error-state";
import { Pagination } from "@/components/pagination";
import { Users } from "lucide-react";
import { useRoles } from "@/hooks/use-roles";
import {
  memberPageCount,
  useAdminUsers,
  useChangeMemberRole,
  useDeactivateMember,
  useDeleteUser,
  useOrgInvites,
  useOrgMembers,
  useRevokeUserSessions,
} from "@/hooks/use-org-users";
import { usePlatformOwner } from "@/hooks/use-storage-providers";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import { countUsers, filterUsers, mergeUsers, type UsersFilter } from "./users/user-model";
import { UsersSearchBar, UsersSummary } from "./users/users-filters";
import { UserRow } from "./users/user-row";
import { UserDetailDialog } from "./users/user-detail-dialog";
import { BulkInviteDialog, InviteDialog } from "./users/invite-dialogs";
import { PendingInvites } from "./users/pending-invites";
import { failureText, reportDeactivation, toastDeactivateError, toastDeleteUserError } from "./users/user-toasts";

/**
 * Users & Members. A system admin sees every platform user, with their role in
 * this organization when they are a member; anyone else sees the members.
 * Invitations, role changes, deactivation and (system admins) deletion and
 * forced sign-out are done from here and from each user's dialog.
 */
export function UnifiedUsersTab({ orgId }: { orgId: string }) {
  const currentUser = useAuthStore((s) => s.user);
  const { hasPermission } = useOrgStore();
  const isAdmin = currentUser?.is_system_admin ?? false;
  const canManageMembers = hasPermission("org.members.role") || isAdmin;
  const canInvite = hasPermission("org.members.invite") || isAdmin;
  const canDeactivate = hasPermission("org.members.remove") || isAdmin;
  const { orgRoles } = useRoles();
  const [page, setPage] = useState(1);
  const [membersPage, setMembersPage] = useState(1);
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<UsersFilter>("all");

  const { data: usersData, isLoading: usersLoading, isError: usersError, refetch: refetchUsers } = useAdminUsers(page, isAdmin);
  const { data: membersData, isLoading: membersLoading, isError: membersError, refetch: refetchMembers } = useOrgMembers(orgId, membersPage);
  const { data: invitesData } = useOrgInvites(orgId);

  const changeRole = useChangeMemberRole(orgId);
  const deactivate = useDeactivateMember(orgId);
  const deleteUser = useDeleteUser();
  // The platform owner cannot be deleted or demoted; system admins read who it is.
  const { data: ownerState } = usePlatformOwner(isAdmin);
  const ownerId = ownerState?.owner.user_id;
  const revokeSessions = useRevokeUserSessions();

  const isLoading = (isAdmin ? usersLoading : membersLoading) || membersLoading;
  const isError = isAdmin ? usersError : membersError;
  const refetch = () => { refetchUsers(); refetchMembers(); };

  const members = membersData?.data ?? [];
  const pendingInvites = invitesData?.data ?? [];
  const allUsers = mergeUsers(isAdmin, usersData?.data ?? [], members);
  const filtered = filterUsers(allUsers, search, filter);
  const counts = countUsers(allUsers);

  if (isError) return <ErrorState message="Failed to load users" onRetry={refetch} />;

  return (
    <div className="space-y-6">
      <Card className="">
        <CardHeader>
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-3">
              <div className="h-7 w-7 rounded-md bg-muted flex items-center justify-center" aria-hidden="true">
                <Users className="h-4 w-4 text-muted-foreground" />
              </div>
              <div>
                <CardTitle className="text-base">Users &amp; Members</CardTitle>
                <p className="text-sm text-muted-foreground">Manage platform users, org members, and invitations.</p>
              </div>
            </div>
            <div className="flex items-center gap-2">
              {canInvite && <InviteDialog orgId={orgId} />}
              {canInvite && <BulkInviteDialog orgId={orgId} />}
            </div>
          </div>
        </CardHeader>
      </Card>

      <UsersSummary
        isAdmin={isAdmin}
        total={isAdmin ? (usersData?.total ?? 0) : members.length}
        members={counts.members}
        nonMembers={counts.nonMembers}
        unverified={counts.unverified}
        pending={pendingInvites.length}
        filter={filter}
        onFilterChange={setFilter}
      />

      <UsersSearchBar search={search} onSearchChange={setSearch} filter={filter} onFilterChange={setFilter} results={filtered.length} />

      {isLoading ? (
        <div className="space-y-2">{Array.from({ length: 6 }).map((_, i) => <Skeleton key={i} className="h-12 w-full rounded" />)}</div>
      ) : (
        <div className="rounded-lg border overflow-hidden">
          <div className="overflow-x-auto">
            <table className="w-full text-sm table-striped">
              <thead>
                <tr className="border-b bg-muted/50">
                  <th className="text-left font-medium text-xs text-muted-foreground px-4 py-3">User</th>
                  <th className="text-left font-medium text-xs text-muted-foreground px-4 py-3">Org Role</th>
                  {isAdmin && <th className="text-left font-medium text-xs text-muted-foreground px-4 py-3 hidden md:table-cell">Auth</th>}
                  {isAdmin && <th className="text-left font-medium text-xs text-muted-foreground px-4 py-3 hidden md:table-cell">Status</th>}
                  <th className="text-left font-medium text-xs text-muted-foreground px-4 py-3 hidden lg:table-cell">Last Active</th>
                  <th className="text-left font-medium text-xs text-muted-foreground px-4 py-3 hidden lg:table-cell">Joined</th>
                  <th className="text-right font-medium text-xs text-muted-foreground px-4 py-3">Actions</th>
                </tr>
              </thead>
              <tbody>
                {filtered.map((u) => {
                  const isYou = u.id === currentUser?.id;
                  return (
                    <UserDetailDialog key={u.id} user={u} orgId={orgId} isYou={isYou} isPlatformOwner={u.id === ownerId} isAdmin={isAdmin} canChangeRole={canManageMembers} canDeactivate={canDeactivate}>
                      <UserRow
                        user={u}
                        isYou={isYou}
                        isPlatformOwner={u.id === ownerId}
                        isAdmin={isAdmin}
                        canManageMembers={canManageMembers}
                        canDeactivate={canDeactivate}
                        orgRoles={orgRoles}
                        actions={{
                          // One toast per action, even when several overlap.
                          onChangeRole: (role) => void changeRole.mutateAsync({ userId: u.id, role }).then(
                            () => toast.success("Role updated"),
                            (err) => toast.error(failureText(err, "Failed")),
                          ),
                          onDeactivate: () => void deactivate.mutateAsync(u.id).then(
                            (result) => reportDeactivation("User", result),
                            toastDeactivateError,
                          ),
                          onForceLogout: () => void revokeSessions.mutateAsync(u.id).then(
                            () => toast.success("All sessions revoked"),
                            (err) => toast.error(failureText(err, "Failed to revoke sessions")),
                          ),
                          onDelete: () => void deleteUser.mutateAsync(u.id).then(
                            () => toast.success("User deleted"),
                            toastDeleteUserError,
                          ),
                        }}
                      />
                    </UserDetailDialog>
                  );
                })}
                {filtered.length === 0 && (
                  <tr><td colSpan={7} className="text-center py-12 text-sm font-medium text-muted-foreground">{search || filter !== "all" ? "No matching users" : "No users yet"}</td></tr>
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {isAdmin && usersData && usersData.total_pages > 1 && <Pagination page={page} totalPages={usersData.total_pages} onPageChange={setPage} />}
      {!isAdmin && membersData && memberPageCount(membersData) > 1 && <Pagination page={membersPage} totalPages={memberPageCount(membersData)} onPageChange={setMembersPage} />}

      <PendingInvites invites={pendingInvites} orgId={orgId} />
    </div>
  );
}
