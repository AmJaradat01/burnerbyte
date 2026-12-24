import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, waitFor } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), prefetch: vi.fn(), back: vi.fn() }),
}));

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(async () => []), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

// The live socket: the test delivers messages through its onMessage.
const socket = vi.hoisted(() => ({ onMessage: null as null | ((raw: unknown) => void) }));
vi.mock("@/lib/reconnecting-socket", () => ({
  createReconnectingSocket: (opts: { onMessage: (raw: unknown) => void }) => {
    socket.onMessage = opts.onMessage;
    return { close: vi.fn() };
  },
}));

const toastFn = vi.hoisted(() => Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn() }));
vi.mock("sonner", () => ({ toast: toastFn }));

import { NotificationCenter } from "./notification-center";
import { useAuthStore } from "@/stores/auth-store";
import type { User } from "@/types";

const received = (id: string) => ({
  type: "email.received",
  data: { id, email_id: id, inbox_id: "i1", from_address: "a@example.com", subject: "Hello" },
});

describe("NotificationCenter live events", () => {
  beforeEach(() => {
    toastFn.mockReset();
    socket.onMessage = null;
    useAuthStore.setState({ user: { id: "u1", email: "u@example.com" } as User, loading: false });
  });

  it("announces a repeated email.received once", async () => {
    renderWithClient(<NotificationCenter />);
    await waitFor(() => expect(socket.onMessage).not.toBeNull());
    act(() => {
      socket.onMessage!(received("e1"));
      socket.onMessage!(received("e1")); // the same event, published again
      socket.onMessage!(received("e2"));
    });
    expect(toastFn).toHaveBeenCalledTimes(2);
  });

  it("announces every event that has no id to compare", async () => {
    renderWithClient(<NotificationCenter />);
    await waitFor(() => expect(socket.onMessage).not.toBeNull());
    act(() => {
      socket.onMessage!({ type: "inbox.created", data: { full_address: "x@example.com" } });
      socket.onMessage!({ type: "inbox.created", data: { full_address: "x@example.com" } });
    });
    expect(toastFn).toHaveBeenCalledTimes(2);
  });
});
