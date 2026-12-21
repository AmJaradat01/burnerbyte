import type { SystemStats } from "@/types";

const NUMERIC_KEYS: (keyof SystemStats)[] = [
  "total_users", "total_teams", "total_domains", "total_emails", "total_inboxes", "active_inboxes",
  "total_sessions", "total_inboxes_created", "storage_used_bytes", "total_webhooks", "total_api_keys",
];

/**
 * Extracts platform statistics from an /ws/admin-stats message
 * ({"type":"admin.stats","data":{...}}). These are platform-wide totals across
 * every organization, so they belong only in a section labelled as such and
 * never in an organization's own numbers. Returns null for anything else.
 */
export function parseAdminStatsMessage(msg: unknown): SystemStats | null {
  if (!msg || typeof msg !== "object") return null;
  const { type, data } = msg as { type?: unknown; data?: unknown };
  if (type !== "admin.stats" || !data || typeof data !== "object") return null;
  const src = data as Record<string, unknown>;
  const out = {} as SystemStats;
  for (const key of NUMERIC_KEYS) {
    const v = src[key];
    out[key] = typeof v === "number" && Number.isFinite(v) ? v : 0;
  }
  return out;
}

/** Only system admins may open the platform stats stream; the server closes
 *  it with 4403 for anyone else. */
export function canStreamPlatformStats(user: { is_system_admin?: boolean } | null | undefined): boolean {
  return !!user?.is_system_admin;
}
