import { api } from "@/lib/api";
import type { PaginatedResponse } from "@/types";

/** The largest page the API serves; larger per_page values are clamped to it. */
export const MAX_PER_PAGE = 100;

/** Hard stop for fetchAllPages so a misbehaving server cannot loop forever. */
const DEFAULT_MAX_PAGES = 500;

export type PageFetcher<T> = (page: number, perPage: number) => Promise<Partial<PaginatedResponse<T>> | undefined>;

/**
 * Walk a paginated endpoint until every item is loaded. Use it where a
 * complete list is required (switchers, selects, "is this already assigned"
 * checks); render long lists with a paginated table instead.
 *
 * It stops at the server's total_pages when given, otherwise on the first
 * short or empty page, and never asks for more than maxPages pages.
 */
export async function fetchAllPages<T>(
  fetchPage: PageFetcher<T>,
  { perPage = MAX_PER_PAGE, maxPages = DEFAULT_MAX_PAGES }: { perPage?: number; maxPages?: number } = {},
): Promise<T[]> {
  const size = Math.min(Math.max(1, Math.floor(perPage)), MAX_PER_PAGE);
  const items: T[] = [];
  for (let page = 1; page <= maxPages; page++) {
    const res = await fetchPage(page, size);
    const data = res?.data ?? [];
    items.push(...data);
    const totalPages = res?.total_pages;
    if (typeof totalPages === "number") {
      if (page >= totalPages) break;
    } else if (data.length < size) {
      break;
    }
    if (data.length === 0) break;
  }
  return items;
}

/** GET every page of a paginated API list. Extra query params are kept. */
export function listAll<T>(path: string, params: Record<string, string> = {}): Promise<T[]> {
  return fetchAllPages<T>((page, perPage) =>
    api.get<PaginatedResponse<T>>(path, { ...params, page: String(page), per_page: String(perPage) }),
  );
}

/** Keep a page number inside 1..totalPages (a page can vanish after a delete). */
export function clampPage(page: number, totalPages: number | undefined): number {
  const last = Math.max(1, totalPages ?? 1);
  if (!Number.isFinite(page) || page < 1) return 1;
  return Math.min(Math.floor(page), last);
}
