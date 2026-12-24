"use client";

import { useEffect, useRef, useState } from "react";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { storageKeys } from "@/hooks/use-storage-providers";
import {
  filterKey, filterParams, isFinal,
  type FileFilter, type FileSort, type ItemState, type MigrationItem, type MigrationList, type MigrationProgress,
  type MoveAction, type StorageMigration, type StorageProviderSummary, type StoredFilePage, type StoredFileTotals, type TypeGroup,
} from "@/lib/stored-files";

const BASE = "/admin/storage";

export const storedFileKeys = {
  all: ["stored-files"] as const,
  page: (key: string, cursor: string) => ["stored-files", "page", key, cursor] as const,
  totals: (key: string) => ["stored-files", "totals", key] as const,
  choices: ["stored-files", "choices"] as const,
  // The same queries as Settings → Storage, so a change made on either page
  // (activating a provider, handing the owner role on) shows on both.
  providers: storageKeys.providers(),
  owner: storageKeys.owner(),
  moves: ["storage-moves"] as const,
  move: (id: string) => ["storage-moves", "progress", id] as const,
  items: (id: string, state: ItemState) => ["storage-moves", "items", id, state] as const,
};

/** How often a running move's progress is polled. */
export const PROGRESS_POLL_MS = 2000;

/**
 * One keyset page of stored files. Pages are walked with a stack of cursors:
 * Next pushes the page's next_cursor, Previous pops back. A new filter or sort
 * starts again at the first page.
 */
export function useStoredFiles(filter: FileFilter, sort: FileSort, limit = 50) {
  const key = filterKey(filter, sort);
  const [state, setState] = useState<{ key: string; cursors: string[] }>({ key, cursors: [""] });
  // A different filter is a different list: back to its first page.
  const cursors = state.key === key ? state.cursors : [""];
  if (state.key !== key) setState({ key, cursors: [""] });
  const cursor = cursors[cursors.length - 1];

  const query = useQuery({
    queryKey: [...storedFileKeys.page(key, cursor), limit],
    queryFn: () => api.get<StoredFilePage>(`${BASE}/files`, {
      ...filterParams(filter), sort, limit: String(limit), ...(cursor ? { cursor } : {}),
    }),
    placeholderData: keepPreviousData,
  });

  const next = () => {
    const nc = query.data?.next_cursor;
    if (!nc) return;
    setState((s) => ({ key, cursors: [...(s.key === key ? s.cursors : [""]), nc] }));
  };
  const prev = () => {
    setState((s) => ({ key, cursors: s.cursors.length > 1 ? s.cursors.slice(0, -1) : [""] }));
  };

  return {
    ...query,
    pageIndex: cursors.length,
    hasNext: !!query.data?.next_cursor && !query.isPlaceholderData,
    hasPrev: cursors.length > 1,
    next,
    prev,
  };
}

/** How many files match the filter and their bytes, per provider too. */
export function useStoredFileTotals(filter: FileFilter) {
  return useQuery({
    queryKey: storedFileKeys.totals(filterKey(filter)),
    queryFn: () => api.get<StoredFileTotals>(`${BASE}/files/totals`, filterParams(filter)),
    placeholderData: keepPreviousData,
  });
}

/** The organizations and file types the filters offer. */
export function useFileFilterChoices() {
  return useQuery({
    queryKey: storedFileKeys.choices,
    queryFn: () => api.get<{ orgs: { id: string; name: string }[]; type_groups: TypeGroup[] }>(`${BASE}/files/orgs`),
    staleTime: 60_000,
  });
}

export function useStorageProviders() {
  return useQuery({
    queryKey: storedFileKeys.providers,
    queryFn: async () => (await api.get<{ providers: StorageProviderSummary[] }>(`${BASE}/providers`)).providers,
  });
}

/** Whether the signed-in admin is the platform owner (who alone moves files). */
export function useStorageOwner() {
  return useQuery({
    queryKey: storedFileKeys.owner,
    queryFn: () => api.get<{ you_are_owner: boolean; owner?: { email?: string; display_name?: string } | null }>(`${BASE}/owner`),
    staleTime: 60_000,
  });
}

/** Move history, newest first, and the active move; polled while one runs. */
export function useStorageMoves() {
  return useQuery({
    queryKey: storedFileKeys.moves,
    queryFn: () => api.get<MigrationList>(`${BASE}/migrations`, { limit: "20" }),
    refetchInterval: (q) => (q.state.data?.active ? 10_000 : false),
  });
}

/**
 * A move's live progress, polled every PROGRESS_POLL_MS while it is not
 * finished. Each poll sends the last ETag; an unchanged answer (304) keeps
 * the data already shown without parsing anything.
 */
export function useMoveProgress(id: string | null | undefined) {
  const etag = useRef<{ id: string; tag: string | null; data: MigrationProgress } | null>(null);
  const qc = useQueryClient();
  const query = useQuery({
    queryKey: storedFileKeys.move(id ?? ""),
    enabled: !!id,
    queryFn: async () => {
      const prev = etag.current?.id === id ? etag.current : null;
      const res = await api.getConditional<MigrationProgress>(`${BASE}/migrations/${id}`, prev?.tag);
      if (!res.modified && prev) return prev.data;
      if (!res.modified) {
        // A 304 with nothing cached here (another tab's ETag): ask again plainly.
        const fresh = await api.getConditional<MigrationProgress>(`${BASE}/migrations/${id}`);
        if (!fresh.modified) throw new Error("progress unavailable");
        etag.current = { id: id!, tag: fresh.etag, data: fresh.data };
        return fresh.data;
      }
      etag.current = { id: id!, tag: res.etag, data: res.data };
      return res.data;
    },
    refetchInterval: (q) => (q.state.data && isFinal(q.state.data.job.state) ? false : PROGRESS_POLL_MS),
  });

  // When the move finishes, the file list, totals and history change.
  const finalState = query.data && isFinal(query.data.job.state) ? query.data.job.state : null;
  const seenFinal = useRef<string | null>(null);
  useEffect(() => {
    if (!finalState || !id || seenFinal.current === `${id}:${finalState}`) return;
    seenFinal.current = `${id}:${finalState}`;
    void qc.invalidateQueries({ queryKey: storedFileKeys.all });
    void qc.invalidateQueries({ queryKey: storedFileKeys.moves });
    void qc.invalidateQueries({ queryKey: storageKeys.all });
  }, [finalState, id, qc]);

  return query;
}

/** A move's files in one state; "failed" is the failure report. */
export function useMoveItems(id: string | null | undefined, state: ItemState, enabled = true) {
  return useQuery({
    queryKey: storedFileKeys.items(id ?? "", state),
    enabled: !!id && enabled,
    queryFn: () => api.get<{ items: MigrationItem[]; has_more: boolean }>(`${BASE}/migrations/${id}/items`, { state, limit: "50" }),
  });
}

function useRefreshAfterMove() {
  const qc = useQueryClient();
  return (job: StorageMigration) => {
    qc.setQueryData<MigrationList>(storedFileKeys.moves, (old) => old && {
      ...old,
      active: isFinal(job.state) ? (old.active?.id === job.id ? null : old.active) : job,
      migrations: [job, ...old.migrations.filter((m) => m.id !== job.id)],
    });
    void qc.invalidateQueries({ queryKey: storedFileKeys.all });
    void qc.invalidateQueries({ queryKey: storedFileKeys.moves });
    void qc.invalidateQueries({ queryKey: storedFileKeys.move(job.id) });
    void qc.invalidateQueries({ queryKey: ["storage-moves", "items", job.id] });
    void qc.invalidateQueries({ queryKey: storageKeys.all });
    void qc.invalidateQueries({ queryKey: ["storage-config"] });
  };
}

/** Starts a move, or switches to "new files only" (body from lib/stored-files). */
export function useStartMove() {
  const refresh = useRefreshAfterMove();
  return useMutation({
    mutationFn: (body: Record<string, unknown>) => api.post<{ migration: StorageMigration }>(`${BASE}/migrations`, body),
    onSuccess: (res) => refresh(res.migration),
  });
}

/** Pauses, resumes, cancels, retries or releases kept sources. */
export function useControlMove() {
  const refresh = useRefreshAfterMove();
  return useMutation({
    mutationFn: ({ id, action, body }: { id: string; action: MoveAction; body: Record<string, unknown> }) =>
      api.post<{ migration: StorageMigration; count: number; moved_files_stay_moved: boolean }>(`${BASE}/migrations/${id}/${action}`, body),
    onSuccess: (res) => refresh(res.migration),
  });
}
