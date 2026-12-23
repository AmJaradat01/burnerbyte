"use client";

import { useCallback, useMemo, useRef, useState } from "react";
import { pageSelectionState, pruneSelection, selectRange, setMany } from "@/lib/selection";

/**
 * Row selection for a paged list with bulk actions: toggle one row, shift
 * toggle a range from the last row clicked, and select or clear the whole
 * page. The selection is kept across pages and dropped when `resetKey`
 * changes (a new filter is a new list); the caller prunes ids that are gone.
 */
export function useBulkSelection(pageIds: readonly string[], resetKey = "") {
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const anchor = useRef<string | null>(null);
  const [key, setKey] = useState(resetKey);
  if (key !== resetKey) {
    setKey(resetKey);
    setSelected(new Set());
  }

  const toggle = useCallback((id: string, shift = false) => {
    setSelected((prev) => {
      const on = !prev.has(id);
      const next = shift ? selectRange(prev, pageIds, anchor.current, id, on) : setMany(prev, [id], on);
      anchor.current = id;
      return next;
    });
  }, [pageIds]);

  const pageState = useMemo(() => pageSelectionState(selected, pageIds), [selected, pageIds]);

  const togglePage = useCallback(() => {
    setSelected((prev) => setMany(prev, pageIds, pageSelectionState(prev, pageIds) !== "all"));
  }, [pageIds]);

  const clear = useCallback(() => {
    anchor.current = null;
    setSelected(new Set());
  }, []);

  const prune = useCallback((ids: Iterable<string>) => {
    setSelected((prev) => pruneSelection(prev, ids));
  }, []);

  return { selected, count: selected.size, toggle, togglePage, pageState, clear, prune };
}
