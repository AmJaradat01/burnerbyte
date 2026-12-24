"use client";

import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import { SettingsPageSkeleton } from "@/components/skeletons/page-skeletons";
import { navGroupSizes, visibleSections } from "./settings-sections";

/**
 * The settings placeholder with a section list shaped like the one the viewer
 * will get (an org admin sees two sections, a system admin up to five), so the
 * list does not grow or shrink when the page arrives.
 */
export function SettingsLoading() {
  const isSysAdmin = useAuthStore((s) => !!s.user?.is_system_admin);
  const hasOrg = useOrgStore((s) => !!s.currentOrg);
  return <SettingsPageSkeleton navGroups={navGroupSizes(visibleSections({ hasOrg, isSysAdmin }))} />;
}
