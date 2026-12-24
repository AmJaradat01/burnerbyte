"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { useUnsavedChanges } from "@/components/settings/unsaved-changes";
import { useRoles } from "@/hooks/use-roles";
import { useAddOrgMember, useDeactivateMember, useDeleteUser, useRevokeUserSessions, useUpdateUser } from "@/hooks/use-org-users";
import { buildAdminUserPatch, buildProfilePatch, formFromUser, maxSessionsError, userEditMode, type UserEditForm } from "@/lib/user-edit";
import { useAuthStore } from "@/stores/auth-store";
import { userLabel, type MergedUser } from "./user-model";
import { failureText, reportDeactivation, toastDeactivateError, toastDeleteUserError } from "./user-toasts";
import { UserAccountInfo, UserAdminControls, UserDangerActions, UserOrgActions, UserProfileForm, UserProfileHeader } from "./user-detail-sections";
import { UserAuthMigration } from "./user-auth-migration";

/**
 * A user's details, opened from their row (`children` is the trigger). What
 * the viewer may edit depends on who they are: a system admin edits anyone's
 * profile, anyone edits their own, and an org admin manages a member's role.
 */
export function UserDetailDialog({ user: u, orgId, isYou, isPlatformOwner = false, isAdmin, canChangeRole, canDeactivate, children }: {
  user: MergedUser;
  orgId: string;
  isYou: boolean;
  /** The platform owner: cannot be deleted or demoted until the role is handed on. */
  isPlatformOwner?: boolean;
  isAdmin: boolean;
  canChangeRole: boolean;
  canDeactivate: boolean;
  children: React.ReactNode;
}) {
  const currentUser = useAuthStore((s) => s.user);
  const fetchMe = useAuthStore((s) => s.fetchMe);
  const { orgRoles } = useRoles();
  const [open, setOpen] = useState(false);
  // Each opening starts from a fresh body, so nothing typed last time stays.
  const [opening, setOpening] = useState(0);
  // What this viewer may edit for this user, and through which endpoint.
  // An org admin never edits another member's profile: PATCH /auth/me
  // would rename the admin themselves, and no endpoint lets an org admin
  // rename someone else. They manage the member's org role instead.
  const mode = userEditMode(isAdmin, isYou);
  // The member list carries no display preferences; for the viewer's own
  // row they come from their own account.
  const source: MergedUser = mode === "self" && currentUser ? { ...u, ...currentUser, org_role: u.org_role } : u;
  const initial = formFromUser(source);
  const [form, setForm] = useState<UserEditForm>(initial);
  const [orgRole, setOrgRole] = useState(u.org_role ?? "");

  const update = useUpdateUser(orgId);
  const addMember = useAddOrgMember(orgId);
  const deactivate = useDeactivateMember(orgId);
  const revokeSessions = useRevokeUserSessions();
  const deleteUser = useDeleteUser();

  const setField = <K extends keyof UserEditForm>(key: K, value: UserEditForm[K]) => setForm((f) => ({ ...f, [key]: value }));
  const canEditRole = !isYou && !!u.org_role && canChangeRole;
  const roleDirty = canEditRole && orgRole !== (u.org_role ?? "");
  const profileBody = mode === "platform-admin" ? buildAdminUserPatch(initial, form) : mode === "self" ? buildProfilePatch(initial, form) : {};
  const sessionsError = mode === "platform-admin" ? maxSessionsError(form.maxSessions) : null;
  const profileDirty = Object.keys(profileBody).length > 0;
  const dirty = profileDirty || roleDirty;
  useUnsavedChanges(open && dirty);
  const who = userLabel(u);

  const save = async () => {
    if (sessionsError) { toast.error(sessionsError); return; }
    try {
      await update.mutateAsync({
        userId: u.id,
        profile: profileDirty ? profileBody : undefined,
        profileTarget: mode === "org-member" ? undefined : mode,
        role: roleDirty ? orgRole : undefined,
      });
      if (profileDirty && isYou) await fetchMe();
      toast.success("User updated");
      setOpen(false);
    } catch (err) {
      toast.error(failureText(err, "Update failed"));
    }
  };

  const addToOrg = async () => {
    try {
      await addMember.mutateAsync(u.id);
      toast.success(`${who} added to organization`);
      setOpen(false);
    } catch (err) {
      toast.error(failureText(err, "Failed"));
    }
  };

  const deactivateFromOrg = async () => {
    try {
      reportDeactivation(who, await deactivate.mutateAsync(u.id));
      setOpen(false);
    } catch (err) {
      toastDeactivateError(err);
    }
  };

  const forceLogout = async () => {
    try {
      await revokeSessions.mutateAsync(u.id);
      toast.success(`All sessions revoked for ${who}`);
    } catch (err) {
      toast.error(failureText(err, "Failed"));
    }
  };

  const remove = async () => {
    try {
      await deleteUser.mutateAsync(u.id);
      toast.success(`${u.email} deleted`);
      setOpen(false);
    } catch (err) {
      toastDeleteUserError(err);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(v) => {
      setOpen(v);
      if (v) { setForm(initial); setOrgRole(u.org_role ?? ""); setOpening((n) => n + 1); }
    }}>
      <DialogTrigger asChild>{children}</DialogTrigger>
      <DialogContent className="w-[95vw] max-w-6xl max-h-[92vh] overflow-y-auto">
        <DialogHeader className="pb-2">
          <DialogTitle className="text-xl">User Details</DialogTitle>
          <DialogDescription>View and manage this user account.</DialogDescription>
        </DialogHeader>

        <div key={opening} className="space-y-6">
          <UserProfileHeader user={u} isYou={isYou} isPlatformOwner={isPlatformOwner} />

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
            <div className="space-y-6">
              <UserAccountInfo user={u} />
              <UserOrgActions user={u} isYou={isYou} canDeactivate={canDeactivate} onAddToOrg={addToOrg} onDeactivate={deactivateFromOrg} />
            </div>
            <div className="space-y-6">
              <UserProfileForm
                user={u}
                mode={mode}
                form={form}
                setField={setField}
                canEditRole={canEditRole}
                orgRole={orgRole}
                onOrgRoleChange={setOrgRole}
                orgRoles={orgRoles}
              />
            </div>
          </div>

          {/* Admin controls, full width below the two columns */}
          {isAdmin && (
            <div>
              <h3 className="text-sm font-semibold mb-3">Admin Controls</h3>
              <div className="space-y-3 bg-muted/40 rounded-lg p-4">
                <UserAdminControls form={form} setField={setField} isYou={isYou} isPlatformOwner={isPlatformOwner} sessionsError={sessionsError} />
                <div className="border-t" />
                <UserAuthMigration user={u} onDone={() => setOpen(false)} />
              </div>
            </div>
          )}

          {/* Save and the danger zone */}
          <div className="flex items-center justify-between pt-2 border-t">
            <div className="flex gap-2">
              {isAdmin && !isYou && <UserDangerActions user={u} isPlatformOwner={isPlatformOwner} onForceLogout={forceLogout} onDelete={remove} />}
            </div>
            {dirty && (
              <Button onClick={save} disabled={update.isPending || !!sessionsError} className="gap-2">
                {update.isPending ? "Saving…" : "Save Changes"}
              </Button>
            )}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
