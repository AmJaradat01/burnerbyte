import { ApiError, confirmSession, type SessionCheck } from "@/lib/api";

export type SocketStatus = "connecting" | "connected" | "disconnected" | "closed";

export interface ReconnectingSocketOptions {
  /** Resolves the URL to connect to (typically fetching a one-time ticket). */
  getUrl: () => Promise<string>;
  /** Called with each parsed JSON message. */
  onMessage: (data: unknown) => void;
  onStatus?: (status: SocketStatus) => void;
  /** A connection attempt closed before it ever opened. The server refuses
   *  the handshake with a plain HTTP error (404 deleted inbox, 410 expired,
   *  403 not yours), which the browser reports only as close code 1006, so
   *  the owner is told and can check the resource over the API. */
  onHandshakeFailure?: () => void;
  /** Reconnection has stopped for good. */
  onGiveUp?: (reason: string) => void;
  /** The server closed the socket with 4401: the session it was opened
   *  with has ended. Runs the app's normal session check, which refreshes
   *  the session or signs the user out; the socket reconnects only when the
   *  session turns out to be valid (after the user's own password change,
   *  say). Defaults to confirmSession. */
  onAuthRevoked?: () => Promise<SessionCheck>;
  /** Consecutive 4401 closes followed by a reconnect before giving up, in
   *  case the server keeps refusing a session the API still accepts. */
  maxAuthRetries?: number;
  baseDelayMs?: number;
  maxDelayMs?: number;
  /** Consecutive handshake failures before giving up. */
  maxHandshakeFailures?: number;
  /** Test seams. */
  createSocket?: (url: string) => WebSocket;
  random?: () => number;
}

export interface ReconnectingSocket {
  close: () => void;
}

/** Close codes the server sends when access to a live stream is withdrawn.
 *  Each mirrors the HTTP status the same request would now get. */
export const CLOSE_AUTH_REVOKED = 4401; // the session or API key has ended
export const CLOSE_FORBIDDEN = 4403; // the role no longer allows the stream
export const CLOSE_NOT_FOUND = 4404; // the inbox is gone or out of reach
export const CLOSE_GONE = 4410; // the inbox expired

/** Close codes after which reconnecting cannot help: 1008 policy violation
 *  and the 4000-4999 application range, used for "unauthorised", "not
 *  found", "gone" and the like. */
export function isTerminalCloseCode(code: number): boolean {
  return code === 1008 || (code >= 4000 && code < 5000);
}

/** A socket that stayed open this long before a 4401 counts as healthy: the
 *  next 4401 starts a fresh retry budget. */
const AUTH_RETRY_RESET_MS = 60_000;

/** Ticket/URL failures that will not fix themselves by retrying: any 4xx
 *  except 408 (timeout) and 429 (rate limited). */
function isTerminalError(err: unknown): boolean {
  return err instanceof ApiError && err.status >= 400 && err.status < 500 && err.status !== 408 && err.status !== 429;
}

/** Exponential backoff with full-range jitter in [50%, 100%] of the step,
 *  capped at maxDelayMs. */
export function backoffDelay(attempt: number, baseMs: number, maxMs: number, random: () => number = Math.random): number {
  const step = Math.min(maxMs, baseMs * 2 ** Math.max(0, attempt));
  return Math.round(step / 2 + (random() * step) / 2);
}

/**
 * A WebSocket that reconnects with capped exponential backoff and knows when
 * to stop. Every socket is local to one connection attempt and every handler
 * first checks that its socket is still the current one, so a late close or
 * message from a replaced socket can never schedule a second reconnect loop
 * or deliver into a disposed consumer.
 */
export function createReconnectingSocket(opts: ReconnectingSocketOptions): ReconnectingSocket {
  const {
    getUrl,
    onMessage,
    onStatus,
    onHandshakeFailure,
    onGiveUp,
    onAuthRevoked = confirmSession,
    maxAuthRetries = 2,
    baseDelayMs = 1000,
    maxDelayMs = 30_000,
    maxHandshakeFailures = 5,
    createSocket = (url) => new WebSocket(url),
    random = Math.random,
  } = opts;

  let disposed = false;
  let current: WebSocket | null = null;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let attempt = 0;
  let handshakeFailures = 0;
  let authRetries = 0;
  let waitingForOnline = false;

  const setStatus = (s: SocketStatus) => {
    if (!disposed) onStatus?.(s);
  };

  const giveUp = (reason: string) => {
    if (disposed) return;
    disposed = true;
    if (timer) clearTimeout(timer);
    timer = null;
    removeOnlineListener();
    onStatus?.("closed");
    onGiveUp?.(reason);
  };

  const onOnline = () => {
    if (!waitingForOnline || disposed) return;
    waitingForOnline = false;
    attempt = 0;
    void connect();
  };
  const removeOnlineListener = () => {
    if (typeof window !== "undefined") window.removeEventListener("online", onOnline);
  };
  if (typeof window !== "undefined") window.addEventListener("online", onOnline);

  const scheduleReconnect = () => {
    if (disposed) return;
    setStatus("disconnected");
    // Offline: retrying is pointless; resume as soon as the network returns.
    if (typeof navigator !== "undefined" && navigator.onLine === false) {
      waitingForOnline = true;
      return;
    }
    const delay = backoffDelay(attempt, baseDelayMs, maxDelayMs, random);
    attempt++;
    timer = setTimeout(() => {
      timer = null;
      void connect();
    }, delay);
  };

  /** 4401: the session behind the socket ended. Never a blind reconnect:
   *  the app's session check decides, and the socket follows it. */
  async function handleAuthRevoked(reason: string, openFor: number) {
    if (openFor >= AUTH_RETRY_RESET_MS) authRetries = 0;
    if (authRetries >= maxAuthRetries) {
      giveUp(reason || "session revoked");
      return;
    }
    authRetries++;
    setStatus("disconnected");
    let outcome: SessionCheck;
    try {
      outcome = await onAuthRevoked();
    } catch {
      outcome = "unavailable";
    }
    if (disposed) return;
    if (outcome === "valid") {
      attempt = 0;
      void connect();
    } else if (outcome === "unavailable") {
      scheduleReconnect();
    } else {
      giveUp(reason || "signed out");
    }
  }

  async function connect() {
    if (disposed) return;
    setStatus("connecting");
    let url: string;
    try {
      url = await getUrl();
    } catch (err) {
      if (disposed) return;
      if (isTerminalError(err)) {
        giveUp(err instanceof Error ? err.message : "refused");
        return;
      }
      scheduleReconnect();
      return;
    }
    if (disposed) return;

    let opened = false;
    let openedAt = 0;
    const ws = createSocket(url);
    current = ws;

    ws.onopen = () => {
      if (current !== ws || disposed) return;
      opened = true;
      openedAt = Date.now();
      attempt = 0;
      handshakeFailures = 0;
      setStatus("connected");
    };
    ws.onmessage = (e: MessageEvent) => {
      if (current !== ws || disposed) return;
      let data: unknown;
      try {
        data = JSON.parse(typeof e.data === "string" ? e.data : String(e.data));
      } catch (err) {
        console.warn("ignoring malformed socket message", err);
        return;
      }
      onMessage(data);
    };
    ws.onerror = () => {
      // The close event that always follows decides what happens next.
    };
    ws.onclose = (e: CloseEvent) => {
      if (current !== ws) return; // a replaced socket: not ours to act on
      current = null;
      if (disposed) return;
      if (e.code === CLOSE_AUTH_REVOKED) {
        void handleAuthRevoked(e.reason, opened ? Date.now() - openedAt : 0);
        return;
      }
      if (isTerminalCloseCode(e.code)) {
        giveUp(e.reason || `closed with code ${e.code}`);
        return;
      }
      if (!opened) {
        handshakeFailures++;
        onHandshakeFailure?.();
        if (disposed) return; // the callback may have torn us down
        if (handshakeFailures >= maxHandshakeFailures) {
          giveUp("connection refused repeatedly");
          return;
        }
      }
      scheduleReconnect();
    };
  }

  void connect();

  return {
    close() {
      if (disposed) return;
      disposed = true;
      if (timer) clearTimeout(timer);
      timer = null;
      removeOnlineListener();
      const ws = current;
      current = null;
      if (ws && (ws.readyState === 0 || ws.readyState === 1)) ws.close(1000, "client closed");
    },
  };
}
