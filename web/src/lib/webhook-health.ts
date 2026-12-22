import type { CreateWebhookInput, RotateWebhookSecretInput, UpdateWebhookInput, Webhook } from "@/types";

export type WebhookHealthState = "auto-disabled" | "disabled" | "secret-unavailable" | "failing" | "healthy" | "idle";

export interface WebhookHealth {
  state: WebhookHealthState;
  /** Failed deliveries since the last success. */
  streak: number;
  /** Consecutive failures that auto-disable the webhook; 0 means never. */
  threshold: number;
  /** Failed deliveries left before auto-disable (null when it never happens). */
  remaining: number | null;
  /** The webhook is close to being disabled automatically. */
  nearDisable: boolean;
}

/**
 * Health comes from consecutive_failures, the counter that auto-disables a
 * webhook. failure_count is a lifetime total and says nothing about whether
 * the endpoint works now.
 */
export function webhookHealth(w: Webhook): WebhookHealth {
  const streak = Math.max(0, w.consecutive_failures ?? 0);
  const threshold = Math.max(0, w.disable_after ?? 0);
  const remaining = threshold > 0 ? Math.max(0, threshold - streak) : null;
  // Warn in the last quarter of the budget (at least the last 3 failures).
  const nearDisable = remaining !== null && streak > 0 && remaining <= Math.max(3, Math.ceil(threshold / 4));
  let state: WebhookHealthState;
  // An unreadable secret comes first, on or off: turning the webhook on is
  // refused until the secret is rotated, and the reason a 000059 rollback
  // left on it ("upgrade again") no longer applies once upgraded.
  if (w.secret_unavailable) state = "secret-unavailable";
  else if (!w.active) state = w.disabled_reason ? "auto-disabled" : "disabled";
  else if (streak > 0) state = "failing";
  else if (w.last_status && w.last_status >= 200 && w.last_status < 300) state = "healthy";
  else state = "idle";
  return { state, streak, threshold, remaining, nearDisable };
}

/**
 * Whether the webhook may be turned on from here. The API answers 409 for a
 * webhook whose signing secret it cannot read (secret_unavailable); the
 * secret must be rotated first.
 */
export function canEnableWebhook(w: Pick<Webhook, "active" | "secret_unavailable">): boolean {
  return w.active || !w.secret_unavailable;
}

/** Explanation shown for a webhook whose signing secret cannot be read. */
export function secretUnavailableMessage(w: Pick<Webhook, "active">): { title: string; detail: string } {
  return {
    title: "The signing secret cannot be read on this server.",
    detail:
      (w.active
        ? "Deliveries are skipped. "
        : "Deliveries are skipped, and the webhook cannot be turned on until this is fixed. ") +
      "Rotate the secret and give the new one to your receiver, or configure the server's ENCRYPTION_KEY it was encrypted with.",
  };
}

/** "3 of 20 consecutive failures", or "3 consecutive failures" without a limit. */
export function failureStreakLabel(h: WebhookHealth): string {
  if (h.threshold > 0) return `${h.streak} of ${h.threshold} consecutive failures`;
  return `${h.streak} consecutive ${h.streak === 1 ? "failure" : "failures"}`;
}

/** Warning shown before auto-disable, or null when none is due. */
export function disableWarning(h: WebhookHealth): string | null {
  if (h.state !== "failing" || !h.nearDisable || h.remaining === null) return null;
  if (h.remaining === 0) return "The next failed delivery disables this webhook.";
  return `${h.remaining} more failed ${h.remaining === 1 ? "delivery disables" : "deliveries disable"} this webhook automatically.`;
}

/** The rotation overlap window is still open at `now`. */
export function rotationOverlapActive(w: Webhook, now: Date = new Date()): boolean {
  return !!w.previous_secret_expires_at && new Date(w.previous_secret_expires_at).getTime() > now.getTime();
}

/** Overlap choices offered when rotating, in hours (0 = none). */
export const ROTATION_OVERLAP_HOURS = [0, 1, 24, 72, 168] as const;

/** Request body for rotate-secret. */
export function rotateSecretBody(overlapHours: number): RotateWebhookSecretInput {
  if (!Number.isFinite(overlapHours) || overlapHours <= 0) return {};
  return { overlap: `${Math.min(168, Math.round(overlapHours))}h` };
}

/** Request body for creating a webhook. */
export function createWebhookBody(url: string, events: string[]): CreateWebhookInput {
  return { url: url.trim(), events: [...events] };
}

/** Request body for editing a webhook: only fields that changed. */
export function updateWebhookBody(w: Pick<Webhook, "url" | "events">, url: string, events: string[]): UpdateWebhookInput {
  const body: UpdateWebhookInput = {};
  const trimmed = url.trim();
  if (trimmed !== w.url) body.url = trimmed;
  const sameEvents = events.length === (w.events ?? []).length && events.every((e) => (w.events ?? []).includes(e));
  if (!sameEvents) body.events = [...events];
  return body;
}
