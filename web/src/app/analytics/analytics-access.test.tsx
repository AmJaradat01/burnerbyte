import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

const replace = vi.fn();
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace, back: vi.fn() }),
  usePathname: () => "/analytics",
  useSearchParams: () => new URLSearchParams(),
}));

import { api } from "@/lib/api";
import { useOrgStore } from "@/stores/org-store";
import { useAuthStore } from "@/stores/auth-store";
import AnalyticsPage from "./page";

const org = { id: "org-1", name: "Org", slug: "org" };

// Opening an org page directly without the permission it needs shows a
// "no access" state instead of firing requests that can only fail with 403
// and offering a retry that never works.
describe("analytics page without org.analytics.view", () => {
  beforeEach(() => {
    vi.mocked(api.get).mockReset();
    replace.mockReset();
    useAuthStore.setState({ user: { id: "u1", email: "a@b.c", is_system_admin: false } as never });
  });

  it("shows no access and sends a member without org.view to their teams", async () => {
    useOrgStore.setState({ currentOrg: org as never, teams: [], roleLoaded: true, permissions: ["org.members.view"], teamPermissions: { t1: ["team.view"] } });
    renderWithClient(<AnalyticsPage />);
    expect(screen.getByText("No access")).toBeInTheDocument();
    expect(api.get).not.toHaveBeenCalled();
    screen.getByRole("button", { name: "Go to your teams" }).click();
    expect(replace).toHaveBeenCalledWith("/teams");
  });

  it("offers the inbox home to a member who has org.view", () => {
    useOrgStore.setState({ currentOrg: org as never, teams: [], roleLoaded: true, permissions: ["org.view"], teamPermissions: {} });
    renderWithClient(<AnalyticsPage />);
    screen.getByRole("button", { name: "Go to your inboxes" }).click();
    expect(replace).toHaveBeenCalledWith("/");
  });

  it("keeps the loading placeholder until the role is known", () => {
    useOrgStore.setState({ currentOrg: org as never, teams: [], roleLoaded: false, permissions: [], teamPermissions: {} });
    renderWithClient(<AnalyticsPage />);
    expect(screen.getByRole("status")).toHaveTextContent("Loading analytics");
    expect(screen.queryByText("No access")).not.toBeInTheDocument();
    expect(api.get).not.toHaveBeenCalled();
  });
});
