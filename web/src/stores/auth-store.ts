import { create } from "zustand";
import { api, ApiError, setAccessToken, getAccessToken, setSessionHint, hasSession, onSessionExpired, isTransientError, API_BASE } from "@/lib/api";
import { clearClientCaches } from "@/lib/client-cache";
import { safeRedirect } from "@/lib/safe-redirect";
import type { User, TokenPair, Session } from "@/types";

export interface SessionConflictState {
  pendingToken: string;
  sessions: Session[];
  limit: number;
}

interface SessionConflictResponse {
  pending_token: string;
  sessions: Session[];
  limit: number;
}

/** Outcome of a registration. When the server requires email verification it
 *  creates the account but issues no session: the user must confirm their
 *  address first, then sign in. */
export interface RegisterResult {
  verificationRequired: boolean;
  message?: string;
}

interface RegisterResponse {
  /** null while the address awaits verification — including when it was
   *  already registered, which the server deliberately does not reveal. */
  user: User | null;
  tokens: TokenPair | null;
  verification_required?: boolean;
  message?: string;
}

interface AuthState {
  user: User | null;
  loading: boolean;
  /** The server could not be reached to confirm the session (network, 429,
   *  5xx). The session is kept and fetchMe retries with backoff; the shell
   *  shows a notice instead of sending the user to /login. */
  reconnecting: boolean;
  sessionConflict: SessionConflictState | null;
  /** Why the user was signed out, when the server did it for a reason worth
   *  telling them (shown on the sign-in page until the next sign-in). */
  signedOutNotice: string | null;
  login: (email: string, password: string) => Promise<void>;
  register: (email: string, password: string, displayName: string, inviteToken?: string) => Promise<RegisterResult>;
  /** Signs out and reloads at /login, or at `redirectTo` (an in-app path,
   *  validated with safeRedirect). */
  logout: (opts?: { redirectTo?: string }) => Promise<void>;
  fetchMe: () => Promise<void>;
  clearSessionConflict: () => void;
  clearSignedOutNotice: () => void;
}

/** Shown on the sign-in page after the server signed this session out for
 *  repeated wrong passwords on a password change or deletion. */
export const REAUTH_REVOKED_NOTICE =
  "You were signed out because the password was entered incorrectly too many times while confirming a change to your account. Sign in again to continue.";

export const useAuthStore = create<AuthState>((set) => ({
  user: null,
  loading: true,
  reconnecting: false,
  sessionConflict: null,
  signedOutNotice: null,

  login: async (email, password) => {
    try {
      // use_cookie: the refresh token arrives as an httpOnly cookie and never
      // touches script-readable storage.
      const res = await api.post<{ user: User; tokens: TokenPair }>("/auth/login", { email, password, use_cookie: true });
      setAccessToken(res.tokens.access_token);
      setSessionHint(true);
      set({ user: res.user, loading: false, reconnecting: false, signedOutNotice: null });
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        const conflict = err.data as SessionConflictResponse;
        set({
          sessionConflict: {
            pendingToken: conflict.pending_token,
            sessions: conflict.sessions,
            limit: conflict.limit,
          },
        });
        return;
      }
      throw err;
    }
  },

  register: async (email, password, display_name, inviteToken) => {
    const res = await api.post<RegisterResponse>("/auth/register", { email, password, display_name, invite_token: inviteToken, use_cookie: true });
    if (res.verification_required || !res.tokens?.access_token || !res.user) {
      // No session yet: leave the signed-out state untouched.
      return {
        verificationRequired: true,
        message: res.message ?? "Account created. Check your inbox and verify your email address before signing in.",
      };
    }
    setAccessToken(res.tokens.access_token);
    setSessionHint(true);
    set({ user: res.user, loading: false, reconnecting: false });
    return { verificationRequired: false };
  },

  logout: async (opts) => {
    // POST /auth/logout revokes this device's session chain via the httpOnly
    // cookie and expires it server-side (scripts can't clear the cookie). It
    // needs no access token, so sign-out works even with a long-dead session.
    // Legacy pre-cookie sessions hand in their stored token for revocation.
    const legacyToken = typeof window !== "undefined" ? localStorage.getItem("refresh_token") : null;
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 3000);
    try {
      await fetch(`${API_BASE}/auth/logout`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify(legacyToken ? { refresh_token: legacyToken } : {}),
        signal: controller.signal,
      });
    } catch {
      // proceed with logout even if revocation fails
    } finally {
      clearTimeout(timeout);
    }
    setAccessToken(null);
    localStorage.removeItem("refresh_token");
    setSessionHint(false);
    // Nothing cached while this user was signed in may survive for the next
    // person on a shared browser.
    await clearClientCaches();
    cancelReconnect();
    set({ user: null, reconnecting: false });
    // A full page load is intentional here, not an oversight: it is the only
    // way to discard every piece of in-memory state at once (React Query
    // cache, Zustand stores, open WebSockets) without each one needing its
    // own reset path. replace() rather than assign() so Back cannot return to
    // an authenticated page. The destination is built as an absolute URL on
    // this origin.
    const target = opts?.redirectTo ? safeRedirect(opts.redirectTo) : "/login";
    window.location.replace(new URL(target, window.location.origin).href);
  },

  fetchMe: async () => {
    cancelReconnect();
    // Without an access token in memory, only bootstrap when a session
    // plausibly exists (cookie hint or a legacy refresh token).
    if (!getAccessToken() && !hasSession()) {
      set({ loading: false, reconnecting: false });
      return;
    }
    try {
      const user = await api.get<User>("/auth/me");
      reconnectAttempt = 0;
      set({ user, loading: false, reconnecting: false });
    } catch (err) {
      // Only the server refusing the session (after the refresh in the API
      // client has had its chance) ends it. A 429, a 5xx or a dropped
      // connection says nothing about the session: keep the user and try
      // again, instead of bouncing a signed-in user to /login.
      if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
        reconnectAttempt = 0;
        setAccessToken(null);
        localStorage.removeItem("refresh_token");
        setSessionHint(false);
        set({ user: null, loading: false, reconnecting: false });
        return;
      }
      if (!isTransientError(err)) console.error("fetching the signed-in user failed", err);
      set({ loading: false, reconnecting: true });
      scheduleReconnect(() => useAuthStore.getState().fetchMe());
    }
  },

  clearSessionConflict: () => {
    set({ sessionConflict: null });
  },

  clearSignedOutNotice: () => {
    set({ signedOutNotice: null });
  },
}));

/* Reconnect backoff for fetchMe: 1s, 2s, 4s … capped at 30s, with jitter so
   many tabs (or many users after an outage) do not retry in lockstep. Coming
   back online retries at once. */
const RECONNECT_BASE_MS = 1_000;
const RECONNECT_MAX_MS = 30_000;
let reconnectAttempt = 0;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let onlineListener: (() => void) | null = null;

/** Delay before reconnect attempt n (0-based), without jitter. */
export function reconnectDelay(attempt: number): number {
  return Math.min(RECONNECT_MAX_MS, RECONNECT_BASE_MS * 2 ** Math.min(attempt, 10));
}

function cancelReconnect() {
  if (reconnectTimer) clearTimeout(reconnectTimer);
  reconnectTimer = null;
  if (onlineListener && typeof window !== "undefined") window.removeEventListener("online", onlineListener);
  onlineListener = null;
}

function scheduleReconnect(retry: () => void) {
  cancelReconnect();
  if (typeof window === "undefined") return;
  const base = reconnectDelay(reconnectAttempt++);
  const delay = base * (0.8 + Math.random() * 0.4);
  const fire = () => {
    cancelReconnect();
    retry();
  };
  reconnectTimer = setTimeout(fire, delay);
  onlineListener = fire;
  window.addEventListener("online", fire);
}

/** Asks the server to send a fresh verification link. The answer is the same
 *  whether or not the address has an account, so it reveals nothing. */
export async function resendVerification(email: string): Promise<string> {
  const res = await api.post<{ message?: string }>("/auth/resend-verification", { email });
  return res?.message ?? "If that address has an account waiting for verification, a new link is on its way.";
}

// When a request finds the session dead and the refresh cookie cannot revive
// it, drop the user. The app shell's route guard notices and sends the
// visitor to /login (with ?redirect= back to where they were) via the router.
if (typeof window !== "undefined") {
  onSessionExpired((reason) => {
    cancelReconnect();
    if (reason === "reauth_revoked") {
      // The server ended this session for repeated wrong passwords. Drop
      // the user even mid-request, and leave a notice for the sign-in page
      // the route guard sends them to.
      useAuthStore.setState({ user: null, loading: false, reconnecting: false, signedOutNotice: REAUTH_REVOKED_NOTICE });
      void clearClientCaches();
      return;
    }
    if (useAuthStore.getState().user || useAuthStore.getState().reconnecting) {
      useAuthStore.setState({ user: null, loading: false, reconnecting: false });
    }
  });
}
