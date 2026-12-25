import type { AdminUser, Membership, User } from "@/types";

/** A platform user joined with their membership in the current organization. */
export type MergedUser = User & {
  org_role?: string;
  membership_id?: string;
  member_created_at?: string;
  last_login_at?: string;
  max_sessions?: number | null;
};

export type UsersFilter = "all" | "members" | "non-members" | "unverified" | "admin";

export const ROLE_COLORS: Record<string, string> = {
  owner: "bg-secondary text-secondary-foreground border-border",
  admin: "bg-info/10 text-info border-info/20",
  member: "bg-muted text-foreground border-border",
};

/** Select value standing for "no override" (Radix Select has no empty value). */
export const DEFAULT_PREF = "__default__";

export const deactivateDescription = (who: string) =>
  `${who} will be removed from the organization and all its teams, and their inboxes on this organization's domains will expire. If they belong to no other organization they are also signed out everywhere. The account is preserved for audit purposes.`;

/** The name to show for a user: their display name, else their address. */
/** Why the platform owner cannot be deleted or lose the system admin role. */
export const OWNER_DELETE_REASON =
  "The platform owner cannot be deleted. Transfer the owner role to another system admin first (Settings → Storage).";
export const OWNER_DEMOTE_REASON =
  "The platform owner must stay a system admin. Transfer the owner role to another system admin first (Settings → Storage).";

export const userLabel = (u: Pick<User, "display_name" | "email">) => u.display_name || u.email;

/** First letter of the name or address, for the avatar tile. */
export const userInitial = (u: Pick<User, "display_name" | "email">) => userLabel(u).charAt(0).toUpperCase();

/** Compact "last active" age: minutes, hours, then days. */
export function lastActiveLabel(date: string, now: number = Date.now()): string {
  const diff = now - new Date(date).getTime();
  const mins = Math.floor(diff / 60000);
  if (mins < 60) return `${mins}m ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  return `${Math.floor(hrs / 24)}d ago`;
}

/**
 * The rows of the users table. A system admin sees platform users, each with
 * their membership in this organization as the server joined it; anyone else
 * sees the organization's members only.
 */
export function mergeUsers(isAdmin: boolean, users: AdminUser[], members: Membership[]): MergedUser[] {
  if (isAdmin) return users;
  return members.map((m) => ({
    id: m.user_id, email: m.email ?? "", display_name: m.display_name ?? "", is_system_admin: false,
    email_verified: true, created_at: m.created_at, updated_at: m.created_at,
    org_role: m.role, membership_id: m.id, member_created_at: m.created_at, last_login_at: m.last_login_at,
  }));
}

/** The users table's filters as GET /admin/users names them. */
const FILTER_PARAM: Record<UsersFilter, string> = {
  all: "all", members: "members", "non-members": "non_members", unverified: "unverified", admin: "system_admins",
};

/** Users shown per page of the platform list. */
export const ADMIN_USERS_PER_PAGE = 50;

/** Longest search the user and member lists accept (the server refuses more). */
export const MAX_USER_SEARCH = 200;

/**
 * The query of GET /admin/users for a page of the table. The search and the
 * filter run on the server over every user, so the page, its total and the
 * filter counts all describe the whole matching list.
 */
export function adminUsersQuery(orgId: string, page: number, search: string, filter: UsersFilter): Record<string, string> {
  const q: Record<string, string> = { page: String(page), per_page: String(ADMIN_USERS_PER_PAGE), org_id: orgId };
  const text = search.trim();
  if (text) q.search = text;
  if (filter !== "all") q.filter = FILTER_PARAM[filter];
  return q;
}
