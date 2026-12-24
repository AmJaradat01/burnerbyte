import { Activity, FolderOpen, HardDrive, Key, Send, Settings, Shield, Users, type LucideIcon } from "lucide-react";

/**
 * The sections of the settings page, in display order. Org sections need an
 * organization; platform sections are for system admins only and work without
 * one, so a system admin can manage the platform with no org of their own.
 */
export type SettingsSectionKey = "general" | "users" | "roles" | "sso" | "storage" | "files" | "events" | "system";

export interface SettingsSection {
  key: SettingsSectionKey;
  label: string;
  description: string;
  icon: LucideIcon;
  group: "organization" | "platform";
}

export const SETTINGS_SECTIONS: readonly SettingsSection[] = [
  { key: "general", label: "General", description: "Name, branding and policies", icon: Settings, group: "organization" },
  { key: "users", label: "Users", description: "Members, invites and access", icon: Users, group: "organization" },
  { key: "roles", label: "Roles", description: "Org and team roles", icon: Shield, group: "platform" },
  { key: "sso", label: "SSO", description: "Single sign-on providers", icon: Key, group: "platform" },
  { key: "storage", label: "Storage", description: "Storage providers and the platform owner", icon: HardDrive, group: "platform" },
  { key: "files", label: "Stored files", description: "Every stored file and moves between providers", icon: FolderOpen, group: "platform" },
  { key: "events", label: "Event delivery", description: "Webhooks, audit and live updates of received mail", icon: Send, group: "platform" },
  { key: "system", label: "System", description: "Platform settings and health", icon: Activity, group: "platform" },
];

/** Older links used the tab values of the previous settings layout. */
const ALIASES: Record<string, SettingsSectionKey> = { overview: "system" };

export const SECTION_PARAM = "section";

/** The sections this viewer may open, in display order. */
export function visibleSections({ hasOrg, isSysAdmin }: { hasOrg: boolean; isSysAdmin: boolean }): SettingsSection[] {
  return SETTINGS_SECTIONS.filter((s) => (s.group === "organization" ? hasOrg : isSysAdmin));
}

/**
 * The section to show for a requested key: the request itself when the viewer
 * may open it (aliases included), otherwise the default section: General for
 * an org admin, System for a system admin with no organization. Returns null
 * only when nothing is visible.
 */
export function resolveSection(requested: string | null | undefined, visible: SettingsSection[]): SettingsSectionKey | null {
  if (visible.length === 0) return null;
  const key = requested ? (ALIASES[requested] ?? requested) : null;
  const match = key ? visible.find((s) => s.key === key) : undefined;
  const fallback = visible.find((s) => s.key === "general") ?? visible.find((s) => s.key === "system") ?? visible[0];
  return (match ?? fallback).key;
}

/** The settings URL for a section, keeping any other query parameters. */
export function sectionHref(key: SettingsSectionKey, currentSearch = ""): string {
  const params = new URLSearchParams(currentSearch);
  params.set(SECTION_PARAM, key);
  return `/settings?${params.toString()}`;
}

/** How many of the given sections fall in each group, organization first; for the page placeholder. */
export function navGroupSizes(sections: readonly SettingsSection[]): number[] {
  return (["organization", "platform"] as const)
    .map((g) => sections.filter((s) => s.group === g).length)
    .filter((n) => n > 0);
}
