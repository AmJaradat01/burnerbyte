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
