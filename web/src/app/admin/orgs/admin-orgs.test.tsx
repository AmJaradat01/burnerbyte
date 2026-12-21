import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, fireEvent, waitFor } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

const nav = vi.hoisted(() => ({ push: vi.fn() }));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: nav.push, replace: vi.fn(), prefetch: vi.fn(), back: vi.fn() }),
  usePathname: () => "/admin/orgs",
}));
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api } from "@/lib/api";
import AdminOrgsPage from "./page";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import type { Organization, User } from "@/types";

const get = api.get as unknown as ReturnType<typeof vi.fn>;
const org = (id: string, name: string): Organization => ({
  id, name, slug: name.toLowerCase(), settings: { max_domains: 5 }, created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z",
});

describe("admin organizations page", () => {
  beforeEach(() => {
    get.mockReset();
    nav.push.mockReset();
    useOrgStore.setState({ currentOrg: org("a", "Alpha"), orgs: [org("a", "Alpha")] });
  });

  it("refuses non-admins without calling the API", () => {
    useAuthStore.setState({ user: { id: "u", email: "u@x.io", is_system_admin: false } as User });
    renderWithClient(<AdminOrgsPage />);
    expect(screen.getByText(/only system administrators/i)).toBeInTheDocument();
    expect(get).not.toHaveBeenCalled();
  });

  it("lists every organization and opens one", async () => {
    useAuthStore.setState({ user: { id: "u", email: "u@x.io", is_system_admin: true } as User });
    get.mockResolvedValue({ data: [org("a", "Alpha"), org("b", "Beta")], total: 2, page: 1, per_page: 25, total_pages: 1 });
    renderWithClient(<AdminOrgsPage />);
    expect(await screen.findByText("Beta")).toBeInTheDocument();
    expect(get).toHaveBeenCalledWith("/admin/orgs", { page: "1", per_page: "25" });
    expect(screen.getByText("2 organizations on this platform")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Open Beta" }));
    await waitFor(() => expect(useOrgStore.getState().currentOrg?.id).toBe("b"));
    expect(nav.push).toHaveBeenCalledWith("/");
  });
});
