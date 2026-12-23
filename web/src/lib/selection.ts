import type { APIKey } from "@/types";

/** Keys that can still be revoked (not revoked already). */
export function revocableKeyIds(keys: readonly APIKey[]): string[] {
  return keys.filter((k) => !k.revoked_at).map((k) => k.id);
}

/** Bulk endpoints accept at most this many ids per request. */
export const BULK_DOMAIN_LIMIT = 50;

/** Split ids into request-sized chunks, preserving order. */
export function chunk<T>(items: readonly T[], size: number): T[][] {
  const n = Math.max(1, Math.floor(size));
  const out: T[][] = [];
  for (let i = 0; i < items.length; i += n) out.push(items.slice(i, i + n));
  return out;
}

/** Toggle every id in `ids` on or off in `selected`, returning a new set. */
export function setMany(selected: ReadonlySet<string>, ids: readonly string[], on: boolean): Set<string> {
  const next = new Set(selected);
  for (const id of ids) {
    if (on) next.add(id);
    else next.delete(id);
  }
  return next;
}

/** How much of a page is selected, for a select-all checkbox. */
export function pageSelectionState(selected: ReadonlySet<string>, pageIds: readonly string[]): "none" | "some" | "all" {
  if (pageIds.length === 0) return "none";
  let n = 0;
  for (const id of pageIds) if (selected.has(id)) n++;
  if (n === 0) return "none";
  return n === pageIds.length ? "all" : "some";
}

/**
 * Shift-click range selection: set every id between the anchor (the last
 * row clicked) and the target, inclusive and in either direction, to `on`.
 * With no anchor on the page, only the target changes.
 */
export function selectRange(
  selected: ReadonlySet<string>,
  orderedIds: readonly string[],
  anchorId: string | null,
  targetId: string,
  on: boolean,
): Set<string> {
  const to = orderedIds.indexOf(targetId);
  const from = anchorId === null ? -1 : orderedIds.indexOf(anchorId);
  if (to === -1) return new Set(selected);
  if (from === -1) return setMany(selected, [targetId], on);
  const [lo, hi] = from <= to ? [from, to] : [to, from];
  return setMany(selected, orderedIds.slice(lo, hi + 1), on);
}

/** Drop ids that are no longer listed anywhere the selection can act on. */
export function pruneSelection(selected: ReadonlySet<string>, removed: Iterable<string>): Set<string> {
  const next = new Set(selected);
  for (const id of removed) next.delete(id);
  return next;
}
