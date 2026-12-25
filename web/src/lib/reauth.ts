import { api, ApiError } from "@/lib/api";
import type { User } from "@/types";

/** Settings sections that ask for an SSO re-authentication. */
export type ReauthSettingsSection = "general" | "storage" | "files";

/**
 * App pages an SSO re-authentication may return to, exactly as written:
 * settings sections in the settings page's own `/settings?section=<key>`
 * form. The server keeps the same allowlist and refuses anything else.
 */
export type ReauthReturnPath = "/profile/delete" | `/settings?section=${ReauthSettingsSection}`;

/** Every return path, in the server's order (the first is its default). */
export const REAUTH_RETURN_PATHS: readonly ReauthReturnPath[] = [
  "/profile/delete",
  "/settings?section=general",
  "/settings?section=storage",
  "/settings?section=files",
];

/**
 * Whether the account confirms irreversible actions with its password.
 * Accounts without one (created through SSO) confirm with a recent sign-in
 * instead. Older servers did not send has_password.
 */
export function userHasPassword(user: Pick<User, "has_password" | "sso_provider"> | null | undefined): boolean {
  if (!user) return true;
  return user.has_password ?? !user.sso_provider;
}

/** Whether a refusal asks for a fresh sign-in (403, code reauth_required). */
export function isReauthRequired(err: unknown): boolean {
  return err instanceof ApiError && err.status === 403 && (err.data as { code?: string } | undefined)?.code === "reauth_required";
}

export type ReauthResult = { ok: true } | { ok: false; error: string };

/**
 * Reads the outcome of an SSO re-authentication from the current URL
 * (?reauth=ok or ?reauth_error=…) and removes those parameters, keeping any
 * others. null when the page was not reached from a re-authentication.
 */
export function consumeReauthResult(): ReauthResult | null {
  const url = new URL(window.location.href);
  const ok = url.searchParams.get("reauth");
  const error = url.searchParams.get("reauth_error");
  if (!ok && error === null) return null;
  url.searchParams.delete("reauth");
  url.searchParams.delete("reauth_error");
  const search = url.searchParams.toString();
  window.history.replaceState(null, "", url.pathname + (search ? `?${search}` : "") + url.hash);
  if (ok === "ok") return { ok: true };
  return { ok: false, error: error || "We couldn't confirm your identity. Please try again." };
}

/**
 * Starts a re-authentication with a linked provider and navigates to it.
 * The browser comes back to returnTo with ?reauth=ok or ?reauth_error=….
 */
export async function startSSOReauth(provider: string, returnTo: ReauthReturnPath): Promise<void> {
  const res = await api.post<{ redirect_url: string }>(`/auth/sso/${encodeURIComponent(provider)}/reauth`, { return_to: returnTo });
  window.location.assign(res.redirect_url);
}
