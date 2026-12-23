import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { api } from "@/lib/api";
import { toast } from "sonner";
import { createQueryWrapper } from "@/test/query-wrapper";
import {
  apiKeyKeys, useApiKeyDetail, useApiKeys, useBulkRevokeApiKeys, useCreateApiKey,
  useDeactivateApiKey, useRevokeApiKey, useRotateApiKey, useUpdateApiKey,
} from "./use-api-keys";
import type { APIKey, PaginatedResponse } from "@/types";

const key = (id: string, over: Partial<APIKey> = {}): APIKey => ({
  id, team_id: "t1", name: `Key ${id}`, key_prefix: `bb_${id}`, scopes: ["team.inboxes.view"],
  is_active: true, created_at: "2026-12-01T00:00:00Z", created_by: "u1", ...over,
});
const pageOf = (keys: APIKey[]): PaginatedResponse<APIKey> => ({ data: keys, page: 1, per_page: 20, total: keys.length, total_pages: 1 });
const BASE = "/orgs/o1/teams/t1/api-keys";

describe("API key hooks", () => {
  beforeEach(() => vi.clearAllMocks());

  it("useApiKeys loads one page of 20 for the team", async () => {
    vi.mocked(api.get).mockResolvedValue(pageOf([key("a")]));
    const { wrapper, client } = createQueryWrapper();
    const { result } = renderHook(() => useApiKeys("o1", "t1", 2), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(api.get).toHaveBeenCalledWith(BASE, { page: "2", per_page: "20" });
    expect(client.getQueryData(["api-keys", "t1", 2])).toEqual(pageOf([key("a")]));
  });

  it("useApiKeys waits for an org and a team", () => {
    const { wrapper } = createQueryWrapper();
    renderHook(() => useApiKeys(undefined, "t1", 1), { wrapper });
    renderHook(() => useApiKeys("o1", undefined, 1), { wrapper });
    expect(api.get).not.toHaveBeenCalled();
  });

  it("useApiKeyDetail starts from the list row and refreshes while open", async () => {
    const fresh = key("a", { request_count: 42 });
    vi.mocked(api.get).mockResolvedValue(fresh);
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useApiKeyDetail("o1", "t1", key("a"), true), { wrapper });
    expect(result.current.data.name).toBe("Key a");
    await waitFor(() => expect(result.current.data.request_count).toBe(42));
    expect(api.get).toHaveBeenCalledWith(`${BASE}/a`);
  });

  it("useCreateApiKey posts the body, returns the raw key and refreshes the lists", async () => {
    vi.mocked(api.post).mockResolvedValue(key("n", { raw_key: "bb_secret" }));
    const { wrapper, client } = createQueryWrapper();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const { result } = renderHook(() => useCreateApiKey("o1", "t1"), { wrapper });
    let res: APIKey | undefined;
    await act(async () => { res = await result.current.mutateAsync({ name: "CI", scopes: ["team.inboxes.view"] }); });
    expect(api.post).toHaveBeenCalledWith(BASE, { name: "CI", scopes: ["team.inboxes.view"] });
    expect(res?.raw_key).toBe("bb_secret");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["api-keys"] });
  });

  it("useCreateApiKey reports a refusal", async () => {
    vi.mocked(api.post).mockRejectedValue(new Error("name already used"));
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useCreateApiKey("o1", "t1"), { wrapper });
    await act(async () => { await result.current.mutateAsync({}).catch(() => {}); });
    expect(toast.error).toHaveBeenCalledWith("name already used");
  });

  it("useRevokeApiKey with a page removes the row at once and confirms", async () => {
    let resolveDel!: () => void;
    vi.mocked(api.del).mockReturnValue(new Promise<void>((r) => { resolveDel = r; }) as never);
    const { wrapper, client } = createQueryWrapper();
    client.setQueryData(apiKeyKeys.page("t1", 1), pageOf([key("a"), key("b")]));
    const { result } = renderHook(() => useRevokeApiKey("o1", "t1", { page: 1 }), { wrapper });
    act(() => result.current.mutate("a"));
    await waitFor(() => expect((client.getQueryData(apiKeyKeys.page("t1", 1)) as PaginatedResponse<APIKey>).data.map((k) => k.id)).toEqual(["b"]));
    expect(api.del).toHaveBeenCalledWith(`${BASE}/a`);
    await act(async () => { resolveDel(); });
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("API key revoked"));
  });

  it("useRevokeApiKey puts the row back when the server refuses", async () => {
    vi.mocked(api.del).mockRejectedValue(new Error("forbidden"));
    const { wrapper, client } = createQueryWrapper();
    client.setQueryData(apiKeyKeys.page("t1", 1), pageOf([key("a"), key("b")]));
    const { result } = renderHook(() => useRevokeApiKey("o1", "t1", { page: 1 }), { wrapper });
    await act(async () => { await result.current.mutateAsync("a").catch(() => {}); });
    expect((client.getQueryData(apiKeyKeys.page("t1", 1)) as PaginatedResponse<APIKey>).data.map((k) => k.id)).toEqual(["a", "b"]);
    expect(toast.error).toHaveBeenCalledWith("forbidden");
  });

  it("useRevokeApiKey without a page leaves the cache alone until the refresh", async () => {
    vi.mocked(api.del).mockResolvedValue(undefined as never);
    const { wrapper, client } = createQueryWrapper();
    const before = pageOf([key("a")]);
    client.setQueryData(apiKeyKeys.page("t1", 1), before);
    const set = vi.spyOn(client, "setQueryData");
    const { result } = renderHook(() => useRevokeApiKey("o1", "t1"), { wrapper });
    await act(async () => { await result.current.mutateAsync("a"); });
    expect(set).not.toHaveBeenCalled();
    expect(toast.success).toHaveBeenCalledWith("API key revoked");
  });

  it("useBulkRevokeApiKeys sends the ids, clears the selection and reports skips", async () => {
    vi.mocked(api.post).mockResolvedValue({ revoked: 2, skipped: ["c"] });
    const onDone = vi.fn();
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useBulkRevokeApiKeys("o1", "t1", onDone), { wrapper });
    await act(async () => { await result.current.mutateAsync(["a", "b", "c"]); });
    expect(api.post).toHaveBeenCalledWith(`${BASE}/bulk-revoke`, { key_ids: ["a", "b", "c"] });
    expect(onDone).toHaveBeenCalled();
    expect(toast.success).toHaveBeenCalledWith("Revoked 2 keys; 1 skipped (already revoked or not found)");
  });

  it("useRotateApiKey returns the new raw key and refreshes list and detail", async () => {
    vi.mocked(api.post).mockResolvedValue(key("a", { raw_key: "bb_new" }));
    const { wrapper, client } = createQueryWrapper();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const { result } = renderHook(() => useRotateApiKey("o1", "t1", "a"), { wrapper });
    let res: APIKey | undefined;
    await act(async () => { res = await result.current.mutateAsync(); });
    expect(api.post).toHaveBeenCalledWith(`${BASE}/a/rotate`);
    expect(res?.raw_key).toBe("bb_new");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["api-keys"] });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["api-key-detail", "t1", "a"] });
    expect(toast.success).toHaveBeenCalledWith("Key rotated");
  });

  it("useDeactivateApiKey sends only is_active=false", async () => {
    vi.mocked(api.patch).mockResolvedValue(undefined as never);
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useDeactivateApiKey("o1", "t1", "a"), { wrapper });
    await act(async () => { await result.current.mutateAsync(); });
    expect(api.patch).toHaveBeenCalledWith(`${BASE}/a`, { is_active: false });
    expect(toast.success).toHaveBeenCalledWith("API key deactivated");
  });

  it("useUpdateApiKey patches the changes and refreshes list and detail", async () => {
    vi.mocked(api.patch).mockResolvedValue(undefined as never);
    const { wrapper, client } = createQueryWrapper();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const { result } = renderHook(() => useUpdateApiKey("o1", "t1", "a"), { wrapper });
    await act(async () => { await result.current.mutateAsync({ name: "Renamed" }); });
    expect(api.patch).toHaveBeenCalledWith(`${BASE}/a`, { name: "Renamed" });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["api-keys"] });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["api-key-detail", "t1", "a"] });
    expect(toast.success).toHaveBeenCalledWith("API key updated");
  });
});
