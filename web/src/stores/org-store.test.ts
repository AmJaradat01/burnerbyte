import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

import { api } from "@/lib/api";
import { useOrgStore } from "./org-store";
import type { Organization } from "@/types";

const get = api.get as unknown as ReturnType<typeof vi.fn>;

const org = (id: string) => ({ id, name: id }) as unknown as Organization;

const roles = {
  org_roles: [
    { value: "admin", permissions: ["org.settings.manage", "org.analytics.view"] },
    { value: "member", permissions: [] },
  ],
  team_roles: [],
  org_permissions: [],
  team_permissions: [],
};

function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe("org store role loading", () => {
  beforeEach(() => {
    get.mockReset();
    useOrgStore.setState({
      orgs: [],
      currentOrg: null,
      currentRole: null,
      permissions: [],
      roleLoaded: false,
      teams: [],
      currentTeam: null,
    });
  });

  it("publishes role and permissions together, never a role without its permissions", async () => {
    const me = deferred<{ role: string }>();
    const rl = deferred<typeof roles>();
    get.mockImplementation((path: string) => (path === "/roles" ? rl.promise : me.promise));
    useOrgStore.getState().setCurrentOrg(org("o1"));

    const seen: Array<{ role: string | null; perms: string[]; loaded: boolean }> = [];
    const unsub = useOrgStore.subscribe((s) => seen.push({ role: s.currentRole, perms: s.permissions, loaded: s.roleLoaded }));

    const p = useOrgStore.getState().fetchRole("o1");
    me.resolve({ role: "admin" });
    await Promise.resolve();
    // Membership answered first: nothing may be published yet.
    expect(useOrgStore.getState().roleLoaded).toBe(false);
    expect(useOrgStore.getState().currentRole).toBeNull();

    rl.resolve(roles);
    await p;
    unsub();

    const s = useOrgStore.getState();
    expect(s.currentRole).toBe("admin");
    expect(s.permissions).toEqual(["org.settings.manage", "org.analytics.view"]);
    expect(s.roleLoaded).toBe(true);
    expect(s.hasPermission("org.analytics.view")).toBe(true);
    // Exactly one update, and it carried everything.
    expect(seen).toEqual([{ role: "admin", perms: ["org.settings.manage", "org.analytics.view"], loaded: true }]);
  });

  it("discards a result for an organisation that is no longer current", async () => {
    const me = deferred<{ role: string }>();
    get.mockImplementation((path: string) => (path === "/roles" ? Promise.resolve(roles) : me.promise));
    useOrgStore.getState().setCurrentOrg(org("o1"));
    const p = useOrgStore.getState().fetchRole("o1");

    // The user switches org before o1's role arrives.
    useOrgStore.getState().setCurrentOrg(org("o2"));
    me.resolve({ role: "admin" });
    await p;

    const s = useOrgStore.getState();
    expect(s.currentOrg?.id).toBe("o2");
    expect(s.currentRole).toBeNull();
    expect(s.permissions).toEqual([]);
    expect(s.roleLoaded).toBe(false);
  });

  it("falls back to member with no permissions when the membership lookup fails", async () => {
    get.mockImplementation((path: string) =>
      path === "/roles" ? Promise.resolve(roles) : Promise.reject(new Error("boom"))
    );
    useOrgStore.getState().setCurrentOrg(org("o1"));
    await useOrgStore.getState().fetchRole("o1");
    const s = useOrgStore.getState();
    expect(s.currentRole).toBe("member");
    expect(s.permissions).toEqual([]);
    expect(s.roleLoaded).toBe(true);
  });

  it("keeps the role but grants nothing when the roles catalogue fails", async () => {
    get.mockImplementation((path: string) =>
      path === "/roles" ? Promise.reject(new Error("boom")) : Promise.resolve({ role: "admin" })
    );
    useOrgStore.getState().setCurrentOrg(org("o1"));
    await useOrgStore.getState().fetchRole("o1");
    const s = useOrgStore.getState();
    expect(s.currentRole).toBe("admin");
    expect(s.permissions).toEqual([]);
    expect(s.roleLoaded).toBe(true);
  });

  it("resets roleLoaded when the organisation changes", async () => {
    get.mockImplementation((path: string) => (path === "/roles" ? Promise.resolve(roles) : Promise.resolve({ role: "admin" })));
    useOrgStore.getState().setCurrentOrg(org("o1"));
    await useOrgStore.getState().fetchRole("o1");
    expect(useOrgStore.getState().roleLoaded).toBe(true);
    useOrgStore.getState().setCurrentOrg(org("o2"));
    expect(useOrgStore.getState().roleLoaded).toBe(false);
    expect(useOrgStore.getState().permissions).toEqual([]);
  });
});

describe("org store fetchOrgs", () => {
  beforeEach(() => {
    get.mockReset();
  });

  it("refreshes the current org object from the new list", async () => {
    useOrgStore.setState({ currentOrg: { id: "o1", name: "Old" } as unknown as Organization, roleLoaded: true });
    get.mockResolvedValue({ data: [{ id: "o1", name: "New" }, { id: "o2", name: "Other" }] });
    await useOrgStore.getState().fetchOrgs();
    const s = useOrgStore.getState();
    expect(s.currentOrg?.name).toBe("New");
    expect(s.roleLoaded).toBe(true);
    expect(s.orgs).toHaveLength(2);
  });

  it("drops a current org that no longer exists", async () => {
    useOrgStore.setState({
      currentOrg: { id: "gone" } as unknown as Organization,
      currentRole: "owner",
      permissions: ["org.settings.manage"],
      roleLoaded: true,
    });
    get.mockResolvedValue({ data: [{ id: "o2" }] });
    await useOrgStore.getState().fetchOrgs();
    const s = useOrgStore.getState();
    expect(s.currentOrg).toBeNull();
    expect(s.permissions).toEqual([]);
    expect(s.roleLoaded).toBe(false);
  });
});

describe("org store team roles", () => {
  beforeEach(() => {
    get.mockReset();
    useOrgStore.setState({ currentOrg: null, currentRole: null, permissions: [], roleLoaded: false, myTeams: [], teamPermissions: {}, teams: [], currentTeam: null });
  });

  const catalogue = {
    ...roles,
    team_roles: [
      { value: "lead", permissions: ["team.webhooks.manage", "team.apikeys.manage"] },
      { value: "member", permissions: ["team.webhooks.view"] },
    ],
  };

  it("loads the caller's team roles with the org role and resolves their permissions", async () => {
    get.mockImplementation(async (path: string) => {
      if (path === "/roles") return catalogue;
      if (path === "/orgs/o1/members/me/teams") {
        return { data: [
          { team_id: "t1", team_name: "A", team_slug: "a", role: "lead", is_archived: false },
          { team_id: "t2", team_name: "B", team_slug: "b", role: "member", is_archived: false },
        ] };
      }
      return { role: "member" };
    });
    useOrgStore.getState().setCurrentOrg(org("o1"));
    await useOrgStore.getState().fetchRole("o1");
    const s = useOrgStore.getState();
    expect(s.currentRole).toBe("member");
    expect(s.myTeams.map((t) => t.team_id)).toEqual(["t1", "t2"]);
    expect(s.teamPermissions).toEqual({ t1: ["team.webhooks.manage", "team.apikeys.manage"], t2: ["team.webhooks.view"] });
  });

  it("grants no team permissions when the team-role lookup fails", async () => {
    get.mockImplementation(async (path: string) => {
      if (path === "/roles") return catalogue;
      if (path.endsWith("/members/me/teams")) throw new Error("boom");
      return { role: "member" };
    });
    useOrgStore.getState().setCurrentOrg(org("o1"));
    await useOrgStore.getState().fetchRole("o1");
    expect(useOrgStore.getState().teamPermissions).toEqual({});
    expect(useOrgStore.getState().roleLoaded).toBe(true);
  });

  it("clears team permissions when the org changes, but not when the same org is re-selected", async () => {
    useOrgStore.setState({ currentOrg: org("o1"), teamPermissions: { t1: ["x"] }, roleLoaded: true });
    useOrgStore.getState().setCurrentOrg(org("o1"));
    expect(useOrgStore.getState().teamPermissions).toEqual({ t1: ["x"] });
    useOrgStore.getState().setCurrentOrg(org("o2"));
    expect(useOrgStore.getState().teamPermissions).toEqual({});
    expect(useOrgStore.getState().myTeams).toEqual([]);
  });
});

describe("org store paging", () => {
  beforeEach(() => get.mockReset());

  const paged = (n: number) => async (_path: string, params?: Record<string, string>) => {
    const page = Number(params?.page ?? 1);
    const per = Number(params?.per_page ?? 20);
    const all = Array.from({ length: n }, (_, i) => ({ id: `x${i}`, name: `n${i}` }));
    return { data: all.slice((page - 1) * per, page * per), total: n, page, per_page: per, total_pages: Math.ceil(n / per) };
  };

  it("loads every organization, not just the first page", async () => {
    useOrgStore.setState({ currentOrg: null });
    get.mockImplementation(paged(130));
    await useOrgStore.getState().fetchOrgs();
    expect(useOrgStore.getState().orgs).toHaveLength(130);
    expect(get).toHaveBeenCalledWith("/orgs", { page: "1", per_page: "100" });
  });

  it("loads every team and keeps the selected team across a refresh", async () => {
    useOrgStore.setState({ currentOrg: org("o1"), currentTeam: { id: "x120", name: "old" } as never, teams: [] });
    get.mockImplementation(paged(125));
    await useOrgStore.getState().fetchTeams("o1");
    const s = useOrgStore.getState();
    expect(s.teams).toHaveLength(125);
    expect(s.currentTeam?.id).toBe("x120");
    expect(s.currentTeam?.name).toBe("n120");
  });

  it("falls back to the first team when the selected one is gone", async () => {
    useOrgStore.setState({ currentOrg: org("o1"), currentTeam: { id: "gone" } as never, teams: [] });
    get.mockImplementation(paged(3));
    await useOrgStore.getState().fetchTeams("o1");
    expect(useOrgStore.getState().currentTeam?.id).toBe("x0");
  });
});
