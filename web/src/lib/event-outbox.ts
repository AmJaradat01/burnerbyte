/**
 * The event outbox as system administrators see it (GET /admin/outbox,
 * /admin/outbox/dead): smtpd performs each stored email's webhook, audit
 * entry and live update at least once, and dead-letters an event whose
 * effects keep failing past workers.outbox_max_age.
 */

/** GET /admin/outbox and /admin/health's event_outbox. */
export interface OutboxCounts {
  pending: number;
  overdue: number;
  dead: number;
}

/** An entry of GET /admin/outbox/dead. */
export interface OutboxDeadEvent {
  id: string;
  event: string;
  aggregate_id: string;
  org_id?: string;
  org_name?: string;
  pending: string[];
  status: "pending" | "done" | "dead";
  attempts: number;
  next_attempt_at: string;
  last_error?: string;
  created_at: string;
  completed_at?: string;
}

const EFFECT_LABELS: Record<string, string> = {
  webhook: "Webhook",
  audit: "Audit entry",
  realtime: "Live update",
};

/** Human names of an event's effects that are still to be performed. */
export function effectLabels(pending: string[]): string[] {
  return pending.map((e) => EFFECT_LABELS[e] ?? e);
}

const EVENT_LABELS: Record<string, string> = {
  "email.received": "Email received",
};

export function eventLabel(event: string): string {
  return EVENT_LABELS[event] ?? event;
}

export type OutboxState = "healthy" | "behind" | "dead";

/** The headline state: dead-lettered events need an administrator; overdue
 *  ones mean the smtpd outbox worker is behind or not running. Pending
 *  events alone are normal: they are being delivered. */
export function outboxState(c: OutboxCounts): OutboxState {
  if (c.dead > 0) return "dead";
  if (c.overdue > 0) return "behind";
  return "healthy";
}

export function outboxSummary(c: OutboxCounts): string {
  switch (outboxState(c)) {
    case "dead":
      return c.dead === 1
        ? "1 event could not be delivered and needs your attention"
        : `${c.dead.toLocaleString()} events could not be delivered and need your attention`;
    case "behind":
      return `${c.overdue.toLocaleString()} overdue: is smtpd running?`;
    default:
      return "Every event is delivered";
  }
}
