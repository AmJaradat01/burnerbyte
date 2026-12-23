import { ApiError } from "@/lib/api";
import { errorMessage } from "@/lib/errors";
import { chunk } from "@/lib/selection";
import type { BulkItemResult, BulkItemStatus, BulkResult } from "@/types";

/** The inbox and email bulk endpoints take at most this many ids a request. */
export const BULK_ID_LIMIT = 100;

/** Response of one bulk request, or the reason it failed as a whole. */
type Send = (ids: string[]) => Promise<BulkResult>;

/**
 * Run a bulk action over any number of ids, a request-sized chunk at a time,
 * and combine the per-id results. A chunk whose request fails as a whole (the
 * network, a 5xx) marks its ids failed with the error and the rest go on; a
 * 4xx that is about the request itself (bad action, no permission to use
 * the route) stops the run, since every other chunk would fail the same way.
 */
export async function runBulk(
  action: string,
  ids: readonly string[],
  send: Send,
  onProgress?: (done: number, total: number) => void,
  size = BULK_ID_LIMIT,
): Promise<BulkResult> {
  const unique = Array.from(new Set(ids));
  const results: BulkItemResult[] = [];
  let done = 0;
  onProgress?.(0, unique.length);
  for (const part of chunk(unique, size)) {
    try {
      const res = await send(part);
      results.push(...(res.results ?? []));
    } catch (err) {
      if (err instanceof ApiError && err.status >= 400 && err.status < 500 && err.status !== 408 && err.status !== 429) {
        throw err;
      }
      const message = errorMessage(err, "The request failed");
      results.push(...part.map((id) => ({ id, status: "failed" as const, error: message })));
    }
    done += part.length;
    onProgress?.(done, unique.length);
  }
  return combineResults(action, results);
}

export function combineResults(action: string, results: readonly BulkItemResult[]): BulkResult {
  const count = (s: BulkItemStatus) => results.filter((r) => r.status === s).length;
  return {
    action,
    results: [...results],
    ok: count("ok"),
    forbidden: count("forbidden"),
    not_found: count("not_found"),
    failed: count("failed"),
  };
}

const STATUS_TEXT: Record<Exclude<BulkItemStatus, "ok">, string> = {
  forbidden: "You do not have permission",
  not_found: "Not found (already gone, or not yours)",
  failed: "Could not be processed",
};

export interface BulkFailure {
  id: string;
  label: string;
  status: Exclude<BulkItemStatus, "ok">;
  reason: string;
}

/** Ids that were not processed, with a readable label and reason each. */
export function bulkFailures(res: BulkResult, labelFor: (id: string) => string | undefined): BulkFailure[] {
  return res.results
    .filter((r): r is BulkItemResult & { status: Exclude<BulkItemStatus, "ok"> } => r.status !== "ok")
    .map((r) => ({
      id: r.id,
      label: labelFor(r.id) ?? r.id,
      status: r.status,
      reason: r.error || STATUS_TEXT[r.status],
    }));
}

function plural(n: number, one: string, many: string) {
  return `${n} ${n === 1 ? one : many}`;
}

/**
 * One-line summary, e.g. "3 emails deleted, 1 not found, 2 not permitted".
 * `noun` is [singular, plural]; `verb` the past participle of the action.
 */
export function summarizeBulk(res: BulkResult, noun: [string, string], verb: string): string {
  const parts = [`${plural(res.ok, noun[0], noun[1])} ${verb}`];
  if (res.not_found) parts.push(`${res.not_found} not found`);
  if (res.forbidden) parts.push(`${res.forbidden} not permitted`);
  if (res.failed) parts.push(`${res.failed} failed`);
  return parts.join(", ");
}

/** Ids the action succeeded for, e.g. to drop deleted rows from a selection. */
export function succeededIds(res: BulkResult): string[] {
  return res.results.filter((r) => r.status === "ok").map((r) => r.id);
}

/** Ids that are gone for good (deleted now or already), for pruning a selection after a delete. */
export function goneIds(res: BulkResult): string[] {
  return res.results.filter((r) => r.status === "ok" || r.status === "not_found").map((r) => r.id);
}
