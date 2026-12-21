export type AuditExportFormat = "csv" | "json";

/** Audit log filters as the audit page holds them (dates as YYYY-MM-DD). */
export interface AuditExportFilters {
  action?: string;
  actor_email?: string;
  resource_type?: string;
  resource_name?: string;
  date_from?: string;
  date_to?: string;
}

/**
 * Query string for GET /orgs/{org}/audit/export. Empty filters are left out;
 * dates become RFC 3339, with date_to covering the whole selected day, the
 * same way the audit list query treats them.
 */
export function auditExportParams(format: AuditExportFormat, f: AuditExportFilters): URLSearchParams {
  const p = new URLSearchParams({ format });
  const set = (k: string, v: string | undefined) => { if (v && v.trim()) p.set(k, v.trim()); };
  set("action", f.action);
  set("actor_email", f.actor_email);
  set("resource_type", f.resource_type);
  set("resource_name", f.resource_name);
  if (f.date_from) p.set("date_from", new Date(f.date_from).toISOString());
  if (f.date_to) p.set("date_to", new Date(`${f.date_to}T23:59:59`).toISOString());
  return p;
}

/** File name for a download, e.g. audit-acme-20260102-150405.csv. */
export function auditExportFilename(format: AuditExportFormat, orgSlug: string | undefined, now: Date = new Date()): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
  const slug = (orgSlug ?? "").replace(/[^a-z0-9-]/gi, "").toLowerCase();
  return `audit-${slug ? `${slug}-` : ""}${stamp}.${format}`;
}
