/** Result of POST .../members/bulk-add and .../members/bulk-remove. */
export interface BulkMemberResult {
  added_count?: number;
  removed_count?: number;
  skipped?: { identifier: string; reason: string }[] | null;
  failed?: { identifier: string; reason: string }[] | null;
}

/** The API's cap on one bulk member request. */
export const BULK_MEMBER_LIMIT = 100;

const EMAIL_RE = /^[^\s@,;]+@[^\s@,;]+\.[^\s@,;]+$/;

/**
 * Split pasted text (commas, semicolons, whitespace or new lines) into
 * lower-cased, de-duplicated addresses, separating out entries that are not
 * addresses so the form can point at them.
 */
export function parseEmailList(text: string): { emails: string[]; invalid: string[] } {
  const emails: string[] = [];
  const invalid: string[] = [];
  const seen = new Set<string>();
  for (const raw of text.split(/[\s,;]+/)) {
    const v = raw.trim().toLowerCase();
    if (!v || seen.has(v)) continue;
    seen.add(v);
    if (EMAIL_RE.test(v)) emails.push(v);
    else invalid.push(raw.trim());
  }
  return { emails, invalid };
}

/** One-line summary of a bulk member result for a toast. */
export function summarizeBulkResult(res: BulkMemberResult | undefined, verb: "added" | "removed"): string {
  const done = (verb === "added" ? res?.added_count : res?.removed_count) ?? 0;
  const skipped = res?.skipped?.length ?? 0;
  const failed = res?.failed?.length ?? 0;
  const parts = [`${done} ${done === 1 ? "member" : "members"} ${verb}`];
  if (skipped > 0) parts.push(`${skipped} skipped`);
  if (failed > 0) parts.push(`${failed} failed`);
  return parts.join(", ");
}
