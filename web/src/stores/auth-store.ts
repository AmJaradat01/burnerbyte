import { create } from "zustand";
import { api, ApiError, setAccessToken, getAccessToken, setSessionHint, hasSession, onSessionExpired, API_BASE } from "@/lib/api";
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
  user: User;
  tokens: TokenPair | null;
  verification_required?: boolean;
  message?: string;
}

interface AuthState {
  user: User | null;
  loading: boolean;
  sessionConflict: SessionConflictState | null;
  login: (email: string, password: string) => Promise<void>;
  register: (email: string, password: string, displayName: string, inviteToken?: string) => Promise<RegisterResult>;
  /** Signs out and reloads at /login, or at `redirectTo` (an in-app path,
   *  validated with safeRedirect). */
  logout: (opts?: { redirectTo?: string }) => Promise<void>;
  fetchMe: () => Promise<void>;
  clearSessionConflict: () => void;
}

export const useAuthStore = create<AuthState>((set) => ({
  user: null,
  loading: true,
  sessionConflict: null,

  login: async (email, password) => {
    try {
      // use_cookie: the refresh token arrives as an httpOnly cookie and never
      // touches script-readable storage.
      const res = await api.post<{ user: User; tokens: TokenPair }>("/auth/login", { email, password, use_cookie: true });
      setAccessToken(res.tokens.access_token);
      setSessionHint(true);
      set({ user: res.user, loading: false });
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
    if (res.verification_required || !res.tokens?.access_token) {
      // No session yet: leave the signed-out state untouched.
      return {
        verificationRequired: true,
        message: res.message ?? "Account created. Check your inbox and verify your email address before signing in.",
      };
    }
    setAccessToken(res.tokens.access_token);
    setSessionHint(true);
    set({ user: res.user, loading: false });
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
    set({ user: null });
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
    try {
      // Without an access token in memory, only bootstrap when a session
      // plausibly exists (cookie hint or a legacy refresh token).
      if (!getAccessToken() && !hasSession()) { set({ loading: false }); return; }
      const user = await api.get<User>("/auth/me");
      set({ user, loading: false });
    } catch (err) {
      if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
        setAccessToken(null);
        localStorage.removeItem("refresh_token");
        setSessionHint(false);
      }
      set({ user: null, loading: false });
    }
  },

  clearSessionConflict: () => {
    set({ sessionConflict: null });
  },
}));

// When a request finds the session dead and the refresh cookie cannot revive
// it, drop the user. The app shell's route guard notices and sends the
// visitor to /login (with ?redirect= back to where they were) via the router.
if (typeof window !== "undefined") {
  onSessionExpired(() => {
    if (useAuthStore.getState().user) useAuthStore.setState({ user: null, loading: false });
  });
}
