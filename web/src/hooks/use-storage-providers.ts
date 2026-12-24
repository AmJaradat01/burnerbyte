import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import type {
  OwnerCandidate,
  PlatformOwner,
  ProbeResult,
  StorageKindInfo,
  StorageProvider,
  StorageProviderConfig,
  StorageProviderInput,
  StorageProviderSecret,
  StorageUsageEntry,
} from "@/lib/storage-providers";

/** Query keys of the storage settings. Every change invalidates all of them. */
export const storageKeys = {
  all: ["storage"] as const,
  providers: () => ["storage", "providers"] as const,
  usage: () => ["storage", "usage"] as const,
  kinds: () => ["storage", "kinds"] as const,
  owner: () => ["storage", "owner"] as const,
  candidates: () => ["storage", "owner", "candidates"] as const,
};

export interface OwnerState {
  owner: PlatformOwner;
  you_are_owner: boolean;
}

export function useStorageProviders(enabled = true) {
  return useQuery({
    queryKey: storageKeys.providers(),
    queryFn: async () => (await api.get<{ providers: StorageProvider[] }>("/admin/storage/providers")).providers,
    enabled,
  });
}

export function useStorageUsage(enabled = true) {
  return useQuery({
    queryKey: storageKeys.usage(),
    queryFn: async () => (await api.get<{ providers: StorageUsageEntry[] }>("/admin/storage/usage")).providers,
    enabled,
  });
}

export function useStorageKinds(enabled = true) {
  return useQuery({
    queryKey: storageKeys.kinds(),
    queryFn: async () => (await api.get<{ kinds: StorageKindInfo[] }>("/admin/storage/kinds")).kinds,
    staleTime: Infinity,
    enabled,
  });
}

/** The platform owner, and whether the signed-in admin is the owner. */
export function usePlatformOwner(enabled = true) {
  return useQuery({
    queryKey: storageKeys.owner(),
    queryFn: () => api.get<OwnerState>("/admin/storage/owner"),
    enabled,
  });
}

/** The system admins the owner can hand the role to (owner only). */
export function useOwnerCandidates(enabled: boolean) {
  return useQuery({
    queryKey: storageKeys.candidates(),
    queryFn: async () => (await api.get<{ candidates: OwnerCandidate[] }>("/admin/storage/owner/candidates")).candidates,
    enabled,
  });
}

/** A body that re-verifies the caller and, for some actions, repeats a name. */
export interface Confirmation {
  password: string;
  confirm?: string;
}

function useInvalidateStorage() {
  const qc = useQueryClient();
  // System's storage summary shows the active provider too.
  return () => Promise.all([qc.invalidateQueries({ queryKey: storageKeys.all }), qc.invalidateQueries({ queryKey: ["storage-config"] })]);
}

/** Tests unsaved settings; providerId keeps that provider's stored secrets. */
export function useTestSettings() {
  return useMutation({
    mutationFn: ({ input, providerId }: { input: StorageProviderInput; providerId?: string }) =>
      api.post<ProbeResult>("/admin/storage/providers/test", providerId ? { ...input, provider_id: providerId } : input),
  });
}

/** Tests a saved provider and records the outcome. */
export function useTestSaved() {
  const invalidate = useInvalidateStorage();
  return useMutation({
    mutationFn: (id: string) => api.post<ProbeResult>(`/admin/storage/providers/${id}/test`),
    onSettled: invalidate,
  });
}

export function useCreateProvider() {
  const invalidate = useInvalidateStorage();
  return useMutation({
    mutationFn: ({ input, password }: { input: StorageProviderInput; password: string }) =>
      api.post<{ provider: StorageProvider; test: ProbeResult }>("/admin/storage/providers", { ...input, password }),
    onSuccess: invalidate,
  });
}

/** A rename sends the name alone; a settings change sends kind, config and the typed secrets. */
export interface ProviderUpdate {
  name?: string;
  kind?: string;
  config?: StorageProviderConfig;
  secret?: StorageProviderSecret;
}

export function useUpdateProvider() {
  const invalidate = useInvalidateStorage();
  return useMutation({
    mutationFn: ({ id, update, password }: { id: string; update: ProviderUpdate; password: string }) =>
      api.patch<{ provider: StorageProvider; test?: ProbeResult }>(`/admin/storage/providers/${id}`, { ...update, password }),
    onSuccess: invalidate,
  });
}

export function useActivateProvider() {
  const invalidate = useInvalidateStorage();
  return useMutation({
    mutationFn: ({ id, ...body }: { id: string } & Confirmation) =>
      api.post<{ provider: StorageProvider; test: ProbeResult }>(`/admin/storage/providers/${id}/activate`, body),
    onSettled: invalidate,
  });
}

export function useRemoveProvider() {
  const invalidate = useInvalidateStorage();
  return useMutation({
    mutationFn: ({ id, ...body }: { id: string } & Confirmation) => api.del<void>(`/admin/storage/providers/${id}`, body),
    onSettled: invalidate,
  });
}

/**
 * Hands the owner role to another system admin. Afterwards every storage
 * query is refetched, so this page turns read-only for the former owner at
 * once.
 */
export function useTransferOwner() {
  const invalidate = useInvalidateStorage();
  return useMutation({
    mutationFn: (body: { user_id: string } & Confirmation) => api.post<{ owner: PlatformOwner }>("/admin/storage/owner/transfer", body),
    onSettled: invalidate,
  });
}
