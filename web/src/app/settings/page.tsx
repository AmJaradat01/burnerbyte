"use client";

import { Suspense } from "react";
import { NoAccessState } from "@/components/no-access-state";
import { NoOrgState } from "@/components/no-org-state";
import { useOrgStore } from "@/stores/org-store";
import { useAuthStore } from "@/stores/auth-store";
import { SettingsBodySkeleton } from "@/components/skeletons/page-skeletons";
import { SettingsLoading } from "@/components/settings/settings-loading";
import { Settings } from "lucide-react";
import type { Organization } from "@/types";
import { UnifiedUsersTab } from "@/components/settings/unified-users-tab";
import { RolesTab } from "@/components/settings/roles-tab";
import { GeneralSection } from "@/components/settings/general-section";
import { SSOProvidersSection } from "@/components/settings/sso/sso-providers-section";
import { SystemSection } from "@/components/settings/system/system-section";
import { StorageSection } from "@/components/settings/storage/storage-section";
import { StoredFilesSection } from "@/components/settings/files/stored-files-section";
import { EventDeliverySection } from "@/components/settings/system/event-delivery-section";
import { SettingsNav } from "@/components/settings/settings-nav";
import { UnsavedChangesProvider } from "@/components/settings/unsaved-changes";
import { navGroupSizes, visibleSections, type SettingsSectionKey } from "@/components/settings/settings-sections";
import { useSettingsSection } from "@/hooks/use-settings-section";

export default function SettingsPage() {
  const { currentOrg, fetchOrgs, hasPermission, roleLoaded } = useOrgStore();
  const user = useAuthStore((s) => s.user);
  const isAdmin = hasPermission("org.settings.manage") || user?.is_system_admin;
  // Until the role is loaded an empty permission list means "unknown".
  if (!isAdmin) return roleLoaded ? <NoAccessState what="the organization's settings" /> : <SettingsLoading />;

  const isSysAdmin = user?.is_system_admin ?? false;
  // Org-scoped settings (General, Users) need an organization; platform settings
  // (Roles, SSO, Storage, Stored files, Event delivery, System) do not, so a system admin can manage the platform with
  // no org of their own.
  if (!currentOrg && !isSysAdmin) return <NoOrgState />;

  return (
    <div className="space-y-6">
      <header className="flex items-center gap-3">
        <div className="h-9 w-9 rounded-lg bg-muted flex items-center justify-center shrink-0" aria-hidden="true">
          <Settings className="h-4 w-4 text-muted-foreground" />
        </div>
        <div className="min-w-0">
          <h1 className="text-headline">Settings</h1>
          <p className="text-sm text-muted-foreground">Manage your organization, members, and system configuration.</p>
        </div>
      </header>
      {/* useSearchParams needs a Suspense boundary for the static build. */}
      <Suspense fallback={<SettingsBodySkeleton navGroups={navGroupSizes(visibleSections({ hasOrg: !!currentOrg, isSysAdmin }))} />}>
        <UnsavedChangesProvider>
          <SettingsBody org={currentOrg} isSysAdmin={isSysAdmin} onOrgSaved={fetchOrgs} />
        </UnsavedChangesProvider>
      </Suspense>
    </div>
  );
}

function SettingsBody({ org, isSysAdmin, onOrgSaved }: { org: Organization | null; isSysAdmin: boolean; onOrgSaved: () => void | Promise<void> }) {
  const sections = visibleSections({ hasOrg: !!org, isSysAdmin });
  const { active, select } = useSettingsSection(sections);
  if (!active) return null;
  const current = sections.find((s) => s.key === active)!;

  return (
    <div className="grid gap-6 lg:grid-cols-[220px_minmax(0,1fr)] lg:items-start">
      <div className="lg:sticky lg:top-6">
        <SettingsNav sections={sections} active={active} onSelect={select} />
      </div>
      <section aria-labelledby="settings-section-title" className="min-w-0">
        <h2 id="settings-section-title" className="sr-only">{current.label}</h2>
        <SectionContent section={active} org={org} onOrgSaved={onOrgSaved} />
      </section>
    </div>
  );
}

function SectionContent({ section, org, onOrgSaved }: { section: SettingsSectionKey; org: Organization | null; onOrgSaved: () => void | Promise<void> }) {
  switch (section) {
    case "general":
      return org ? <GeneralSection org={org} onSaved={onOrgSaved} /> : null;
    case "users":
      return org ? <UnifiedUsersTab orgId={org.id} /> : null;
    case "roles":
      return <RolesTab />;
    case "sso":
      return <SSOProvidersSection />;
    case "storage":
      return <StorageSection />;
    case "files":
      return <StoredFilesSection />;
    case "events":
      return <EventDeliverySection />;
    case "system":
      return <SystemSection />;
  }
}
