import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), getConditional: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api } from "@/lib/api";
import { createQueryWrapper } from "@/test/query-wrapper";
import { EMPTY_FILTER, type MigrationList, type MigrationProgress, type StorageMigration } from "@/lib/stored-files";
import { storedFileKeys, useControlMove, useMoveProgress, useStartMove, useStoredFiles } from "./use-stored-files";

const job = (over: Partial<StorageMigration> = {}) => ({
  id: "m1", mode: "move", state: "running", target_provider_name: "Archive", moved_items: 1, total_items: 4, failed_items: 0, ...over,
}) as StorageMigration;
const progress = (over: Partial<StorageMigration> = {}): MigrationProgress => ({
  job: job(over), stats: { in_flight: 1, pending: 2, remaining_bytes: 10, bytes_last_minute: 60, kept_sources: 0, scheduled_source_deletions: 0 },
  rate_bytes_per_sec: 1, eta_seconds: 10, moved_files_stay_moved: false,
});

describe("useStoredFiles", () => {
  beforeEach(() => vi.clearAllMocks());

  it("walks keyset pages forward and back, and restarts on a new filter", async () => {
    vi.mocked(api.get).mockImplementation(async (_path: string, params?: Record<string, string>) => {
      const cursor = params?.cursor ?? "";
      return { entries: [{ id: `row-${cursor || "first"}` }], next_cursor: cursor === "" ? "c2" : cursor === "c2" ? "c3" : undefined };
    });
    const { wrapper } = createQueryWrapper();
    const { result, rerender } = renderHook(({ f }) => useStoredFiles(f, "size_desc", 2), { wrapper, initialProps: { f: EMPTY_FILTER } });
    await waitFor(() => expect(result.current.data?.entries[0].id).toBe("row-first"));
    expect(api.get).toHaveBeenLastCalledWith("/admin/storage/files", { sort: "size_desc", limit: "2" });
    expect(result.current.hasPrev).toBe(false);

    act(() => result.current.next());
    await waitFor(() => expect(result.current.data?.entries[0].id).toBe("row-c2"));
    expect(result.current.pageIndex).toBe(2);
    expect(api.get).toHaveBeenLastCalledWith("/admin/storage/files", { sort: "size_desc", limit: "2", cursor: "c2" });
    act(() => result.current.next());
    await waitFor(() => expect(result.current.data?.entries[0].id).toBe("row-c3"));
    expect(result.current.hasNext).toBe(false);

    act(() => result.current.prev());
    await waitFor(() => expect(result.current.pageIndex).toBe(2));

    rerender({ f: { ...EMPTY_FILTER, type: "pdf" } });
    await waitFor(() => expect(result.current.pageIndex).toBe(1));
    await waitFor(() => expect(api.get).toHaveBeenLastCalledWith("/admin/storage/files", { type: "pdf", sort: "size_desc", limit: "2" }));
  });
});

describe("useMoveProgress", () => {
  beforeEach(() => vi.clearAllMocks());

  it("sends the last ETag and keeps the shown progress on a 304", async () => {
    vi.mocked(api.getConditional)
      .mockResolvedValueOnce({ modified: true, data: progress(), etag: '"e1"' })
      .mockResolvedValueOnce({ modified: false });
    const { wrapper, client } = createQueryWrapper();
    const { result } = renderHook(() => useMoveProgress("m1"), { wrapper });
    await waitFor(() => expect(result.current.data?.job.moved_items).toBe(1));
    expect(api.getConditional).toHaveBeenCalledWith("/admin/storage/migrations/m1", undefined);

    await act(() => client.refetchQueries({ queryKey: storedFileKeys.move("m1") }));
    expect(api.getConditional).toHaveBeenLastCalledWith("/admin/storage/migrations/m1", '"e1"');
    expect(result.current.data?.job.moved_items).toBe(1);
    expect(result.current.isError).toBe(false);
  });

  it("stops polling and refreshes the list once the move has finished", async () => {
    vi.mocked(api.getConditional).mockResolvedValue({ modified: true, data: progress({ state: "completed", moved_items: 4 }), etag: '"e2"' });
    const { wrapper, client } = createQueryWrapper();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const { result } = renderHook(() => useMoveProgress("m1"), { wrapper });
    await waitFor(() => expect(result.current.data?.job.state).toBe("completed"));
    await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: storedFileKeys.all }));
  });

  it("does nothing without a move", () => {
    const { wrapper } = createQueryWrapper();
    renderHook(() => useMoveProgress(null), { wrapper });
    expect(api.getConditional).not.toHaveBeenCalled();
  });
});

describe("move mutations", () => {
  beforeEach(() => vi.clearAllMocks());

  it("starting a move makes it the active one in the history", async () => {
    vi.mocked(api.post).mockResolvedValue({ migration: job({ id: "m2", state: "queued" }) });
    const { wrapper, client } = createQueryWrapper();
    client.setQueryData<MigrationList>(storedFileKeys.moves, { migrations: [job({ state: "completed" })], has_more: false, active: null, default_concurrency: 4 });
    const { result } = renderHook(() => useStartMove(), { wrapper });
    await act(() => result.current.mutateAsync({ mode: "move" }));
    expect(api.post).toHaveBeenCalledWith("/admin/storage/migrations", { mode: "move" });
    const list = client.getQueryData<MigrationList>(storedFileKeys.moves)!;
    expect(list.active?.id).toBe("m2");
    expect(list.migrations.map((m) => m.id)).toEqual(["m2", "m1"]);
  });

  it("a control posts to the action and clears the active move once it is final", async () => {
    vi.mocked(api.post).mockResolvedValue({ migration: job({ state: "cancelled" }), count: 0, moved_files_stay_moved: true });
    const { wrapper, client } = createQueryWrapper();
    client.setQueryData<MigrationList>(storedFileKeys.moves, { migrations: [job()], has_more: false, active: job(), default_concurrency: 4 });
    const { result } = renderHook(() => useControlMove(), { wrapper });
    await act(() => result.current.mutateAsync({ id: "m1", action: "cancel", body: { password: "pw", confirm: "cancel" } }));
    expect(api.post).toHaveBeenCalledWith("/admin/storage/migrations/m1/cancel", { password: "pw", confirm: "cancel" });
    expect(client.getQueryData<MigrationList>(storedFileKeys.moves)!.active).toBeNull();
  });
});
