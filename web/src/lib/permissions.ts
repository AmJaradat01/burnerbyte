/**
 * UI permission checks, kept in step with the backend RBAC checker
 * (internal/auth/rbac/rbac.go).
 *
 * - Org permissions come from the caller's org role.
 * - A team permission is granted, as in RequireTeamPermission, when the
 *   caller is a system admin, or their ORG role explicitly holds that team.*
 *   key (the org-level fallback), or their role in THAT team holds it.
 *   An org role never borrows the permissions of a team role with the same
 *   name, and rank alone grants nothing.
 */

export interface RoleDefinition {
  value: string;
  permissions: string[];
}

export interface MyTeamRole {
  team_id: string;
  team_name: string;
  team_slug: string;
  role: string;
  is_archived: boolean;
}

export interface PermissionContext {
  isSystemAdmin: boolean;
  /** Permissions of the caller's org role in the current org. */
  orgPermissions: readonly string[];
  /** Permissions of the caller's team role, keyed by team id. */
  teamPermissions: Readonly<Record<string, readonly string[]>>;
}

/** Map each of the caller's teams to the permissions of the role held there. */
export function resolveTeamPermissions(
  memberships: readonly MyTeamRole[],
  teamRoles: readonly RoleDefinition[],
): Record<string, string[]> {
  const byRole = new Map(teamRoles.map((r) => [r.value, r.permissions ?? []]));
  const out: Record<string, string[]> = {};
  for (const m of memberships) out[m.team_id] = [...(byRole.get(m.role) ?? [])];
  return out;
}

export function canOrg(ctx: PermissionContext, key: string): boolean {
  return ctx.isSystemAdmin || ctx.orgPermissions.includes(key);
}

export function canTeam(ctx: PermissionContext, teamId: string | null | undefined, key: string): boolean {
  if (ctx.isSystemAdmin) return true;
  if (!teamId) return false;
  if (ctx.orgPermissions.includes(key)) return true;
  return ctx.teamPermissions[teamId]?.includes(key) ?? false;
}

/** True when some team of the caller's, or the org-level fallback, grants key. */
export function canAnyTeam(ctx: PermissionContext, key: string): boolean {
  if (ctx.isSystemAdmin || ctx.orgPermissions.includes(key)) return true;
  return Object.values(ctx.teamPermissions).some((perms) => perms.includes(key));
}

/** The teams in `teams` on which key is granted, in their original order. */
export function teamsWith<T extends { id: string }>(ctx: PermissionContext, teams: readonly T[], key: string): T[] {
  return teams.filter((t) => canTeam(ctx, t.id, key));
}

export type NavHref =
  | "/dashboard"
  | "/domains"
  | "/teams"
  | "/webhooks"
  | "/api-keys"
  | "/audit"
  | "/analytics"
  | "/settings"
  | "/admin/orgs";

/**
 * The management pages the caller can actually use, in navigation order.
 * Each entry mirrors the permission the page's main API call requires.
 */
export function visibleManageHrefs(ctx: PermissionContext, hasOrg: boolean): NavHref[] {
  const out: NavHref[] = [];
  if (hasOrg) {
    if (canOrg(ctx, "org.analytics.view")) out.push("/dashboard");
    if (canOrg(ctx, "org.domains.view")) out.push("/domains");
    // A member without org.view still lists their own teams there (GET
    // /orgs/{id}/teams answers them with just their teams).
    if (canOrg(ctx, "org.view") || hasTeams(ctx)) out.push("/teams");
    if (canAnyTeam(ctx, "team.webhooks.view")) out.push("/webhooks");
    if (canAnyTeam(ctx, "team.apikeys.view")) out.push("/api-keys");
    if (canOrg(ctx, "org.audit.view")) out.push("/audit");
    if (canOrg(ctx, "org.analytics.view")) out.push("/analytics");
    if (canOrg(ctx, "org.settings.manage")) out.push("/settings");
  } else if (ctx.isSystemAdmin) {
    // No org: a system admin still runs the platform-level surfaces.
    out.push("/audit", "/settings");
  }
  if (ctx.isSystemAdmin) out.push("/admin/orgs");
  return out;
}

/**
 * The team a team-scoped page should show: the current team when the user
 * may use it there, otherwise the first team they may use.
 */
export function pickTeam<T extends { id: string }>(allowed: readonly T[], current: T | null | undefined): T | null {
  if (current && allowed.some((t) => t.id === current.id)) return current;
  return allowed[0] ?? null;
}

/**
 * Where to send a member from an org page they may not use. A member whose
 * role lacks org.view (custom roles can leave it out) but who belongs to a
 * team gets their teams list; everyone else their inbox home.
 */
export function orgFallbackHref(ctx: PermissionContext): "/teams" | "/" {
  return !canOrg(ctx, "org.view") && hasTeams(ctx) ? "/teams" : "/";
}

/** Whether the caller belongs to at least one team in the current org. */
function hasTeams(ctx: PermissionContext): boolean {
  return Object.keys(ctx.teamPermissions).length > 0;
}

/**
 * The redirect for the org landing page (/dashboard, the org overview), or
 * null when the caller may use it. Before, every member without
 * org.analytics.view went to the inbox home; a member without org.view now
 * goes to their teams instead.
 */
export function dashboardRedirect(ctx: PermissionContext): "/teams" | "/" | null {
  return canOrg(ctx, "org.analytics.view") ? null : orgFallbackHref(ctx);
}
