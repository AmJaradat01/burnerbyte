import { Clock, Inbox, Mail, type LucideIcon } from "lucide-react";

/** The events a webhook can subscribe to, with an example payload each. */
export const EVENT_INFO: { key: string; label: string; description: string; icon: LucideIcon; example: string }[] = [
  {
    key: "email.received",
    label: "Email Received",
    description: "Fires when a new email arrives at any inbox in this team.",
    icon: Mail,
    example: '{ "email_id": "...", "inbox_id": "...", "from": "sender@example.com", "subject": "..." }',
  },
  {
    key: "inbox.created",
    label: "Inbox Created",
    description: "Fires when a new temporary inbox is created by a team member.",
    icon: Inbox,
    example: '{ "inbox_id": "...", "address": "abc@domain.com", "domain_assignment_id": "..." }',
  },
  {
    key: "inbox.expired",
    label: "Inbox Expired",
    description: "Fires when an inbox reaches its TTL and expires.",
    icon: Clock,
    example: '{ "inbox_id": "...", "address": "abc@domain.com", "expired_at": "..." }',
  },
];

/** Webhook endpoints must use https: signatures only protect a TLS channel. */
export function isValidWebhookUrl(url: string): boolean {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    return parsed.protocol === "https:";
  } catch {
    return false;
  }
}

/** Adds or removes one event of a selection, keeping the order of the rest. */
export function toggleEvent(events: string[], event: string): string[] {
  return events.includes(event) ? events.filter((e) => e !== event) : [...events, event];
}
