import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), prefetch: vi.fn(), back: vi.fn() }),
}));
vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn() } }));

import { api } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import { UnifiedUsersTab } from "./unified-users-tab";
import type { AdminUser, Membership, User } from "@/types";

const row = (n: number): AdminUser => ({
  id: `u${n}`, email: `user${n}@acme.test`, display_name: `User ${n}`, is_system_admin: false, email_verified: true,
  created_at: "2026-12-01T00:00:00Z", updated_at: "2026-12-01T00:00:00Z", ...(n % 2 === 0 ? { org_role: "member", membership_id: `m${n}` } : {}),
});

type Query = Record<string, string>;

/** Answers the users section's requests; the platform list is 30 users, of
 *  whom those whose address contains the search match it. The server pages
 *  by 10 here (the table follows the server's total_pages), which keeps the
 *  rendered tables small. */
const SERVER_PAGE = 10;
function serve() {
  const all = Array.from({ length: 30 }, (_, i) => row(i + 1));
  vi.mocked(api.get).mockImplementation(async (path: string, query?: Query) => {
    if (path === "/admin/users") {
      const q = query ?? {};
      const matches = all.filter((u) => !q.search || u.email.includes(q.search));
      const filtered = q.filter === "members" ? matches.filter((u) => u.org_role) : matches;
      const page = Number(q.page), per = SERVER_PAGE;
      return {
        data: filtered.slice((page - 1) * per, page * per), total: filtered.length, page, per_page: per,
        total_pages: Math.ceil(filtered.length / per),
        counts: { members: matches.filter((u) => u.org_role).length, non_members: matches.filter((u) => !u.org_role).length, unverified: 0, system_admins: 0 },
      };
    }
    if (path === "/orgs/o1/members") {
      const q = query ?? {};
      const members: Membership[] = all.filter((u) => u.org_role).map((u) => ({
        id: `m-${u.id}`, user_id: u.id, org_id: "o1", role: "member", created_at: u.created_at, email: u.email, display_name: u.display_name,
      }) as Membership);
      const matches = members.filter((m) => !q.search || m.email!.includes(q.search));
      return { data: matches.slice(0, 100), total: matches.length, total_pages: Math.ceil(matches.length / 100) };
    }
    if (path === "/orgs/o1/invites") return { data: [] };
    if (path === "/roles") return { org_roles: [], team_roles: [] };
    if (path === "/admin/storage/owner") return { owner: { user_id: "u30" } };
    return {};
  });
}

const adminCalls = () => vi.mocked(api.get).mock.calls.filter(([p]) => p === "/admin/users").map(([, q]) => q as Query);
const lastAdminCall = () => adminCalls().at(-1);

function signIn(isSystemAdmin: boolean) {
  useAuthStore.setState({ user: { id: "me", email: "me@acme.test", is_system_admin: isSystemAdmin } as User } as never);
  useOrgStore.setState({ hasPermission: () => false } as never);
}

describe("Users & Members search", { timeout: 15_000 }, () => {
  beforeEach(() => {
    vi.clearAllMocks();
    serve();
  });

  it("searches every platform user on the server and pages through the matches", async () => {
    signIn(true);
    renderWithClient(<UnifiedUsersTab orgId="o1" />);
    await screen.findByText("user1@acme.test");
    expect(screen.getByRole("status")).toHaveTextContent(/^30 results$/);
    expect(lastAdminCall()).toEqual({ page: "1", per_page: "50", org_id: "o1" });
    expect(screen.queryByText("user19@acme.test")).not.toBeInTheDocument();

    // user1 and user10–user19: 11 users.
    fireEvent.change(screen.getByRole("searchbox", { name: "Search users" }), { target: { value: " user1 " } });
    expect(screen.getByRole("status")).toHaveTextContent(/^Searching…$/);
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/^11 results$/));
    expect(lastAdminCall()).toEqual({ page: "1", per_page: "50", org_id: "o1", search: "user1" });
    // Typing is debounced: one request for the whole search.
    expect(adminCalls().filter((q) => q.search)).toHaveLength(1);

    // user19, on the second page of the unfiltered list, is found.
    fireEvent.change(screen.getByRole("searchbox", { name: "Search users" }), { target: { value: "user19" } });
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/^1 result$/));
    expect(await screen.findByText("user19@acme.test")).toBeInTheDocument();
    expect(screen.queryByText("user1@acme.test")).not.toBeInTheDocument();
  });

  it("starts a new search or filter on its first page", async () => {
    signIn(true);
    renderWithClient(<UnifiedUsersTab orgId="o1" />);
    await screen.findByText("user1@acme.test");
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByText("user11@acme.test");
    expect(lastAdminCall()).toMatchObject({ page: "2" });

    fireEvent.change(screen.getByRole("searchbox", { name: "Search users" }), { target: { value: "user" } });
    await waitFor(() => expect(lastAdminCall()).toMatchObject({ page: "1", search: "user" }));
    fireEvent.click(await screen.findByRole("button", { name: "Next" }));
    await waitFor(() => expect(lastAdminCall()).toMatchObject({ page: "2", search: "user" }));

    // The summary's filter toggles reach the server too, from page 1.
    fireEvent.click(screen.getByRole("button", { name: "15 members" }));
    await waitFor(() => expect(lastAdminCall()).toMatchObject({ page: "1", search: "user", filter: "members" }));
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/^15 results$/));
  });

  it("shows the empty state for a search with no match", async () => {
    signIn(true);
    renderWithClient(<UnifiedUsersTab orgId="o1" />);
    await screen.findByText("user1@acme.test");
    fireEvent.change(screen.getByRole("searchbox", { name: "Search users" }), { target: { value: "nobody" } });
    expect(await screen.findByText("No matching users")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent(/^0 results$/);
    expect(screen.queryByRole("navigation", { name: /pagination/i })).not.toBeInTheDocument();
  });

  it("caps the search at the length the server accepts", async () => {
    signIn(true);
    renderWithClient(<UnifiedUsersTab orgId="o1" />);
    expect(await screen.findByRole("searchbox", { name: "Search users" })).toHaveAttribute("maxlength", "200");
  });

  it("searches the organization's members on the server for anyone else", async () => {
    signIn(false);
    renderWithClient(<UnifiedUsersTab orgId="o1" />);
    const table = await screen.findByRole("table");
    await within(table).findByText("user2@acme.test");
    // Members are the even users: user10, 12, 14, 16 and 18 match.
    fireEvent.change(screen.getByRole("searchbox", { name: "Search users" }), { target: { value: "user1" } });
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/^5 results$/));
    expect(api.get).toHaveBeenCalledWith("/orgs/o1/members", { page: "1", per_page: "100", search: "user1" });
    expect(adminCalls()).toHaveLength(0);
  });
});
