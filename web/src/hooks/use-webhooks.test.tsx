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
  useCreateWebhook, useDeleteWebhook, useRotateWebhookSecret, useToggleWebhook,
  useUpdateWebhook, useWebhookDeliveries, useWebhooks, useWebhookStats, webhookKeys,
} from "./use-webhooks";
import type { PaginatedResponse, Webhook } from "@/types";

const hook = (id: string, over: Partial<Webhook> = {}): Webhook => ({
  id, team_id: "t1", url: `https://hooks.example.com/${id}`, events: ["email.received"], active: true,
  consecutive_failures: 0, created_at: "2026-12-01T00:00:00Z", ...over,
} as Webhook);
const pageOf = <T,>(rows: T[]): PaginatedResponse<T> => ({ data: rows, page: 1, per_page: 20, total: rows.length, total_pages: 1 });
const BASE = "/orgs/o1/teams/t1/webhooks";

describe("webhook hooks", () => {
  beforeEach(() => vi.clearAllMocks());

  it("useWebhooks loads one page of 20 for the team, once org and team are known", async () => {
    vi.mocked(api.get).mockResolvedValue(pageOf([hook("a")]));
    const { wrapper } = createQueryWrapper();
    renderHook(() => useWebhooks("o1", undefined, 1), { wrapper });
    expect(api.get).not.toHaveBeenCalled();
    const { result } = renderHook(() => useWebhooks("o1", "t1", 3), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(api.get).toHaveBeenCalledWith(BASE, { page: "3", per_page: "20" });
  });

  it("useWebhookStats waits until the row is expanded", async () => {
    vi.mocked(api.get).mockResolvedValue({ total_deliveries: 4, success_count: 3, failure_count: 1, success_rate: 75, avg_response_time_ms: 12 });
    const { wrapper } = createQueryWrapper();
    const { result, rerender } = renderHook(({ on }) => useWebhookStats("o1", "t1", "a", on), { wrapper, initialProps: { on: false } });
    expect(api.get).not.toHaveBeenCalled();
    rerender({ on: true });
    await waitFor(() => expect(result.current.data?.success_rate).toBe(75));
    expect(api.get).toHaveBeenCalledWith(`${BASE}/a/stats`);
  });

  it("useWebhookDeliveries pages the log 10 at a time", async () => {
    vi.mocked(api.get).mockResolvedValue(pageOf([{ id: "d1", event: "inbox.created", success: true, attempt: 1, created_at: "2026-12-22T00:00:00Z" }]));
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useWebhookDeliveries("o1", "t1", "a", 2), { wrapper });
    await waitFor(() => expect(result.current.data?.data).toHaveLength(1));
    expect(api.get).toHaveBeenCalledWith(`${BASE}/a/deliveries`, { page: "2", per_page: "10" });
  });

  it("useToggleWebhook sends the new state and says which", async () => {
    vi.mocked(api.patch).mockResolvedValue(undefined as never);
    const { wrapper, client } = createQueryWrapper();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const { result } = renderHook(() => useToggleWebhook("o1", "t1"), { wrapper });
    await act(async () => { await result.current.mutateAsync({ id: "a", active: false }); });
    expect(api.patch).toHaveBeenCalledWith(`${BASE}/a`, { active: false });
    expect(toast.success).toHaveBeenCalledWith("Webhook disabled");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["webhooks"] });
    await act(async () => { await result.current.mutateAsync({ id: "a", active: true }); });
    expect(toast.success).toHaveBeenCalledWith("Webhook enabled");
  });

  it("useToggleWebhook reports a refusal (e.g. an unreadable secret)", async () => {
    vi.mocked(api.patch).mockRejectedValue(new Error("rotate the secret first"));
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useToggleWebhook("o1", "t1"), { wrapper });
    await act(async () => { await result.current.mutateAsync({ id: "a", active: true }).catch(() => {}); });
    expect(toast.error).toHaveBeenCalledWith("rotate the secret first");
  });

  it("useDeleteWebhook removes the row at once and puts it back when refused", async () => {
    let reject!: (e: Error) => void;
    vi.mocked(api.del).mockReturnValue(new Promise((_r, j) => { reject = j; }) as never);
    const { wrapper, client } = createQueryWrapper();
    client.setQueryData(webhookKeys.page("t1", 2), pageOf([hook("a"), hook("b")]));
    const { result } = renderHook(() => useDeleteWebhook("o1", "t1", 2), { wrapper });
    act(() => result.current.mutate("b"));
    const ids = () => (client.getQueryData(webhookKeys.page("t1", 2)) as PaginatedResponse<Webhook>).data.map((x) => x.id);
    await waitFor(() => expect(ids()).toEqual(["a"]));
    await act(async () => { reject(new Error("nope")); });
    await waitFor(() => expect(ids()).toEqual(["a", "b"]));
    expect(toast.error).toHaveBeenCalledWith("nope");
  });

  it("useDeleteWebhook confirms a delete", async () => {
    vi.mocked(api.del).mockResolvedValue(undefined as never);
    const { wrapper, client } = createQueryWrapper();
    client.setQueryData(webhookKeys.page("t1", 1), pageOf([hook("a")]));
    const { result } = renderHook(() => useDeleteWebhook("o1", "t1", 1), { wrapper });
    await act(async () => { await result.current.mutateAsync("a"); });
    expect(api.del).toHaveBeenCalledWith(`${BASE}/a`);
    expect(toast.success).toHaveBeenCalledWith("Webhook deleted");
  });

  it("useCreateWebhook posts a trimmed URL and returns the one-time secret", async () => {
    vi.mocked(api.post).mockResolvedValue(hook("n", { secret: "whsec_1" }));
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useCreateWebhook("o1", "t1"), { wrapper });
    let res: Webhook | undefined;
    await act(async () => { res = await result.current.mutateAsync({ url: " https://x.example.com/h ", events: ["inbox.created"] }); });
    expect(api.post).toHaveBeenCalledWith(BASE, { url: "https://x.example.com/h", events: ["inbox.created"] });
    expect(res?.secret).toBe("whsec_1");
  });

  it("useUpdateWebhook sends only what changed", async () => {
    vi.mocked(api.patch).mockResolvedValue(undefined as never);
    const { wrapper } = createQueryWrapper();
    const { result } = renderHook(() => useUpdateWebhook("o1", "t1", hook("a")), { wrapper });
    await act(async () => { await result.current.mutateAsync({ url: "https://hooks.example.com/a", events: ["email.received", "inbox.expired"] }); });
    expect(api.patch).toHaveBeenCalledWith(`${BASE}/a`, { events: ["email.received", "inbox.expired"] });
    expect(toast.success).toHaveBeenCalledWith("Webhook updated");
  });

  it("useRotateWebhookSecret sends the overlap and returns the new secret", async () => {
    vi.mocked(api.post).mockResolvedValue(hook("a", { secret: "whsec_2", previous_secret_expires_at: "2026-12-24T00:00:00Z" }));
    const { wrapper, client } = createQueryWrapper();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const { result } = renderHook(() => useRotateWebhookSecret("o1", "t1", "a"), { wrapper });
    let res: Webhook | undefined;
    await act(async () => { res = await result.current.mutateAsync(24); });
    expect(api.post).toHaveBeenCalledWith(`${BASE}/a/rotate-secret`, { overlap: "24h" });
    expect(res?.secret).toBe("whsec_2");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["webhooks"] });
    await act(async () => { await result.current.mutateAsync(0); });
    expect(api.post).toHaveBeenLastCalledWith(`${BASE}/a/rotate-secret`, {});
  });
});
