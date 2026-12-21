import { api } from "@/lib/api";

/** What happened to the user's sign-in sessions when they were deactivated:
 *  - "revoked": signed out everywhere (they belong to no organization now);
 *  - "retained": they still belong to another organization, so their sessions
 *    stay; their access to this organization is gone immediately;
 *  - "failed": the server could not revoke them. */
export type SessionsStatus = "revoked" | "retained" | "failed";

/** The server's answer to POST /orgs/{id}/members/{userId}/deactivate. */
export interface DeactivateResponse {
  message: string;
  expired_inboxes: number;
  sessions_revoked: boolean;
  sessions_status: SessionsStatus;
}

export interface DeactivateResult {
  /** True when the user's sessions were revoked as well. */
  sessionsRevoked: boolean;
  sessionsStatus: SessionsStatus;
  /** Inboxes on this organization's domains that were expired. */
  expiredInboxes: number;
}

/**
 * Removes a user from an organisation. The server does the session handling
 * itself, per its rule that sessions are revoked only once the user belongs to
 * no organization, and reports what it did. There is no second request: the
 * old follow-up call to the system-admin-only revoke endpoint failed for org
 * admins (a false "sessions not revoked" warning) and, for system admins,
 * signed a multi-org user out of every other organization too.
 */
export async function deactivateMember(orgId: string, userId: string): Promise<DeactivateResult> {
  const res = await api.post<DeactivateResponse>(
    `/orgs/${encodeURIComponent(orgId)}/members/${encodeURIComponent(userId)}/deactivate`,
  );
  const status: SessionsStatus =
    res?.sessions_status === "revoked" || res?.sessions_status === "retained" || res?.sessions_status === "failed"
      ? res.sessions_status
      : res?.sessions_revoked
        ? "revoked"
        : "failed";
  return {
    sessionsRevoked: status === "revoked",
    sessionsStatus: status,
    expiredInboxes: res?.expired_inboxes ?? 0,
  };
}

/** A user-facing summary of a deactivation, for a toast. */
export function describeDeactivation(who: string, result: DeactivateResult): { level: "success" | "warning"; title: string; description?: string } {
  const inboxes = result.expiredInboxes > 0
    ? ` ${result.expiredInboxes} inbox${result.expiredInboxes === 1 ? "" : "es"} on this organization's domains ${result.expiredInboxes === 1 ? "was" : "were"} expired.`
    : "";
  switch (result.sessionsStatus) {
    case "revoked":
      return { level: "success", title: `${who} deactivated`, description: `They were signed out everywhere.${inboxes}`.trim() };
    case "retained":
      return {
        level: "success",
        title: `${who} deactivated`,
        description: `Their access to this organization was removed. They stay signed in because they still belong to another organization.${inboxes}`,
      };
    default:
      return {
        level: "warning",
        title: `${who} was removed from the organization, but their sessions could not be revoked`,
        description: `They lost access to this organization's data, but may stay signed in until their session expires.${inboxes}`,
      };
  }
}
