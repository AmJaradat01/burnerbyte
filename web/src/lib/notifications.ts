/** The part of a saved notification that says where it leads. */
export interface NotificationTarget {
  inbox_id?: string | null;
}

/**
 * The page a notification opens: the inbox it is about, as the "Open" action
 * on a live toast does. null when the notification names no inbox.
 */
export function notificationHref(n: NotificationTarget): string | null {
  if (!n.inbox_id) return null;
  return `/inboxes/${encodeURIComponent(n.inbox_id)}`;
}
