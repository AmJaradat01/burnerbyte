import { create } from "zustand";
import { api } from "@/lib/api";
import { listAll } from "@/lib/pagination";
import { resolveTeamPermissions, type MyTeamRole } from "@/lib/permissions";
import type { Organization, Team } from "@/types";

interface RoleInfo {
  id: string;
  scope: string;
  value: string;
  label: string;
  description: string;
  rank: number;
  is_system: boolean;
  permissions: string[];
}

interface RolesResponse {
  org_roles: RoleInfo[];
  team_roles: RoleInfo[];
  org_permissions: unknown[];
  team_permissions: unknown[];
}

interface OrgState {
  orgs: Organization[];
  currentOrg: Organization | null;
  currentRole: string | null;
  permissions: string[];
  /**
   * True once currentRole and permissions have both been resolved for
   * currentOrg. Permission-based redirects must wait for this: before it,
   * an empty permission list means "not loaded yet", not "not allowed".
   */
  roleLoaded: boolean;
  /** The caller's own team memberships in currentOrg (archived included). */
  myTeams: MyTeamRole[];
  /** Permissions of the caller's role in each of their teams, by team id. */
  teamPermissions: Record<string, string[]>;
  teams: Team[];
  currentTeam: Team | null;
  fetchOrgs: () => Promise<void>;
  setCurrentOrg: (org: Organization) => void;
  fetchTeams: (orgId: string) => Promise<void>;
  fetchRole: (orgId: string) => Promise<void>;
  setCurrentTeam: (team: Team) => void;
  hasPermission: (key: string) => boolean;
}

const clearedRole = { currentRole: null, permissions: [], roleLoaded: false, myTeams: [], teamPermissions: {} };

export const useOrgStore = create<OrgState>((set, get) => ({
  orgs: [],
  currentOrg: null,
  currentRole: null,
  permissions: [],
  roleLoaded: false,
  myTeams: [],
  teamPermissions: {},
  teams: [],
  currentTeam: null,

  fetchOrgs: async () => {
    // Every page: the org switcher and the bootstrap need the complete list.
    const orgs = await listAll<Organization>("/orgs");
    set((state) => {
      if (!state.currentOrg) return { orgs };
      const fresh = orgs.find((o) => o.id === state.currentOrg!.id);
      // The current org was deleted or the user left it: drop it so the
      // bootstrap selects another (or sends a user with none to onboarding).
      if (!fresh) {
        return { orgs, currentOrg: null, ...clearedRole, teams: [], currentTeam: null };
      }
      // Keep currentOrg in step with the server (name, logo, settings) so
      // forms comparing against it stop reporting unsaved changes after a save.
      return { orgs, currentOrg: fresh };
    });
  },

  setCurrentOrg: (org) => {
    if (get().currentOrg?.id === org.id) {
      set({ currentOrg: org });
      return;
    }
    set({ currentOrg: org, ...clearedRole, teams: [], currentTeam: null });
  },

  fetchRole: async (orgId) => {
    // Both requests run together and the result is committed in a single
    // set(). Publishing the role first and the permissions later left a
    // window where the shell considered the role resolved while the
    // permission list was still empty, and admin-only pages redirected
    // org admins away on a hard load.
    const [meRes, rolesRes, teamsRes] = await Promise.allSettled([
      api.get<{ role: string }>(`/orgs/${encodeURIComponent(orgId)}/members/me`),
      api.get<RolesResponse>("/roles"),
      api.get<{ data: MyTeamRole[] }>(`/orgs/${encodeURIComponent(orgId)}/members/me/teams`),
    ]);

    // The user may have switched organisation while these were in flight;
    // never apply one org's role to another.
    if (get().currentOrg?.id !== orgId) return;

    // Membership lookup failed: fall back to the least-privileged role.
    const role = meRes.status === "fulfilled" ? meRes.value?.role ?? "member" : "member";
    const permissions =
      meRes.status === "fulfilled" && rolesRes.status === "fulfilled"
        ? rolesRes.value?.org_roles?.find((r) => r.value === role)?.permissions ?? []
        : [];
    // Team roles grant team-scoped actions (webhooks, API keys, members) on
    // top of the org role. A failed lookup grants nothing extra.
    const myTeams = teamsRes.status === "fulfilled" ? teamsRes.value?.data ?? [] : [];
    const teamPermissions =
      rolesRes.status === "fulfilled" ? resolveTeamPermissions(myTeams, rolesRes.value?.team_roles ?? []) : {};

    set({ currentRole: role, permissions, roleLoaded: true, myTeams, teamPermissions });
  },

  fetchTeams: async (orgId) => {
    // Every page: the team switcher and every team select need them all.
    const teams = await listAll<Team>(`/orgs/${encodeURIComponent(orgId)}/teams`);
    set((state) => {
      if (state.currentOrg?.id !== orgId) return state;
      // Keep the selection when the team still exists (with fresh data),
      // otherwise fall back to the first team.
      const kept = state.currentTeam ? teams.find((t) => t.id === state.currentTeam!.id) : undefined;
      return { teams, currentTeam: kept ?? teams[0] ?? null };
    });
  },

  setCurrentTeam: (team) => set({ currentTeam: team }),

  hasPermission: (key: string) => {
    return get().permissions.includes(key);
  },
}));
