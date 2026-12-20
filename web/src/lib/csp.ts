/**
 * The app's Content-Security-Policy, built per request by src/proxy.ts.
 *
 * Scripts are allowed by a per-request nonce plus 'strict-dynamic': Next.js
 * puts the nonce on its own framework and page scripts, and scripts those
 * load are trusted transitively. There is no 'unsafe-inline' for scripts and,
 * in production, no 'unsafe-eval' (React only needs eval in development, for
 * its debugging aids). 'self' stays as a fallback for browsers without
 * 'strict-dynamic' support, which ignore it.
 *
 * Styles keep 'unsafe-inline': React and Radix set inline style attributes,
 * and a nonce in style-src would make browsers ignore 'unsafe-inline'.
 */
export interface CspOptions {
  nonce: string;
  isDev: boolean;
  apiUrl: string;
  wsUrl: string;
}

export function buildCsp({ nonce, isDev, apiUrl, wsUrl }: CspOptions): string {
  const apiOrigin = apiUrl.replace(/\/api\/v1\/?$/, "");
  const wsOrigin = wsUrl.replace(/\/api\/v1\/ws\/?$/, "");
  const connect = Array.from(new Set(["'self'", apiUrl, wsUrl, apiOrigin, wsOrigin].filter(Boolean)));
  return [
    "default-src 'self'",
    `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'${isDev ? " 'unsafe-eval'" : ""}`,
    "style-src 'self' 'unsafe-inline'",
    `connect-src ${connect.join(" ")}`,
    // https: is needed for organisation branding — the logo an admin sets is
    // rendered in the sidebar for that org's members. Kept to https only, and
    // the server validates the scheme on write. User-settable avatars were
    // removed rather than allowed here: those would have let any member point
    // a tracking pixel at their colleagues. HTML emails are rendered in a
    // srcdoc iframe that inherits this policy, so "Load images" in the reader
    // is limited to https images too.
    "img-src 'self' https: data: blob:",
    "font-src 'self' data:",
    "frame-src 'self'",
    "object-src 'none'",
    "base-uri 'self'",
    "form-action 'self'",
    "frame-ancestors 'none'",
  ].join("; ");
}

/** A fresh, unguessable nonce: 128 random bits, base64-encoded. */
export function generateNonce(): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin);
}
