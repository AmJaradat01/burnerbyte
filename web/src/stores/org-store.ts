import { create } from "zustand";
import { api } from "@/lib/api";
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
  teams: Team[];
  currentTeam: Team | null;
  fetchOrgs: () => Promise<void>;
  setCurrentOrg: (org: Organization) => void;
  fetchTeams: (orgId: string) => Promise<void>;
  fetchRole: (orgId: string) => Promise<void>;
  setCurrentTeam: (team: Team) => void;
  hasPermission: (key: string) => boolean;
}

export const useOrgStore = create<OrgState>((set, get) => ({
  orgs: [],
  currentOrg: null,
  currentRole: null,
  permissions: [],
  roleLoaded: false,
  teams: [],
  currentTeam: null,

  fetchOrgs: async () => {
    const res = await api.get<{ data: Organization[] }>("/orgs");
    const orgs = res.data ?? [];
    set((state) => {
      if (!state.currentOrg) return { orgs };
      const fresh = orgs.find((o) => o.id === state.currentOrg!.id);
      // The current org was deleted or the user left it: drop it so the
      // bootstrap selects another (or sends a user with none to onboarding).
      if (!fresh) {
        return { orgs, currentOrg: null, currentRole: null, permissions: [], roleLoaded: false, teams: [], currentTeam: null };
      }
      // Keep currentOrg in step with the server (name, logo, settings) so
      // forms comparing against it stop reporting unsaved changes after a save.
      return { orgs, currentOrg: fresh };
    });
  },

  setCurrentOrg: (org) =>
    set({ currentOrg: org, currentRole: null, permissions: [], roleLoaded: false, teams: [], currentTeam: null }),

  fetchRole: async (orgId) => {
    // Both requests run together and the result is committed in a single
    // set(). Publishing the role first and the permissions later left a
    // window where the shell considered the role resolved while the
    // permission list was still empty, and admin-only pages redirected
    // org admins away on a hard load.
    const [meRes, rolesRes] = await Promise.allSettled([
      api.get<{ role: string }>(`/orgs/${encodeURIComponent(orgId)}/members/me`),
      api.get<RolesResponse>("/roles"),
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

    set({ currentRole: role, permissions, roleLoaded: true });
  },

  fetchTeams: async (orgId) => {
    const res = await api.get<{ data: Team[] }>(`/orgs/${orgId}/teams`);
    const teams = res.data ?? [];
    set((state) => {
      if (state.currentOrg?.id !== orgId) return state;
      return { teams, currentTeam: state.currentTeam ?? teams[0] ?? null };
    });
  },

  setCurrentTeam: (team) => set({ currentTeam: team }),

  hasPermission: (key: string) => {
    return get().permissions.includes(key);
  },
}));
