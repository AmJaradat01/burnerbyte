import { describe, it, expect, beforeEach } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useOrgStore } from "@/stores/org-store";
import { useAuthStore } from "@/stores/auth-store";
import { useTeamScopedPage } from "./use-team-scoped-page";
import type { Organization, Team, User } from "@/types";

const team = (id: string) => ({ id, name: `Team ${id}` }) as Team;
const VIEW = "team.webhooks.view";
const MANAGE = "team.webhooks.manage";

function seed(opts: { orgPermissions?: string[]; teamPermissions?: Record<string, string[]>; current?: Team | null; admin?: boolean }) {
  useAuthStore.setState({ user: { id: "u1", is_system_admin: !!opts.admin } as User });
  useOrgStore.setState({
    currentOrg: { id: "o1", name: "Acme" } as Organization,
    teams: [team("a"), team("b"), team("c")],
    currentTeam: opts.current ?? null,
    permissions: opts.orgPermissions ?? [],
    teamPermissions: opts.teamPermissions ?? {},
    roleLoaded: true,
  });
}

const render = () => renderHook(() => useTeamScopedPage({ view: VIEW, manage: MANAGE }));

describe("useTeamScopedPage", () => {
  beforeEach(() => seed({}));

  it("offers only the teams the viewer may view in, and shows the current one when allowed", () => {
    seed({ teamPermissions: { a: [VIEW], c: [VIEW, MANAGE] }, current: team("c") });
    const { result } = render();
    expect(result.current.allowedTeams.map((t) => t.id)).toEqual(["a", "c"]);
    expect(result.current.team?.id).toBe("c");
    expect(result.current.canManage).toBe(true);
  });

  it("falls back to the first allowed team when the current one is not allowed", () => {
    seed({ teamPermissions: { b: [VIEW] }, current: team("a") });
    const { result } = render();
    expect(result.current.team?.id).toBe("b");
    expect(result.current.canManage).toBe(false);
  });

  it("has no team when the viewer may view in none", () => {
    const { result } = render();
    expect(result.current.team).toBeNull();
    expect(result.current.permsLoaded).toBe(true);
  });

  it("org-level permission reaches every team", () => {
    seed({ orgPermissions: [VIEW, MANAGE] });
    const { result } = render();
    expect(result.current.allowedTeams).toHaveLength(3);
    expect(result.current.canManage).toBe(true);
  });

  it("shows page 1 of another team, and the page kept for a team when switching straight back", () => {
    seed({ orgPermissions: [VIEW], current: team("a") });
    const { result } = render();
    act(() => result.current.setPage(3));
    expect(result.current.page).toBe(3);
    act(() => useOrgStore.setState({ currentTeam: team("b") }));
    expect(result.current.page).toBe(1);
    act(() => useOrgStore.setState({ currentTeam: team("a") }));
    expect(result.current.page).toBe(3);
  });

  it("steps back to the last page when the list shrinks", () => {
    seed({ orgPermissions: [VIEW], current: team("a") });
    const { result } = render();
    act(() => result.current.setPage(4));
    act(() => result.current.clampToLastPage(2));
    expect(result.current.page).toBe(2);
    act(() => result.current.clampToLastPage(undefined));
    expect(result.current.page).toBe(2);
  });
});
