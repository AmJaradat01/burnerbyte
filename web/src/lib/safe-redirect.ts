/**
 * Returns a safe in-app redirect target (path + query + hash), or "/" when the
 * input could send the user anywhere other than this origin.
 *
 * Prefix checks alone are not enough: browsers normalise "\" to "/" and strip
 * tab / newline characters from URLs before resolving them, so "/\evil.com"
 * and "/\t/evil.com" both become the protocol-relative "//evil.com". The rule
 * here is therefore two-stage:
 *
 *  1. Reject anything a browser might rewrite before resolution: backslashes
 *     (literal or percent-encoded as %5C), any ASCII control character or
 *     whitespace, and anything that does not start with a single "/".
 *  2. Resolve what is left against the current origin with the URL parser —
 *     the same algorithm the browser will use — and require the result to stay
 *     on that origin. Only the path, query and hash are returned, so the caller
 *     never navigates to an absolute URL built from user input.
 *
 * During SSR there is no window, so a fixed placeholder origin is used; only the
 * same-origin relationship matters, never the origin itself.
 */
const SSR_ORIGIN = "http://ssr.invalid";

// \x00-\x20 covers every ASCII control character plus space; \x7f is DEL.
// eslint-disable-next-line no-control-regex
const UNSAFE_CHARS = /[\x00-\x20\x7f\\]|%5c/i;

export function safeRedirect(url: string | null | undefined): string {
  if (!url || typeof url !== "string") return "/";
  if (UNSAFE_CHARS.test(url)) return "/";
  // Must be an absolute path: "/x", never "//x" (protocol-relative) and never
  // a scheme ("javascript:", "data:", "https:") or a bare host.
  if (!url.startsWith("/") || url.startsWith("//")) return "/";

  const origin =
    typeof window !== "undefined" && window.location?.origin && window.location.origin !== "null"
      ? window.location.origin
      : SSR_ORIGIN;

  let resolved: URL;
  try {
    resolved = new URL(url, origin);
  } catch {
    return "/";
  }
  if (resolved.origin !== origin) return "/";
  // A path that decodes to a protocol-relative form (e.g. "/%2F/evil.com" is
  // served as "//evil.com" by some routers) is refused as well.
  let decodedPath: string;
  try {
    decodedPath = decodeURIComponent(resolved.pathname);
  } catch {
    return "/";
  }
  if (decodedPath.startsWith("//") || decodedPath.includes("\\")) return "/";

  return resolved.pathname + resolved.search + resolved.hash;
}
