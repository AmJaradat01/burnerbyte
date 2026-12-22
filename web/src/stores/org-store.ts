import { create } from "zustand";
import { api, ApiError } from "@/lib/api";
import { useAuthStore } from "@/stores/auth-store";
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

/** GET /orgs/{orgId}/members/me: the caller's own membership. */
export interface MyMembership {
  id: string;
  user_id: string;
  org_id: string;
  role: string;
  created_at: string;
  /** Permission keys the caller's org role holds. */
  permissions?: string[];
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
  /**
   * The last attempt to resolve the role failed and a retry is scheduled.
   * Until one succeeds the store holds either the previously resolved state
   * for this org or nothing at all; it never substitutes another role.
   */
  roleError: boolean;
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

const clearedRole = {
  currentRole: null,
  permissions: [],
  roleLoaded: false,
  roleError: false,
  myTeams: [],
  teamPermissions: {},
};

// Retry of a failed role resolution, with exponential backoff. Module state:
// there is one store and one current org.
const ROLE_RETRY_BASE_MS = 2_000;
const ROLE_RETRY_MAX_MS = 30_000;
let roleRetryTimer: ReturnType<typeof setTimeout> | undefined;
let roleRetryAttempts = 0;

function cancelRoleRetry() {
  if (roleRetryTimer) clearTimeout(roleRetryTimer);
  roleRetryTimer = undefined;
}

/**
 * Whether a /members/me failure says the caller is not a member of the org
 * (403 for a member, 404 for a system admin who does not belong to it), as
 * opposed to a failure worth retrying (network, 429, 5xx).
 */
export function isNotMemberAnswer(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 403 || err.status === 404);
}

/** Delay before the next role retry, doubling from 2s up to 30s. */
export function roleRetryDelay(attempt: number): number {
  return Math.min(ROLE_RETRY_MAX_MS, ROLE_RETRY_BASE_MS * 2 ** attempt);
}

export const useOrgStore = create<OrgState>((set, get) => ({
  orgs: [],
  currentOrg: null,
  currentRole: null,
  permissions: [],
  roleLoaded: false,
  roleError: false,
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
        cancelRoleRetry();
        roleRetryAttempts = 0;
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
    cancelRoleRetry();
    roleRetryAttempts = 0;
    set({ currentOrg: org, ...clearedRole, teams: [], currentTeam: null });
  },

  fetchRole: async (orgId) => {
    // All requests run together and the result is committed in a single
    // set(). Publishing the role first and the permissions later left a
    // window where the shell considered the role resolved while the
    // permission list was still empty, and admin-only pages redirected
    // org admins away on a hard load.
    const [meRes, rolesRes, teamsRes] = await Promise.allSettled([
      api.get<MyMembership>(`/orgs/${encodeURIComponent(orgId)}/members/me`),
      api.get<RolesResponse>("/roles"),
      api.get<{ data: MyTeamRole[] }>(`/orgs/${encodeURIComponent(orgId)}/members/me/teams`),
    ]);

    // The user may have switched organisation while these were in flight;
    // never apply one org's role to another.
    if (get().currentOrg?.id !== orgId) return;

    // The org role and its permissions come from the caller's own
    // membership, which any member may read. The role catalogue is only a
    // source for the permissions of that same role (older servers did not
    // include them); it is never used to pick a role.
    const me = meRes.status === "fulfilled" ? meRes.value : undefined;
    const catalogue = rolesRes.status === "fulfilled" ? rolesRes.value : undefined;
    const role = me?.role || null;
    let permissions: string[] | null = null;
    if (role && Array.isArray(me?.permissions)) {
      permissions = me.permissions;
    } else if (role && catalogue) {
      permissions = catalogue.org_roles?.find((r) => r.value === role)?.permissions ?? [];
    }
    // Team roles grant team-scoped actions (webhooks, API keys, members) on
    // top of the org role; they need the team roles and the catalogue.
    const teamsKnown = teamsRes.status === "fulfilled" && !!catalogue;

    if (role && permissions && teamsKnown) {
      cancelRoleRetry();
      roleRetryAttempts = 0;
      const myTeams = teamsRes.value?.data ?? [];
      const teamPermissions = resolveTeamPermissions(myTeams, catalogue.team_roles ?? []);
      set({ currentRole: role, permissions, roleLoaded: true, roleError: false, myTeams, teamPermissions });
      return;
    }

    // 403/404 from /members/me is permanent, not a blip: the caller is not
    // (or no longer) a member of this org, e.g. removed or deactivated while
    // the app was open. Retrying would only show "Retrying…" forever with the
    // old role's navigation. Stop, drop the role and reload the org list, so
    // the org disappears and the bootstrap selects another one (or sends a
    // user left with none to onboarding). A system admin may open an org
    // without belonging to it (404): nothing to retry and nothing to drop.
    const meErr = meRes.status === "rejected" ? meRes.reason : undefined;
    if (isNotMemberAnswer(meErr)) {
      cancelRoleRetry();
      roleRetryAttempts = 0;
      if (useAuthStore.getState().user?.is_system_admin) {
        set({ ...clearedRole });
        return;
      }
      set({ ...clearedRole, teams: [], currentTeam: null });
      await get().fetchOrgs().catch(() => {});
      // Normally the org is gone from the list now and another is selected.
      // If it is still there (the list could not be loaded, or membership
      // came back meanwhile), settle on a state that grants nothing rather
      // than waiting forever; the next selection or reload resolves again.
      if (get().currentOrg?.id === orgId) set({ roleLoaded: true });
      return;
    }

    // Something could not be resolved. Never fall back to another role's
    // permissions: keep what was already resolved for this org, or hold a
    // minimal state that grants nothing (no management navigation), and try
    // again with backoff.
    const prev = get();
    if (role && permissions) {
      // The org role is known; only the team roles are missing. Keep the
      // previous team grants if this org was resolved before, else none.
      set({
        currentRole: role,
        permissions,
        roleError: true,
        ...(prev.roleLoaded ? {} : { myTeams: [], teamPermissions: {} }),
      });
    } else if (prev.roleLoaded) {
      set({ roleError: true });
    } else {
      set({ ...clearedRole, roleError: true });
    }
    cancelRoleRetry();
    roleRetryTimer = setTimeout(() => {
      roleRetryTimer = undefined;
      if (get().currentOrg?.id === orgId) get().fetchRole(orgId).catch(() => {});
    }, roleRetryDelay(roleRetryAttempts++));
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
