import type { AdminUserPatch, User } from "@/types";

/** The editable state of the user dialog. Empty strings mean "not set". */
export interface UserEditForm {
  displayName: string;
  isSystemAdmin: boolean;
  emailVerified: boolean;
  timezone: string;
  dateFormat: string;
  timeFormat: string;
  /** "any", "sso" or "password". */
  authMethodLock: string;
  /** "" for the platform default, otherwise a number 1-100. */
  maxSessions: string;
}

/** Which endpoint the dialog may use for the user it shows. */
export type UserEditMode =
  /** A system admin: PATCH /admin/users/{id}, every field. */
  | "platform-admin"
  /** The viewer's own row: PATCH /auth/me, name and display preferences. */
  | "self"
  /** An org admin looking at another member: no profile fields at all.
   *  There is no endpoint (by design) that lets an org admin rename another
   *  person; what they manage is the member's org role. */
  | "org-member";

export function userEditMode(viewerIsSystemAdmin: boolean, isSelf: boolean): UserEditMode {
  if (viewerIsSystemAdmin) return "platform-admin";
  if (isSelf) return "self";
  return "org-member";
}

export function formFromUser(u: Pick<User, "display_name" | "is_system_admin" | "email_verified" | "timezone" | "date_format" | "time_format" | "auth_method_lock" | "max_sessions">): UserEditForm {
  return {
    displayName: u.display_name ?? "",
    isSystemAdmin: u.is_system_admin,
    emailVerified: u.email_verified,
    timezone: u.timezone ?? "",
    dateFormat: u.date_format ?? "",
    timeFormat: u.time_format ?? "",
    authMethodLock: u.auth_method_lock ?? "any",
    maxSessions: u.max_sessions != null ? String(u.max_sessions) : "",
  };
}

/** An optional value: undefined leaves it alone; "" becomes null (clear). */
function optional(before: string, after: string): string | null | undefined {
  if (before === after) return undefined;
  const v = after.trim();
  return v === "" ? null : v;
}

/** Validation message for the session-limit field, or null when valid. */
export function maxSessionsError(value: string): string | null {
  if (value.trim() === "") return null;
  const n = Number(value);
  if (!Number.isInteger(n) || n < 1 || n > 100) return "Session limit must be a whole number from 1 to 100";
  return null;
}

/**
 * The PATCH /admin/users/{id} body for a system admin's edit: only the
 * fields that changed, with null to clear an override (session limit,
 * timezone, formats) back to the platform default.
 */
export function buildAdminUserPatch(before: UserEditForm, after: UserEditForm): AdminUserPatch {
  const body: AdminUserPatch = {};
  if (after.displayName !== before.displayName) body.display_name = after.displayName.trim();
  if (after.isSystemAdmin !== before.isSystemAdmin) body.is_system_admin = after.isSystemAdmin;
  if (after.emailVerified !== before.emailVerified) body.email_verified = after.emailVerified;
  if (after.authMethodLock !== before.authMethodLock) body.auth_method_lock = after.authMethodLock === "sso" || after.authMethodLock === "password" ? after.authMethodLock : null;
  const maxSessions = optional(before.maxSessions, after.maxSessions);
  if (maxSessions !== undefined) body.max_sessions = maxSessions === null ? null : Number(maxSessions);
  for (const [key, b, a] of [
    ["timezone", before.timezone, after.timezone],
    ["date_format", before.dateFormat, after.dateFormat],
    ["time_format", before.timeFormat, after.timeFormat],
  ] as const) {
    const v = optional(b, a);
    if (v !== undefined) body[key] = v;
  }
  return body;
}

/** The PATCH /auth/me body for the viewer's own edit: changed fields only. */
export function buildProfilePatch(before: UserEditForm, after: UserEditForm): Record<string, string> {
  const body: Record<string, string> = {};
  if (after.displayName !== before.displayName) body.display_name = after.displayName.trim();
  if (after.timezone !== before.timezone) body.timezone = after.timezone.trim();
  if (after.dateFormat !== before.dateFormat) body.date_format = after.dateFormat;
  if (after.timeFormat !== before.timeFormat) body.time_format = after.timeFormat;
  return body;
}
