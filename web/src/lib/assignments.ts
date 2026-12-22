import type { DomainAssignment } from "@/types";

export const ACCESS_LEVELS = [
  { value: "full", label: "Full", description: "Create, read and delete inboxes" },
  { value: "create_inbox", label: "Create inbox", description: "Create and read inboxes" },
  { value: "read_only", label: "Read only", description: "Read existing inboxes only" },
] as const;

export function accessLabel(level: string): string {
  return ACCESS_LEVELS.find((l) => l.value === level)?.label ?? level;
}

/**
 * Seconds in a simple Go-style duration (h, m, s units, e.g. 24h, 1h30m),
 * or null when it is not one.
 */
export function parseTTL(v: string): number | null {
  const m = /^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$/.exec(v.trim());
  if (!m || !v.trim()) return null;
  return Number(m[1] ?? 0) * 3600 + Number(m[2] ?? 0) * 60 + Number(m[3] ?? 0);
}

/** A positive duration the API accepts as a TTL. */
export function isValidTTL(v: string): boolean {
  const secs = parseTTL(v);
  return secs !== null && secs > 0;
}

export interface AssignmentForm {
  accessLevel: string;
  attachments: string;
  maxTTL: string;
}

export function assignmentForm(a: DomainAssignment): AssignmentForm {
  return {
    accessLevel: a.access_level,
    attachments: a.settings?.attachments_enabled ?? "inherit",
    maxTTL: a.settings?.max_inbox_ttl ?? "",
  };
}

/**
 * The PATCH body for an assignment edit: only fields that changed, and only
 * those the caller may change. access_level and attachments are org-level
 * (org.domains.manage); a team lead (team.domains.manage) may only narrow the
 * max TTL. An empty TTL clears the override ("" means inherit to the API).
 */
export function assignmentPatch(
  before: AssignmentForm,
  after: AssignmentForm,
  { orgLevel, teamLevel }: { orgLevel: boolean; teamLevel: boolean },
): { access_level?: string; settings?: { attachments_enabled?: string; max_inbox_ttl?: string } } | null {
  const body: { access_level?: string; settings?: { attachments_enabled?: string; max_inbox_ttl?: string } } = {};
  const settings: { attachments_enabled?: string; max_inbox_ttl?: string } = {};
  if (orgLevel && after.accessLevel !== before.accessLevel) body.access_level = after.accessLevel;
  if (orgLevel && after.attachments !== before.attachments) settings.attachments_enabled = after.attachments;
  if ((teamLevel || orgLevel) && after.maxTTL.trim() !== before.maxTTL.trim()) settings.max_inbox_ttl = after.maxTTL.trim();
  if (Object.keys(settings).length > 0) body.settings = settings;
  return Object.keys(body).length > 0 ? body : null;
}

/**
 * The label of a /my/domains entry in the create-inbox picker. The listing has
 * one entry per team a domain is assigned to, so when the same domain appears
 * more than once the team name tells the entries apart.
 */
export function myDomainLabel(a: DomainAssignment, all: readonly DomainAssignment[]): string {
  const name = a.domain_name || a.domain_id;
  const shared = all.filter((o) => (o.domain_name || o.domain_id) === name).length > 1;
  if (!shared) return name;
  return `${name} (${a.team_name || a.team_id})`;
}
