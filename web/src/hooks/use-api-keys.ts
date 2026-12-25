"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { removeFromCachedPage, restoreCachedPage } from "@/hooks/optimistic-remove";
import type { APIKey, APIKeySummary, PaginatedResponse } from "@/types";

// Query keys. Every API key list page shares the "api-keys" prefix, so a
// mutation refreshes whichever pages are cached.
export const apiKeyKeys = {
  all: ["api-keys"] as const,
  page: (teamId: string | undefined, page: number) => ["api-keys", teamId, page] as const,
  detail: (teamId: string, keyId: string) => ["api-key-detail", teamId, keyId] as const,
};

const base = (orgId: string, teamId: string) => `/orgs/${orgId}/teams/${teamId}/api-keys`;
const errMsg = (err: unknown, fallback: string) => (err instanceof Error ? err.message : fallback);

/** One page (20 keys) of a team's API keys, with the whole list's summary. */
export function useApiKeys(orgId: string | undefined, teamId: string | undefined, page: number) {
  return useQuery({
    queryKey: apiKeyKeys.page(teamId, page),
    queryFn: () => api.get<PaginatedResponse<APIKey> & { summary?: APIKeySummary }>(base(orgId!, teamId!), { page: String(page), per_page: "20" }),
    enabled: !!orgId && !!teamId,
  });
}

/** A key's current detail while its dialog is open; starts from the list row. */
export function useApiKeyDetail(orgId: string, teamId: string, initialKey: APIKey, open: boolean) {
  return useQuery({
    queryKey: apiKeyKeys.detail(teamId, initialKey.id),
    queryFn: () => api.get<APIKey>(`${base(orgId, teamId)}/${initialKey.id}`),
    enabled: open,
    initialData: initialKey,
  });
}

/** Creates a key; the response carries raw_key, shown once. */
export function useCreateApiKey(orgId: string, teamId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Record<string, unknown>) => api.post<APIKey>(base(orgId, teamId), body),
    onSuccess: () => qc.invalidateQueries({ queryKey: apiKeyKeys.all }),
    onError: (err) => toast.error(errMsg(err, "Failed to create API key")),
  });
}

/** Saves an edit (the creator's PATCH: name, status, scopes, IP allowlist). */
export function useUpdateApiKey(orgId: string, teamId: string, keyId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Record<string, unknown>) => api.patch(`${base(orgId, teamId)}/${keyId}`, body),
    onSuccess: () => {
      toast.success("API key updated");
      qc.invalidateQueries({ queryKey: apiKeyKeys.all });
      qc.invalidateQueries({ queryKey: apiKeyKeys.detail(teamId, keyId) });
    },
    onError: (err) => toast.error(errMsg(err, "Failed to update key")),
  });
}

/** Turns a key off. A manager who is not the creator may send exactly this. */
export function useDeactivateApiKey(orgId: string, teamId: string, keyId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.patch(`${base(orgId, teamId)}/${keyId}`, { is_active: false }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: apiKeyKeys.detail(teamId, keyId) });
      toast.success("API key deactivated");
      qc.invalidateQueries({ queryKey: apiKeyKeys.all });
    },
    onError: (err) => toast.error(errMsg(err, "Failed to deactivate key")),
  });
}

/** Replaces a key's secret; the response carries the new raw_key, shown once. */
export function useRotateApiKey(orgId: string, teamId: string, keyId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.post<APIKey>(`${base(orgId, teamId)}/${keyId}/rotate`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: apiKeyKeys.all });
      qc.invalidateQueries({ queryKey: apiKeyKeys.detail(teamId, keyId) });
      toast.success("Key rotated");
    },
    onError: (err) => toast.error(errMsg(err, "Failed to rotate key")),
  });
}

/**
 * Revokes a key. With `page` (the list), the row disappears at once and comes
 * back if the server refuses; without it (the detail dialog), the list just
 * refreshes afterwards.
 */
export function useRevokeApiKey(orgId: string, teamId: string, opts: { page?: number; errorFallback?: string } = {}) {
  const qc = useQueryClient();
  const { page, errorFallback = "Failed to revoke key" } = opts;
  return useMutation({
    mutationFn: (id: string) => api.del(`${base(orgId, teamId)}/${id}`),
    onMutate: (id) => (page === undefined ? undefined : removeFromCachedPage<APIKey>(qc, apiKeyKeys.all, apiKeyKeys.page(teamId, page), id)),
    onError: (err, _id, ctx) => {
      restoreCachedPage(qc, ctx);
      toast.error(errMsg(err, errorFallback));
    },
    onSettled: () => qc.invalidateQueries({ queryKey: apiKeyKeys.all }),
    onSuccess: () => toast.success("API key revoked"),
  });
}

/** Revokes several keys in one request; already revoked ones are skipped. */
export function useBulkRevokeApiKeys(orgId: string, teamId: string, onDone: () => void) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (ids: string[]) =>
      api.post<{ revoked: number; skipped: string[] }>(`${base(orgId, teamId)}/bulk-revoke`, { key_ids: ids }),
    onSuccess: (res) => {
      onDone();
      const skipped = res?.skipped?.length ?? 0;
      toast.success(
        `Revoked ${res?.revoked ?? 0} ${(res?.revoked ?? 0) === 1 ? "key" : "keys"}` +
          (skipped > 0 ? `; ${skipped} skipped (already revoked or not found)` : ""),
      );
    },
    onError: (err) => toast.error(errMsg(err, "Failed to revoke keys")),
    onSettled: () => qc.invalidateQueries({ queryKey: apiKeyKeys.all }),
  });
}
