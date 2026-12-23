import type { QueryClient, QueryKey } from "@tanstack/react-query";
import type { PaginatedResponse } from "@/types";

/**
 * Removes one row from a cached list page before the server confirms, for a
 * mutation's onMutate. Returns what onError needs to roll back.
 */
export async function removeFromCachedPage<T extends { id: string }>(
  qc: QueryClient,
  cancelKey: QueryKey,
  pageKey: QueryKey,
  id: string,
): Promise<{ prev: unknown; key: QueryKey }> {
  await qc.cancelQueries({ queryKey: cancelKey });
  const prev = qc.getQueryData(pageKey);
  qc.setQueryData(pageKey, (old: PaginatedResponse<T> | undefined) =>
    old ? { ...old, data: old.data.filter((x) => x.id !== id) } : old,
  );
  return { prev, key: pageKey };
}

/** Puts a page back after a failed optimistic removal. */
export function restoreCachedPage(qc: QueryClient, ctx: { prev: unknown; key: QueryKey } | undefined) {
  if (ctx?.prev) qc.setQueryData(ctx.key, ctx.prev);
}
