import { api } from "@/lib/api";
import { errorMessage } from "@/lib/errors";

export interface DeactivateResult {
  /** True when the user's sessions were revoked as well. */
  sessionsRevoked: boolean;
  /** Why revocation failed, when it did (the server's message). */
  sessionError?: string;
}

/**
 * Removes a user from an organisation, then revokes their sessions so they
 * are signed out immediately.
 *
 * The two steps are separate requests and can fail separately: the
 * membership endpoint is open to org admins, while session revocation is a
 * platform-admin endpoint and answers 403 for anyone else. A failure of the
 * first step throws (nothing changed). A failure of the second is returned,
 * not swallowed, so the caller can tell the admin the user was removed but
 * may still be signed in, instead of reporting a clean success.
 */
export async function deactivateMember(orgId: string, userId: string): Promise<DeactivateResult> {
  await api.post(`/orgs/${encodeURIComponent(orgId)}/members/${encodeURIComponent(userId)}/deactivate`);
  try {
    await api.del(`/admin/users/${encodeURIComponent(userId)}/sessions`);
    return { sessionsRevoked: true };
  } catch (err) {
    return { sessionsRevoked: false, sessionError: errorMessage(err, "session revocation failed") };
  }
}
