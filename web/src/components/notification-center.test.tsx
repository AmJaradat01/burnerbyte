import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithClient } from "@/test/query";

const nav = vi.hoisted(() => ({ push: vi.fn() }));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: nav.push, replace: vi.fn(), prefetch: vi.fn(), back: vi.fn() }),
}));

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

// No live socket in these tests.
vi.mock("@/lib/reconnecting-socket", () => ({
  createReconnectingSocket: () => ({ close: vi.fn() }),
}));

import { api } from "@/lib/api";
import { NotificationCenter } from "./notification-center";
import { useAuthStore } from "@/stores/auth-store";
import type { User } from "@/types";

const get = api.get as unknown as ReturnType<typeof vi.fn>;
const patch = api.patch as unknown as ReturnType<typeof vi.fn>;

const inboxId = "11111111-2222-3333-4444-555555555555";

describe("NotificationCenter saved notifications", () => {
  beforeEach(() => {
    nav.push.mockReset();
    get.mockReset();
    patch.mockReset();
    patch.mockResolvedValue({});
    get.mockImplementation(async (path: string) => {
      if (path === "/notifications") {
        return [
          {
            id: "n1",
            type: "email.received",
            title: "New email received",
            message: "From: a@example.com — Hello",
            created_at: new Date().toISOString(),
            is_read: false,
            inbox_id: inboxId,
          },
          {
            id: "n2",
            type: "system.notice",
            title: "No inbox here",
            message: "",
            created_at: new Date(Date.now() - 60 * 60 * 1000).toISOString(),
            is_read: true,
            inbox_id: null,
          },
        ];
      }
      return {};
    });
    useAuthStore.setState({ user: { id: "u1", email: "u@example.com" } as User, loading: false });
  });

  it("opens the inbox a saved notification is about and marks it read", async () => {
    renderWithClient(<NotificationCenter />);
    fireEvent.click(screen.getByRole("button", { name: /^Notifications/ }));
    fireEvent.click(await screen.findByText("From: a@example.com — Hello"));

    expect(nav.push).toHaveBeenCalledWith(`/inboxes/${inboxId}`);
    expect(patch).toHaveBeenCalledWith("/notifications/n1/read");
  });

  it("stays put for a notification without an inbox", async () => {
    renderWithClient(<NotificationCenter />);
    fireEvent.click(screen.getByRole("button", { name: /^Notifications/ }));
    fireEvent.click(await screen.findByText("No inbox here"));

    await waitFor(() => expect(screen.getByText("No inbox here")).toBeInTheDocument());
    expect(nav.push).not.toHaveBeenCalled();
    expect(patch).not.toHaveBeenCalled();
  });
  it("makes each notification a button that the keyboard can open", async () => {
    const user = userEvent.setup();
    renderWithClient(<NotificationCenter />);
    await user.click(screen.getByRole("button", { name: /^Notifications/ }));

    const item = await screen.findByRole("button", { name: /New email received.*From: a@example.com — Hello/ });
    expect(item.tagName).toBe("BUTTON");
    // Its own control, not nested inside the row's other button.
    expect(screen.getAllByRole("button", { name: "Dismiss notification" }).every((b) => !item.contains(b))).toBe(true);

    item.focus();
    expect(item).toHaveFocus();
    expect(item.className).toMatch(/focus-visible:ring/);
    await user.keyboard("{Enter}");

    expect(nav.push).toHaveBeenCalledWith(`/inboxes/${inboxId}`);
    expect(patch).toHaveBeenCalledWith("/notifications/n1/read");
  });
});
