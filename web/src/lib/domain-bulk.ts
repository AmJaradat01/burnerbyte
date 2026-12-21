/** Shapes returned by the domain bulk endpoints (internal/domain/domain.go). */
export interface BulkFailItem {
  domain_id: string;
  reason: string;
}

export interface BulkVerifyItem {
  domain_id: string;
  domain_name: string;
  mx_verified: boolean;
  txt_verified: boolean;
  spf_verified: boolean;
  status: string;
}

export interface BulkVerifyResult {
  results: BulkVerifyItem[] | null;
  failed: BulkFailItem[] | null;
}

export interface BulkDeleteResult {
  deleted_count: number;
  skipped: BulkFailItem[] | null;
  failed: BulkFailItem[] | null;
}

/** Combine the results of several chunked bulk-verify requests. */
export function mergeVerifyResults(parts: readonly (BulkVerifyResult | undefined)[]): { results: BulkVerifyItem[]; failed: BulkFailItem[] } {
  return {
    results: parts.flatMap((p) => p?.results ?? []),
    failed: parts.flatMap((p) => p?.failed ?? []),
  };
}

/** Combine the results of several chunked bulk-delete requests. */
export function mergeDeleteResults(parts: readonly (BulkDeleteResult | undefined)[]): { deleted_count: number; skipped: BulkFailItem[]; failed: BulkFailItem[] } {
  return {
    deleted_count: parts.reduce((n, p) => n + (p?.deleted_count ?? 0), 0),
    skipped: parts.flatMap((p) => p?.skipped ?? []),
    failed: parts.flatMap((p) => p?.failed ?? []),
  };
}

function plural(n: number, one: string, many = `${one}s`) {
  return `${n} ${n === 1 ? one : many}`;
}

/** One-line summary for a bulk verify: fully verified vs still pending vs errors. */
export function summarizeVerify(res: { results: readonly BulkVerifyItem[]; failed: readonly BulkFailItem[] }): string {
  const verified = res.results.filter((r) => r.mx_verified && r.txt_verified).length;
  const pending = res.results.length - verified;
  const parts = [`${plural(verified, "domain")} verified`];
  if (pending) parts.push(`${pending} still pending`);
  if (res.failed.length) parts.push(`${res.failed.length} failed`);
  return parts.join(", ");
}

/** One-line summary for a bulk delete. */
export function summarizeDelete(res: { deleted_count: number; skipped: readonly BulkFailItem[]; failed: readonly BulkFailItem[] }): string {
  const parts = [`${plural(res.deleted_count, "domain")} deleted`];
  if (res.skipped.length) parts.push(`${res.skipped.length} skipped`);
  if (res.failed.length) parts.push(`${res.failed.length} failed`);
  return parts.join(", ");
}
