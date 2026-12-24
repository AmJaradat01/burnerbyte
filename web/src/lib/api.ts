export const API_BASE = process.env.NEXT_PUBLIC_API_URL || "http://localhost:8080/api/v1";
export const WS_BASE = process.env.NEXT_PUBLIC_WS_URL || "ws://localhost:8080/api/v1/ws";

/** The API server's origin, without the /api/v1 prefix. The health endpoints
 *  (/healthz, /readyz) and /metrics are served at the root, not under the API
 *  version prefix, so they cannot be reached through API_BASE. A relative
 *  fetch("/readyz") hits the Next.js server instead and 404s. */
export const API_ORIGIN = API_BASE.replace(/\/api\/v1\/?$/, "");

// Access token is kept in memory only — never persisted to localStorage.
// This mitigates XSS token theft. The refresh token lives in an httpOnly
// cookie set by the backend (use_cookie mode), so no credential survives in
// script-readable storage; on page reload the cookie mints a new access token.
let _accessToken: string | null = null;

// The httpOnly cookie is invisible to JavaScript, so this non-sensitive flag
// records that a session exists. It only gates whether the app bothers
// attempting a refresh — the cookie itself remains the credential.
const SESSION_HINT_KEY = "bb_has_session";

export function setSessionHint(on: boolean) {
  if (typeof window === "undefined") return;
  if (on) localStorage.setItem(SESSION_HINT_KEY, "1");
  else localStorage.removeItem(SESSION_HINT_KEY);
}

/** Whether a session plausibly exists: the cookie-era hint, or a legacy
 * pre-cookie refresh token that can still be migrated. */
export function hasSession(): boolean {
  if (typeof window === "undefined") return false;
  return localStorage.getItem(SESSION_HINT_KEY) === "1" || localStorage.getItem("refresh_token") !== null;
}

function clearSessionState() {
  _accessToken = null;
  if (typeof window === "undefined") return;
  localStorage.removeItem("refresh_token"); // legacy pre-cookie storage
  localStorage.removeItem(SESSION_HINT_KEY);
}

export function getAccessToken(): string | null {
  return _accessToken;
}

export function setAccessToken(token: string | null) {
  _accessToken = token;
}

/**
 * Endpoints that exchange credentials rather than use a session. A 401 from
 * one of these is the server rejecting the credentials in the request (wrong
 * password, expired reset or verification token, spent SSO code), so the
 * refresh-and-redirect path must not run for them — that turned a mistyped
 * password into "session expired". Matching is on the path, with or without
 * a trailing segment (e.g. /auth/verify-email/{token}).
 */
const CREDENTIAL_ENDPOINTS = [
  "/auth/login",
  "/auth/login/resolve",
  "/auth/login/pending-sessions",
  "/auth/sso/exchange",
  "/auth/register",
  "/auth/refresh",
  "/auth/logout",
  "/auth/forgot-password",
  "/auth/reset-password",
  "/auth/verify-email",
  "/auth/resend-verification",
];

export function isCredentialEndpoint(path: string): boolean {
  const p = path.split(/[?#]/, 1)[0].replace(/\/+$/, "");
  return CREDENTIAL_ENDPOINTS.some((e) => p === e || p.startsWith(`${e}/`));
}

/**
 * Why the session ended:
 * - "expired": a request found it dead and the refresh cookie could not
 *   revive it.
 * - "reauth_revoked": the server signed it out after too many wrong
 *   passwords in a row while confirming a sensitive action (401, code
 *   session_revoked_reauth). Refreshing is pointless: the sign-in is gone.
 */
export type SessionEndReason = "expired" | "reauth_revoked";

/** Code of the 401 that ends a session after repeated wrong passwords on a
 *  password change, account deletion or organization deletion. */
export const SESSION_REVOKED_REAUTH = "session_revoked_reauth";

/** Whether err is the server signing this session out after repeated wrong
 *  passwords (401, code session_revoked_reauth). The session is already
 *  cleared and the auth store notified; callers just stop. */
export function isSessionRevokedReauth(err: unknown): boolean {
  return err instanceof ApiError && err.status === 401 && (err.data as { code?: string } | undefined)?.code === SESSION_REVOKED_REAUTH;
}

type SessionExpiredListener = (reason: SessionEndReason) => void;
const sessionExpiredListeners = new Set<SessionExpiredListener>();

/**
 * Subscribe to "the session is gone and could not be refreshed". Returns an
 * unsubscribe function. The auth store uses this to clear the signed-in user;
 * routing is then handled by the app shell's guard.
 */
export function onSessionExpired(listener: SessionExpiredListener): () => void {
  sessionExpiredListeners.add(listener);
  return () => {
    sessionExpiredListeners.delete(listener);
  };
}

function notifySessionExpired(reason: SessionEndReason = "expired") {
  for (const l of sessionExpiredListeners) {
    try {
      l(reason);
    } catch (err) {
      console.error("session-expired listener failed", err);
    }
  }
}

interface RequestOptions extends RequestInit {
  params?: Record<string, string>;
  // Internal: set on the retried request after a token refresh so a dead
  // session can't trigger an endless refresh loop.
  _retry?: boolean;
  // Internal: answer a Conditional<T> (see api.getConditional) instead of
  // the body, so a 304 is a result rather than an error.
  _conditional?: boolean;
}

/**
 * The answer to a conditional GET: the new body and its ETag, or "not
 * modified" when the server's copy still matches the ETag that was sent.
 */
export type Conditional<T> = { modified: true; data: T; etag: string | null } | { modified: false };

/**
 * What a refresh attempt established:
 * - "refreshed": a new access token is in memory.
 * - "signed-out": the server definitively refused the session (401/403), or
 *   no session exists to refresh.
 * - "unavailable": the server could not answer (network failure, 429, 5xx).
 *   The session may well be fine; nothing is cleared.
 */
export type RefreshOutcome = "refreshed" | "signed-out" | "unavailable";

/** Error code on the ApiError thrown when a request needed a refresh and the
 *  server could not be reached to do it. */
export const SESSION_UNAVAILABLE = "session_unavailable";

/** Error code of the 409 an org, team or domain delete or transfer (or an
 *  account deletion or deactivation) answers when other requests kept
 *  changing the same data and it gave up. Nothing was changed. */
export const CONCURRENT_CHANGES = "concurrent_changes";

/** What to tell the user for a CONCURRENT_CHANGES answer. */
export const CONCURRENT_CHANGES_MESSAGE = "Someone else changed this at the same time; try again.";

/** True for the 409 that means "other requests changed this meanwhile". */
export function isConcurrentChanges(err: unknown): boolean {
  if (!(err instanceof ApiError) || err.status !== 409) return false;
  const data = err.data as { code?: unknown } | undefined;
  return data?.code === CONCURRENT_CHANGES;
}

let refreshPromise: Promise<RefreshOutcome> | null = null;

async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const { params, _retry, _conditional, ...init } = opts;
  let url = `${API_BASE}${path}`;
  if (params) {
    const qs = new URLSearchParams(params).toString();
    url += `?${qs}`;
  }

  // After a page load the access token is gone (it lives in memory only) while
  // the refresh cookie persists. When a session plausibly exists, refresh
  // before the first request instead of sending it without a token: the
  // server would answer an expected 401, which the browser logs as an error
  // on every load. A refused refresh clears the session hint, so the request
  // below then goes out unauthenticated and the usual 401 path signs out.
  if (!_accessToken && !_retry && !isCredentialEndpoint(path) && hasSession()) {
    if ((await tryRefresh()) === "signed-out") clearSessionState();
  }

  const token = _accessToken;
  const headers: Record<string, string> = {
    ...(init.headers as Record<string, string>),
  };
  // Only set Content-Type for requests with a body
  if (init.body) {
    headers["Content-Type"] = "application/json";
  }
  if (token) headers["Authorization"] = `Bearer ${token}`;

  // Auth and setup endpoints exchange the httpOnly refresh cookie; everything
  // else stays credential-free so the cookie is never attached to (or relied
  // on by) regular API traffic.
  const withCredentials = path.startsWith("/auth/") || path.startsWith("/setup/");
  let res: Response;
  try {
    res = await fetch(url, {
      ...init,
      headers,
      ...(withCredentials ? { credentials: "include" as const } : {}),
    });
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") throw err;
    // Offline, DNS, connection reset: say so as an ApiError (status 0) so
    // callers can tell "could not reach the server" from a server answer.
    throw new ApiError("network error", 0, { code: "network_error" });
  }

  // Attempt a refresh on a 401 from a regular endpoint — including the
  // page-reload bootstrap, where there is no in-memory token yet but the
  // refresh cookie persists. tryRefresh() reports "signed-out" when no
  // session plausibly exists, so this can't loop; _retry caps it at a single
  // retry.
  //
  // Credential endpoints are excluded: a 401 from /auth/login means "wrong
  // password", not "your session expired", and must reach the form with the
  // server's own message instead of wiping the session and redirecting.
  if (res.status === 401 && !isCredentialEndpoint(path)) {
    const body = await res.json().catch(() => null);
    // Signed out by the server for repeated wrong passwords: the sign-in is
    // revoked, so a refresh cannot help. End the session at once and say why.
    if (body?.code === SESSION_REVOKED_REAUTH) {
      if (typeof window !== "undefined") {
        clearSessionState();
        notifySessionExpired("reauth_revoked");
      }
      throw new ApiError(body.error || "signed out", 401, body);
    }
    if (_retry) throw new ApiError(body?.error || res.statusText, 401, body ?? undefined);
    const outcome = await tryRefresh();
    if (outcome === "refreshed") return request<T>(path, { ...opts, _retry: true });
    if (outcome === "unavailable") {
      // The refresh itself could not be answered (rate limited, server or
      // network down). The session is not known to be dead, so it is kept:
      // signing the user out here turned a blip into a forced re-login.
      throw new ApiError("can't reach the server right now", 503, { code: SESSION_UNAVAILABLE });
    }
    if (typeof window !== "undefined") {
      clearSessionState();
      // Navigation is not this module's job: the auth store subscribes and
      // drops the user, and the app shell's route guard then sends the
      // visitor to /login with the router (keeping the page they were on as
      // ?redirect=). Public pages simply stay where they are.
      notifySessionExpired();
    }
    throw new ApiError("session expired", 401, body ?? undefined);
  }

  if (_conditional && res.status === 304) return { modified: false } as T;

  if (!res.ok) {
    const body = await res.json().catch(() => ({ error: res.statusText }));
    // Every caller shows err.message, so the clear wording for a delete or
    // transfer that lost to concurrent changes is set here, once. Other
    // 409s (last owner, last lead) keep the server's own message.
    const message = res.status === 409 && body?.code === CONCURRENT_CHANGES
      ? CONCURRENT_CHANGES_MESSAGE
      : body.error || res.statusText;
    throw new ApiError(message, res.status, body);
  }

  // Handle 204 No Content and empty responses
  if (res.status === 204 || res.headers.get("content-length") === "0") {
    return undefined as T;
  }

  if (_conditional) return { modified: true, data: await res.json(), etag: res.headers.get("ETag") } as T;

  return res.json();
}

/**
 * Whether an error means "the server could not answer right now" rather than
 * a decision about the request: network failure, timeout, rate limiting, a
 * server error, or a refresh that could not be completed. Such errors must not
 * end the session.
 */
export function isTransientError(err: unknown): boolean {
  if (!(err instanceof ApiError)) return err instanceof TypeError;
  if ((err.data as { code?: string } | undefined)?.code === SESSION_UNAVAILABLE) return true;
  return err.status === 0 || err.status === 408 || err.status === 425 || err.status === 429 || err.status >= 500;
}

/* ── Cross-tab refresh coordination ──
   Every tab shares the one refresh cookie, and each refresh rotates it. Two
   tabs refreshing at the same moment (opening several tabs, browser session
   restore, waking a laptop) used to send the same cookie twice; the server
   treated the second as a stolen token and signed the user out everywhere.
   Refreshes are therefore serialised across tabs: whoever holds the lock
   refreshes, and a tab that waited then refreshes with the cookie the first
   one received. The Web Locks API does this natively; where it is missing a
   localStorage lease with BroadcastChannel / storage-event wake-ups stands
   in. The server also tolerates a repeat within a short grace window, so a
   coordination failure degrades to a harmless retry rather than a logout. */

const REFRESH_LOCK_NAME = "bb-auth-refresh";
const REFRESH_LEASE_KEY = "bb_refresh_lock";
const REFRESH_CHANNEL = "bb-auth-refresh";
/** Longest a refresh may hold the lock: the request is aborted after this. */
const REFRESH_TIMEOUT_MS = 15_000;
/** Longest a tab waits for another tab's refresh before going ahead anyway. */
const LOCK_WAIT_MS = REFRESH_TIMEOUT_MS + 5_000;

const tabId = typeof crypto !== "undefined" && "randomUUID" in crypto
  ? crypto.randomUUID()
  : `${Date.now()}-${Math.random().toString(36).slice(2)}`;

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

function openChannel(): BroadcastChannel | null {
  if (typeof BroadcastChannel === "undefined") return null;
  try {
    return new BroadcastChannel(REFRESH_CHANNEL);
  } catch {
    return null;
  }
}

function readLease(): { owner: string; exp: number } | null {
  try {
    const raw = localStorage.getItem(REFRESH_LEASE_KEY);
    return raw ? (JSON.parse(raw) as { owner: string; exp: number }) : null;
  } catch {
    return null;
  }
}

/** Resolves when another tab may have released the lease, or after ms. */
function waitForRelease(ms: number): Promise<void> {
  return new Promise((resolve) => {
    const channel = openChannel();
    const done = () => {
      clearTimeout(timer);
      window.removeEventListener("storage", onStorage);
      channel?.close();
      resolve();
    };
    const onStorage = (e: StorageEvent) => {
      if (e.key === REFRESH_LEASE_KEY && e.newValue === null) done();
    };
    window.addEventListener("storage", onStorage);
    if (channel) channel.onmessage = () => done();
    // Poll as a backstop: a tab that closed mid-refresh never announces.
    const timer = setTimeout(done, Math.min(ms, 250));
  });
}

async function withLeaseLock<T>(fn: () => Promise<T>): Promise<T> {
  const deadline = Date.now() + LOCK_WAIT_MS;
  let held = false;
  while (Date.now() < deadline) {
    const lease = readLease();
    if (!lease || lease.exp < Date.now() || lease.owner === tabId) {
      localStorage.setItem(REFRESH_LEASE_KEY, JSON.stringify({ owner: tabId, exp: Date.now() + LOCK_WAIT_MS }));
      // Two tabs can both see the lease free; the later write wins. Give
      // a concurrent writer a moment, then check whose value stuck.
      await sleep(30);
      if (readLease()?.owner === tabId) {
        held = true;
        break;
      }
    }
    await waitForRelease(deadline - Date.now());
  }
  try {
    return await fn();
  } finally {
    if (held && readLease()?.owner === tabId) {
      localStorage.removeItem(REFRESH_LEASE_KEY);
      const channel = openChannel();
      channel?.postMessage({ type: "released" });
      channel?.close();
    }
  }
}

/** Runs fn while holding the cross-tab refresh lock. */
async function withRefreshLock<T>(fn: () => Promise<T>): Promise<T> {
  const locks = typeof navigator !== "undefined" ? navigator.locks : undefined;
  if (!locks?.request) return withLeaseLock(fn);
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), LOCK_WAIT_MS);
  try {
    return await locks.request(REFRESH_LOCK_NAME, { signal: controller.signal }, () => {
      clearTimeout(timer);
      return fn();
    });
  } catch (err) {
    // Waited too long for a stuck holder: go ahead without the lock (the
    // server's grace window absorbs a rare overlap).
    if (err instanceof DOMException && err.name === "AbortError") return fn();
    throw err;
  } finally {
    clearTimeout(timer);
  }
}

async function refreshOnce(): Promise<RefreshOutcome> {
  // Read inside the lock: a tab that refreshed first may have migrated the
  // legacy token or ended the session meanwhile.
  //
  // Legacy sessions (pre-cookie deploys) still hold a refresh token in
  // localStorage. Hand it in once with use_cookie — the rotated token comes
  // back as an httpOnly cookie and the localStorage copy is retired.
  const legacyToken = localStorage.getItem("refresh_token");
  if (!legacyToken && localStorage.getItem(SESSION_HINT_KEY) !== "1") return "signed-out";

  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), REFRESH_TIMEOUT_MS);
  try {
    const res = await fetch(`${API_BASE}/auth/refresh`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "include",
      body: JSON.stringify(legacyToken ? { refresh_token: legacyToken, use_cookie: true } : { use_cookie: true }),
      signal: controller.signal,
    });
    if (res.status === 401 || res.status === 403 || res.status === 400) return "signed-out";
    if (!res.ok) return "unavailable";
    const data = await res.json();
    if (!data?.access_token) return "unavailable";
    _accessToken = data.access_token;
    localStorage.removeItem("refresh_token");
    setSessionHint(true);
    return "refreshed";
  } catch {
    return "unavailable";
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Exchanges the refresh cookie for a new access token. Concurrent callers in
 * this tab share one attempt, and attempts across tabs are serialised so the
 * cookie is never presented twice at once.
 */
export async function tryRefresh(): Promise<RefreshOutcome> {
  if (refreshPromise) return refreshPromise;

  refreshPromise = (async () => {
    if (typeof window === "undefined") return "signed-out" as const;
    if (!hasSession()) return "signed-out" as const;
    return withRefreshLock(refreshOnce);
  })();

  try {
    return await refreshPromise;
  } finally {
    refreshPromise = null;
  }
}

export class ApiError extends Error {
  constructor(message: string, public status: number, public data?: unknown) {
    super(message);
  }
}

export const api = {
  get: <T>(path: string, params?: Record<string, string>) =>
    request<T>(path, { params }),
  /**
   * A GET that sends etag as If-None-Match and reports a 304 as
   * { modified: false }, for polling a resource that rarely changes. The
   * browser's own cache is bypassed so the server sees every poll.
   */
  getConditional: <T>(path: string, etag?: string | null) =>
    request<Conditional<T>>(path, {
      _conditional: true,
      cache: "no-store",
      ...(etag ? { headers: { "If-None-Match": etag } } : {}),
    }),
  post: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: "POST", body: body !== undefined ? JSON.stringify(body) : undefined }),
  patch: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: "PATCH", body: body !== undefined ? JSON.stringify(body) : undefined }),
  put: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: "PUT", body: body !== undefined ? JSON.stringify(body) : undefined }),
  del: <T>(path: string, body?: unknown) =>
    request<T>(path, { method: "DELETE", body: body !== undefined ? JSON.stringify(body) : undefined }),
};

/**
 * What the app's normal session check concluded:
 * - "valid": the session works (possibly after a refresh);
 * - "signed-out": the server refused it, and the signed-out path has run;
 * - "unavailable": the server could not be reached; nothing was cleared.
 */
export type SessionCheck = "valid" | "signed-out" | "unavailable";

/**
 * Confirms the session the way any API call does: GET /auth/me, which on a
 * 401 refreshes the session and, when that is refused, clears it and tells
 * the auth store (which sends the user to sign in). Live sockets call it when
 * the server closes them with 4401, instead of reconnecting blindly.
 */
export async function confirmSession(): Promise<SessionCheck> {
  try {
    await api.get("/auth/me");
    return "valid";
  } catch (err) {
    if (isTransientError(err)) return "unavailable";
    if (err instanceof ApiError && (err.status === 401 || err.status === 403)) return "signed-out";
    return "unavailable";
  }
}

/** Fetch a short-lived one-time ticket for WebSocket authentication. */
export async function getWsTicket(): Promise<string> {
  const { ticket } = await api.post<{ ticket: string }>("/ws/ticket");
  return ticket;
}

/* ── Public "try it" demo (landing page, unauthenticated) ──
   Plain fetch, deliberately bypassing the auth interceptor: these run for
   logged-out visitors and must never trigger the 401 refresh/redirect flow.
   They return null when demo mode is disabled or unreachable so the caller
   can fall back to the simulated demo. */

export interface TryInboxInfo {
  inbox_id: string;
  address: string;
  expires_at: string;
}

export interface TryEmail {
  id: string;
  from_address: string;
  subject?: string;
  snippet: string;
  received_at: string;
}

export async function tryGetStatus(): Promise<boolean> {
  try {
    const res = await fetch(`${API_BASE}/try/status`);
    if (!res.ok) return false;
    const data = await res.json();
    return data.enabled === true;
  } catch {
    return false;
  }
}

export async function tryCreateInbox(): Promise<TryInboxInfo | null> {
  try {
    const res = await fetch(`${API_BASE}/try/inbox`, { method: "POST" });
    if (!res.ok) return null;
    return (await res.json()) as TryInboxInfo;
  } catch {
    return null;
  }
}

export async function tryGetEmails(inboxId: string): Promise<TryEmail[] | null> {
  try {
    const res = await fetch(`${API_BASE}/try/inbox/${encodeURIComponent(inboxId)}/emails`);
    if (!res.ok) return null;
    const data = await res.json();
    return (data.emails ?? []) as TryEmail[];
  } catch {
    return null;
  }
}
