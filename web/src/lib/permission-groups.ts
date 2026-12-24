import type { PermissionInfo } from "@/hooks/use-roles";

/** Permissions of one area (inboxes, webhooks, ...), for grouped pickers. */
export interface PermissionGroup {
  key: string;
  name: string;
  permissions: PermissionInfo[];
}

const GROUP_LABEL_MAP: Record<string, string> = {
  settings: "Settings",
  members: "Members",
  domains: "Domains",
  teams: "Teams",
  audit: "Audit",
  analytics: "Analytics",
  webhooks: "Webhooks",
  apikeys: "API Keys",
  inboxes: "Inboxes",
  emails: "Emails",
};

/** The area of a permission key: "team.inboxes.view" → "inboxes". */
export function extractGroupKey(permKey: string): string {
  const parts = permKey.split(".");
  return parts.length >= 2 ? parts[1] : "other";
}

/** Display name of an area. */
export function groupLabel(key: string): string {
  return GROUP_LABEL_MAP[key] ?? key.charAt(0).toUpperCase() + key.slice(1);
}

/** Groups permissions by area, areas sorted by key, permissions in input order. */
export function groupPermissions(permissions: PermissionInfo[]): PermissionGroup[] {
  const map = new Map<string, PermissionInfo[]>();
  for (const p of permissions) {
    const key = extractGroupKey(p.key);
    if (!map.has(key)) map.set(key, []);
    map.get(key)!.push(p);
  }
  return Array.from(map.entries())
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, perms]) => ({ key, name: groupLabel(key), permissions: perms }));
}

/** Permission key → label, for showing a key's scopes by name. */
export function buildScopeLabelMap(permissions: PermissionInfo[]): Map<string, string> {
  const m = new Map<string, string>();
  for (const p of permissions) m.set(p.key, p.label);
  return m;
}
