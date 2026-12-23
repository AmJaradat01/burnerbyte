/**
 * The first path segments the app has pages under (the folders of
 * src/app; a test keeps the two in step). Any other path can only be a
 * "page not found", which the app shell shows to signed-out visitors too
 * instead of sending them to the sign-in page first.
 */
export const APP_ROUTE_SEGMENTS = [
  "admin",
  "analytics",
  "api-keys",
  "audit",
  "dashboard",
  "domains",
  "email",
  "forgot-password",
  "inboxes",
  "invite",
  "login",
  "onboarding",
  "profile",
  "register",
  "reset-password",
  "settings",
  "setup",
  "teams",
  "try",
  "verify-email",
  "webhooks",
] as const;

const known = new Set<string>(APP_ROUTE_SEGMENTS);

/** Whether a path falls under one of the app's pages (or is "/"). Paths
 *  under a known segment may still not exist; those need a session first,
 *  so they never reveal which ids exist to a signed-out visitor. */
export function isKnownAppPath(pathname: string): boolean {
  const first = pathname.split("/")[1] ?? "";
  return first === "" || known.has(first);
}
