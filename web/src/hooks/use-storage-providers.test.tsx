import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api } from "@/lib/api";
import { createQueryWrapper } from "@/test/query-wrapper";
import {
  storageKeys,
  useOwnerCandidates,
  usePlatformOwner,
  useStorageProviders,
  useTestSettings,
  useTransferOwner,
  useUpdateProvider,
} from "./use-storage-providers";

const input = { kind: "minio" as const, name: "M", config: { bucket: "b", endpoint: "m:9000" }, secret: {} };

describe("storage hooks", () => {
  beforeEach(() => vi.clearAllMocks());

  it("unwraps the provider list", async () => {
    vi.mocked(api.get).mockResolvedValue({ providers: [{ id: "p" }] });
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useStorageProviders(), { wrapper });
    await waitFor(() => expect(result.current.data).toEqual([{ id: "p" }]));
    expect(api.get).toHaveBeenCalledWith("/admin/storage/providers");
  });

  it("loads transfer candidates only when asked", async () => {
    vi.mocked(api.get).mockResolvedValue({ candidates: [] });
    const { wrapper } = createQueryWrapper();
    renderHook(() => useOwnerCandidates(false), { wrapper });
    expect(api.get).not.toHaveBeenCalled();
    const { result } = renderHook(() => useOwnerCandidates(true), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(api.get).toHaveBeenCalledWith("/admin/storage/owner/candidates");
  });

  it("tests an edit with the saved provider's stored secret", async () => {
    vi.mocked(api.post).mockResolvedValue({ ok: true, message: "", steps: [] });
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useTestSettings(), { wrapper });
    await act(() => result.current.mutateAsync({ input, providerId: "p1" }));
    expect(api.post).toHaveBeenLastCalledWith("/admin/storage/providers/test", { ...input, provider_id: "p1" });
    await act(() => result.current.mutateAsync({ input }));
    expect(api.post).toHaveBeenLastCalledWith("/admin/storage/providers/test", input);
  });

  it("sends the password with an update", async () => {
    vi.mocked(api.patch).mockResolvedValue({ provider: {} });
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useUpdateProvider(), { wrapper });
    await act(() => result.current.mutateAsync({ id: "p1", update: { name: "N" }, password: "pw" }));
    expect(api.patch).toHaveBeenCalledWith("/admin/storage/providers/p1", { name: "N", password: "pw" });
  });

  it("refetches the owner after a transfer, so permissions change at once", async () => {
    let owner = true;
    vi.mocked(api.get).mockImplementation(async () => ({ owner: { user_id: owner ? "me" : "them" }, you_are_owner: owner }));
    vi.mocked(api.post).mockImplementation(async () => {
      owner = false;
      return { owner: { user_id: "them" } };
    });
    const { wrapper, client } = createQueryWrapper();
    const { result } = renderHook(() => ({ owner: usePlatformOwner(), transfer: useTransferOwner() }), { wrapper });
    await waitFor(() => expect(result.current.owner.data?.you_are_owner).toBe(true));
    await act(() => result.current.transfer.mutateAsync({ user_id: "them", password: "pw", confirm: "them@x.test" }));
    await waitFor(() => expect(result.current.owner.data?.you_are_owner).toBe(false));
    expect(client.getQueryState(storageKeys.owner())?.isInvalidated).toBe(false);
  });
});
