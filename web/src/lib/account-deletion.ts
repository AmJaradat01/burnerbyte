import { ApiError } from "@/lib/api";
import type { AccountDeletionBlockers } from "@/types";

/**
 * The blockers of a refused account deletion (409, code
 * "account_deletion_blocked"), or null when err is anything else.
 */
export function deletionBlockers(err: unknown): AccountDeletionBlockers | null {
  if (!(err instanceof ApiError) || err.status !== 409) return null;
  const data = err.data as { code?: string; blockers?: Partial<AccountDeletionBlockers> } | undefined;
  if (data?.code !== "account_deletion_blocked" || !data.blockers) return null;
  return {
    orgs: data.blockers.orgs ?? [],
    teams: data.blockers.teams ?? [],
    last_system_admin: !!data.blockers.last_system_admin,
    platform_owner: !!data.blockers.platform_owner,
  };
}

/**
 * One line per thing to hand over before the account can be deleted. self
 * words them for the account holder ("you"), otherwise for an admin acting
 * on someone else's account ("this user").
 */
export function describeDeletionBlockers(b: AccountDeletionBlockers, self: boolean): string[] {
  const who = self ? "You are" : "This user is";
  const lines: string[] = [];
  for (const o of b.orgs) {
    lines.push(`${who} the last owner of ${o.name}: make another member an owner, or delete the organization.`);
  }
  for (const t of b.teams) {
    lines.push(`${who} the last lead of ${t.name} (${t.org_name}): make another member a lead, or delete the team.`);
  }
  if (b.last_system_admin) {
    lines.push(`${who} the only system admin: make another user a system admin first.`);
  }
  if (b.platform_owner) {
    lines.push(`${who} the platform owner: transfer the owner role to another system admin first.`);
  }
  return lines;
}

/** Whether a password attempt was refused by the lockout (423, code "locked"). */
export function lockedRetryAfter(err: unknown): number | null {
  if (!(err instanceof ApiError) || err.status !== 423) return null;
  const ra = (err.data as { retry_after?: unknown } | undefined)?.retry_after;
  return typeof ra === "number" && ra > 0 ? ra : null;
}

/** "14 minutes", "1 minute", "45 seconds". */
export function formatRetryAfter(seconds: number): string {
  if (seconds >= 60) {
    const m = Math.ceil(seconds / 60);
    return `${m} minute${m === 1 ? "" : "s"}`;
  }
  const s = Math.max(1, Math.ceil(seconds));
  return `${s} second${s === 1 ? "" : "s"}`;
}
