import type { Organization, OrgSettings } from "@/types";

/** Settings fields that only a system admin may change. They are never part
 *  of an org admin's edit: the General tab has no inputs for them. */
export const QUOTA_KEYS = ["max_domains", "max_teams", "max_inboxes_per_domain", "max_attachment_size_mb"] as const;

const STRING_KEYS = ["default_inbox_ttl", "max_inbox_ttl", "renewal_policy", "renewal_ttl"] as const;
const BOOLEAN_KEYS = ["attachments_enabled", "enforce_sso"] as const;

/**
 * The PUT /orgs/{id}/settings body for an edit: only the fields the user
 * changed. The endpoint merges, so untouched fields (including the quotas a
 * system admin set) are left alone instead of being echoed back, which made
 * every save fail for org admins once a quota existed. A TTL the user
 * emptied is sent as "", which the server reads as "use the platform
 * default".
 */
export function diffOrgSettings(before: OrgSettings, after: OrgSettings): Partial<OrgSettings> {
  const out: Partial<OrgSettings> = {};
  for (const key of STRING_KEYS) {
    const b = (before[key] ?? "").trim();
    const a = (after[key] ?? "").trim();
    if (a !== b) out[key] = a;
  }
  for (const key of BOOLEAN_KEYS) {
    const a = after[key];
    if (a !== undefined && a !== before[key]) out[key] = a;
  }
  for (const key of QUOTA_KEYS) {
    const a = after[key];
    if (a !== undefined && a !== before[key]) out[key] = a;
  }
  return out;
}

/** The PATCH /orgs/{id} body for the name and logo: changed fields only. An
 *  emptied logo is sent as "" so it is actually removed. */
export function diffOrgIdentity(org: Pick<Organization, "name" | "logo_url">, name: string, logoUrl: string): { name?: string; logo_url?: string } {
  const out: { name?: string; logo_url?: string } = {};
  if (name.trim() !== org.name) out.name = name.trim();
  if (logoUrl.trim() !== (org.logo_url ?? "")) out.logo_url = logoUrl.trim();
  return out;
}
