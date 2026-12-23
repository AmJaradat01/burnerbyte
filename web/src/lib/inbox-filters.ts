/**
 * Search, filter and sort state of the inbox list (/inboxes), kept in the
 * page URL. The API filters and pages the list (GET /inboxes).
 */

export type InboxStatus = "active" | "expiring" | "expired" | "all";
export type InboxSort =
  | "created_desc" | "created_asc"
  | "expires_asc" | "expires_desc"
  | "last_email_desc" | "last_email_asc";

export interface InboxFilters {
  /** Matched against the address (the local part and the domain). */
  q: string;
  status: InboxStatus;
  domain: string;
  team: string;
  unread: boolean;
  sort: InboxSort;
  page: number;
}

export const DEFAULT_INBOX_FILTERS: InboxFilters = {
  q: "", status: "active", domain: "", team: "", unread: false, sort: "created_desc", page: 1,
};

export const INBOX_STATUS_OPTIONS: { value: InboxStatus; label: string }[] = [
  { value: "active", label: "Active" },
  { value: "expiring", label: "Expiring soon" },
  { value: "expired", label: "Expired" },
  { value: "all", label: "All" },
];

export const INBOX_SORT_OPTIONS: { value: InboxSort; label: string }[] = [
  { value: "created_desc", label: "Newest first" },
  { value: "created_asc", label: "Oldest first" },
  { value: "expires_asc", label: "Expires soonest" },
  { value: "expires_desc", label: "Expires latest" },
  { value: "last_email_desc", label: "Latest mail" },
  { value: "last_email_asc", label: "Least recent mail" },
];

/** Must match the server's "expiring" status (internal/domain InboxExpiringSoon). */
export const EXPIRING_SOON_MS = 10 * 60_000;

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function parseInboxFilters(params: URLSearchParams): InboxFilters {
  const status = params.get("status") as InboxStatus | null;
  const sort = params.get("sort") as InboxSort | null;
  const page = Number(params.get("page"));
  const id = (v: string | null) => (v && UUID.test(v) ? v.toLowerCase() : "");
  return {
    q: (params.get("q") ?? "").slice(0, 200),
    status: status && INBOX_STATUS_OPTIONS.some((o) => o.value === status) ? status : "active",
    domain: id(params.get("domain")),
    team: id(params.get("team")),
    unread: params.get("unread") === "1",
    sort: sort && INBOX_SORT_OPTIONS.some((o) => o.value === sort) ? sort : "created_desc",
    page: Number.isInteger(page) && page > 0 ? page : 1,
  };
}

export function serializeInboxFilters(f: InboxFilters): URLSearchParams {
  const out = new URLSearchParams();
  if (f.q) out.set("q", f.q);
  if (f.status !== "active") out.set("status", f.status);
  if (f.domain) out.set("domain", f.domain);
  if (f.team) out.set("team", f.team);
  if (f.unread) out.set("unread", "1");
  if (f.sort !== "created_desc") out.set("sort", f.sort);
  if (f.page > 1) out.set("page", String(f.page));
  return out;
}

/** Query parameters for GET /inboxes. */
export function inboxFilterParams(f: InboxFilters, perPage: number): Record<string, string> {
  const params: Record<string, string> = {
    page: String(f.page), per_page: String(perPage), status: f.status, sort: f.sort,
  };
  const q = f.q.trim();
  if (q) params.search = q;
  if (f.domain) params.domain_id = f.domain;
  if (f.team) params.team_id = f.team;
  if (f.unread) params.has_unread = "true";
  return params;
}

/** Whether anything narrows the list beyond the default "active" view. */
export function hasActiveInboxFilters(f: InboxFilters): boolean {
  return f.q.trim() !== "" || f.status !== "active" || f.domain !== "" || f.team !== "" || f.unread;
}

/** How an inbox's expiry reads in the list. */
export function inboxStatusOf(inbox: { is_active: boolean; expires_at: string }, now = Date.now()): "active" | "expiring" | "expired" {
  const left = new Date(inbox.expires_at).getTime() - now;
  if (!inbox.is_active || left <= 0) return "expired";
  return left <= EXPIRING_SOON_MS ? "expiring" : "active";
}
