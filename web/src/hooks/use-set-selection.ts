"use client";

import { useCallback, useState } from "react";

/**
 * A set of selected keys (permissions, scopes) with the operations the
 * permission pickers need: toggle one, and add or remove a whole group.
 */
export function useSetSelection(initial: Iterable<string> = []) {
  const [selected, setSelected] = useState<Set<string>>(() => new Set(initial));

  const toggle = useCallback((key: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }, []);

  const selectAll = useCallback((keys: string[]) => {
    setSelected((prev) => {
      const next = new Set(prev);
      for (const k of keys) next.add(k);
      return next;
    });
  }, []);

  const deselectAll = useCallback((keys: string[]) => {
    setSelected((prev) => {
      const next = new Set(prev);
      for (const k of keys) next.delete(k);
      return next;
    });
  }, []);

  return { selected, setSelected, toggle, selectAll, deselectAll };
}
