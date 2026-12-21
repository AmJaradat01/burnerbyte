"use client";

import { useMemo } from "react";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import { canAnyTeam, canOrg, canTeam, type PermissionContext } from "@/lib/permissions";

/**
 * The caller's effective permissions in the current org: org role, team
 * roles and the system-admin bypass, with the same rules as the backend.
 */
export function usePermissions() {
  const isSystemAdmin = useAuthStore((s) => !!s.user?.is_system_admin);
  const orgPermissions = useOrgStore((s) => s.permissions);
  const teamPermissions = useOrgStore((s) => s.teamPermissions);
  const roleLoaded = useOrgStore((s) => s.roleLoaded);

  return useMemo(() => {
    const ctx: PermissionContext = { isSystemAdmin, orgPermissions, teamPermissions };
    return {
      ctx,
      isSystemAdmin,
      /** Permissions are known (or irrelevant, for a system admin). */
      loaded: roleLoaded || isSystemAdmin,
      can: (key: string) => canOrg(ctx, key),
      canTeam: (teamId: string | null | undefined, key: string) => canTeam(ctx, teamId, key),
      canAnyTeam: (key: string) => canAnyTeam(ctx, key),
    };
  }, [isSystemAdmin, orgPermissions, teamPermissions, roleLoaded]);
}
