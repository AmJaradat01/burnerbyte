/**
 * Live events can arrive more than once: smtpd publishes a stored email's
 * realtime event at least once (its event outbox repeats a publish that a
 * crash or a Redis outage may have cut short), so the same email.received
 * can reach a socket twice. A seen-set drops the repeats before they show a
 * second toast or browser notification. Refreshing data on a repeat is
 * harmless and still happens.
 */

/** The identity of a live event, or null when it has none to compare. */
export function liveEventKey(msg: { type?: string; data?: object }): string | null {
  if (msg.type !== "email.received") return null;
  const data = (msg.data ?? {}) as { id?: unknown; email_id?: unknown };
  const id = data.id ?? data.email_id;
  return typeof id === "string" && id !== "" ? `${msg.type}:${id}` : null;
}

export interface SeenEvents {
  /** Reports whether the event is new, and remembers it. Events without a
   *  key are always new. */
  firstTime(key: string | null): boolean;
}

/** Remembers the last `limit` event keys (oldest forgotten first). */
export function createSeenEvents(limit = 500): SeenEvents {
  const seen = new Set<string>();
  return {
    firstTime(key) {
      if (key === null) return true;
      if (seen.has(key)) return false;
      seen.add(key);
      if (seen.size > limit) {
        const oldest = seen.values().next().value;
        if (oldest !== undefined) seen.delete(oldest);
      }
      return true;
    },
  };
}
