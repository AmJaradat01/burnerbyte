"use client";

import { useMemo } from "react";
import { useOrgStore } from "@/stores/org-store";
import { usePermissions } from "@/hooks/use-permissions";
import { visibleManageHrefs, type NavHref } from "@/lib/permissions";

/** The management pages the signed-in user can use in the current org. */
export function useManageNav(): NavHref[] {
  const { ctx } = usePermissions();
  const hasOrg = useOrgStore((s) => !!s.currentOrg);
  return useMemo(() => visibleManageHrefs(ctx, hasOrg), [ctx, hasOrg]);
}
