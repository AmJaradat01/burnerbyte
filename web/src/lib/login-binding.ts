import { ApiError } from "@/lib/api";

/** Error code the API returns when a pending sign-in is redeemed by a browser
 *  other than the one it was started in. */
export const LOGIN_BINDING_MISMATCH = "login_binding_mismatch";

/** Shown when a sign-in hand-off (SSO code or session-limit choice) is
 *  refused. Sign-ins can only be finished in the browser that started them,
 *  so a link that was forwarded, or opened after the browser cleared its
 *  cookies, does not work. */
export const LOGIN_HANDOFF_FAILED =
  "This sign-in has expired or was started in a different browser. For your security, a sign-in can only be finished in the browser where it began. Please sign in again here.";

export function isLoginBindingMismatch(err: unknown): boolean {
  return err instanceof ApiError && (err.data as { code?: string } | undefined)?.code === LOGIN_BINDING_MISMATCH;
}

/** Error code the API returns for a sign-in refused because the address has
 *  not been verified yet. */
export const EMAIL_UNVERIFIED = "email_unverified";

export function isEmailUnverified(err: unknown): boolean {
  return err instanceof ApiError && (err.data as { code?: string } | undefined)?.code === EMAIL_UNVERIFIED;
}
