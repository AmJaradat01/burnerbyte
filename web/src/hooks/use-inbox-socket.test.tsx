import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { renderHook, act } from "@testing-library/react";
import { MockWebSocket } from "@/test/mock-websocket";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, getWsTicket: vi.fn(async () => "tkt") };
});

import { useInboxSocket } from "./use-inbox-socket";
import { useAuthStore } from "@/stores/auth-store";
import type { User } from "@/types";

const flush = async () => {
  for (let i = 0; i < 5; i++) await Promise.resolve();
};

describe("useInboxSocket", () => {
  beforeEach(() => {
    MockWebSocket.reset();
    vi.stubGlobal("WebSocket", MockWebSocket);
    useAuthStore.setState({ user: { id: "u1", display_name: "A" } as User, loading: false });
  });
  afterEach(() => vi.unstubAllGlobals());

  it("opens one socket and keeps it when the user object is replaced with the same id", async () => {
    const { result, unmount } = renderHook(() => useInboxSocket("inbox-1", () => {}));
    await act(flush);
    expect(MockWebSocket.instances).toHaveLength(1);
    expect(MockWebSocket.last.url).toContain("/inboxes/inbox-1?ticket=tkt");
    act(() => MockWebSocket.last.serverOpen());
    expect(result.current).toBe("connected");

    // A profile update produces a new user object for the same account.
    act(() => useAuthStore.setState({ user: { id: "u1", display_name: "B" } as User }));
    await act(flush);
    expect(MockWebSocket.instances).toHaveLength(1);
    expect(MockWebSocket.last.closeCalls).toHaveLength(0);

    unmount();
    expect(MockWebSocket.last.closeCalls).toHaveLength(1);
  });

  it("does not connect while disabled and closes when it becomes disabled", async () => {
    const { rerender } = renderHook(({ enabled }) => useInboxSocket("inbox-1", () => {}, { enabled }), {
      initialProps: { enabled: false },
    });
    await act(flush);
    expect(MockWebSocket.instances).toHaveLength(0);

    rerender({ enabled: true });
    await act(flush);
    expect(MockWebSocket.instances).toHaveLength(1);

    rerender({ enabled: false });
    expect(MockWebSocket.last.closeCalls).toHaveLength(1);
  });

  it("reports a refused handshake so the caller can re-check the inbox", async () => {
    const onConnectFailed = vi.fn();
    renderHook(() => useInboxSocket("gone", () => {}, { onConnectFailed }));
    await act(flush);
    act(() => MockWebSocket.last.serverClose(1006));
    expect(onConnectFailed).toHaveBeenCalledTimes(1);
  });

  it("delivers messages to the latest callback", async () => {
    const first = vi.fn();
    const second = vi.fn();
    const { rerender } = renderHook(({ cb }) => useInboxSocket("inbox-1", cb), { initialProps: { cb: first } });
    await act(flush);
    rerender({ cb: second });
    act(() => MockWebSocket.last.serverMessage('{"id":"e1"}'));
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenCalledWith({ id: "e1" });
    expect(MockWebSocket.instances).toHaveLength(1);
  });
});
