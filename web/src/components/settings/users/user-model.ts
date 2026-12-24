import type { Membership, User } from "@/types";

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
 * The rows of the users table. A system admin sees every platform user, with
 * the organization role of those who are members; anyone else sees the
 * organization's members only.
 */
export function mergeUsers(isAdmin: boolean, users: User[], members: Membership[]): MergedUser[] {
  if (isAdmin) {
    const memberMap = new Map(members.map((m) => [m.user_id, m]));
    return users.map((u) => {
      const m = memberMap.get(u.id);
      return { ...u, org_role: m?.role, membership_id: m?.id, member_created_at: m?.created_at, last_login_at: u.last_login_at || m?.last_login_at };
    });
  }
  return members.map((m) => ({
    id: m.user_id, email: m.email ?? "", display_name: m.display_name ?? "", is_system_admin: false,
    email_verified: true, created_at: m.created_at, updated_at: m.created_at,
    org_role: m.role, membership_id: m.id, member_created_at: m.created_at, last_login_at: m.last_login_at,
  }));
}

/** Users matching the search (name, address or id) and the filter. */
export function filterUsers(users: MergedUser[], search: string, filter: UsersFilter): MergedUser[] {
  const q = search.toLowerCase();
  return users.filter((u) => {
    const matchesSearch = !q || u.email.toLowerCase().includes(q) || u.display_name.toLowerCase().includes(q) || u.id.toLowerCase().includes(q);
    const matchesFilter =
      filter === "all" ||
      (filter === "members" && !!u.org_role) ||
      (filter === "non-members" && !u.org_role) ||
      (filter === "unverified" && !u.email_verified) ||
      (filter === "admin" && u.is_system_admin);
    return matchesSearch && matchesFilter;
  });
}

export function countUsers(users: MergedUser[]) {
  return {
    members: users.filter((u) => u.org_role).length,
    nonMembers: users.filter((u) => !u.org_role).length,
    unverified: users.filter((u) => !u.email_verified).length,
  };
}
