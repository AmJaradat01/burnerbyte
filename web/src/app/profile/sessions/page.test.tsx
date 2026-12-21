import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, fireEvent, waitFor, within } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { api } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import SessionsPage from "./page";
import type { Session } from "@/types";

const mocked = api as unknown as Record<"get" | "del", ReturnType<typeof vi.fn>>;

const firefox = "Mozilla/5.0 (X11; Linux x86_64; rv:120.0) Gecko/20100101 Firefox/120.0";
const chrome = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36";

// The other device was used most recently; this one is the server-marked
// current session.
const sessions: Session[] = [
  { id: "other", user_id: "u", user_agent: chrome, last_used_at: new Date().toISOString(), expires_at: new Date(Date.now() + 86400000).toISOString(), created_at: new Date().toISOString(), current: false },
  { id: "mine", user_id: "u", user_agent: firefox, last_used_at: new Date(Date.now() - 3600000).toISOString(), expires_at: new Date(Date.now() + 86400000).toISOString(), created_at: new Date().toISOString(), current: true },
];

describe("sessions page", () => {
  let logout: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.clearAllMocks();
    logout = vi.fn().mockResolvedValue(undefined);
    useAuthStore.setState({ logout } as never);
    mocked.get.mockResolvedValue(sessions);
    mocked.del.mockResolvedValue(undefined);
  });

  it("marks the session the server says is current, not the most recently used one", async () => {
    renderWithClient(<SessionsPage />);
    const rows = await screen.findAllByRole("row");
    const mine = rows.find((r) => within(r).queryByText(/Firefox/))!;
    const other = rows.find((r) => within(r).queryByText(/Chrome/))!;

    expect(within(mine).getByText("Current")).toBeInTheDocument();
    expect(within(other).queryByText("Current")).not.toBeInTheDocument();
    // The current session is not offered as a normal revoke.
    expect(within(mine).queryByRole("button", { name: /revoke session/i })).not.toBeInTheDocument();
    expect(within(other).getByRole("button", { name: /revoke session/i })).toBeInTheDocument();
  });

  it("revokes another device normally", async () => {
    renderWithClient(<SessionsPage />);
    fireEvent.click(await screen.findByRole("button", { name: /revoke session from chrome/i }));
    await waitFor(() => expect(mocked.del).toHaveBeenCalledWith("/auth/sessions/other"));
    expect(logout).not.toHaveBeenCalled();
  });

  it("ending this device's session warns and signs out", async () => {
    renderWithClient(<SessionsPage />);
    fireEvent.click(await screen.findByRole("button", { name: /sign out of this device/i }));
    expect(await screen.findByText(/this is the session you are using now/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /^sign out$/i }));
    await waitFor(() => expect(logout).toHaveBeenCalled());
    expect(mocked.del).not.toHaveBeenCalled();
  });
});
