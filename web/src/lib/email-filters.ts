/**
 * Search and filter state of an inbox's email list, kept in the page URL so a
 * filtered view survives a reload and can be shared. The API does the
 * filtering (GET /inboxes/{id}/emails); this module only translates between
 * the URL, the request and the realtime events.
 */

export type ReadFilter = "all" | "unread" | "read";
export type EmailSort = "newest" | "oldest";

export interface EmailFilters {
  /** Free text matched against sender, subject and body. */
  q: string;
  read: ReadFilter;
  /** Only emails with attachments. */
  attachments: boolean;
  /** Received on or after this day (YYYY-MM-DD, the reader's local time). */
  from: string;
  /** Received on or before this day (YYYY-MM-DD, inclusive). */
  to: string;
  sort: EmailSort;
  page: number;
}

/** The API refuses longer queries; the search box stops at the same length. */
export const MAX_QUERY_LENGTH = 200;

export const DEFAULT_EMAIL_FILTERS: EmailFilters = {
  q: "", read: "all", attachments: false, from: "", to: "", sort: "newest", page: 1,
};

const DAY = /^\d{4}-\d{2}-\d{2}$/;

function validDay(v: string | null): string {
  if (!v || !DAY.test(v)) return "";
  const [y, m, d] = v.split("-").map(Number);
  const date = new Date(y, m - 1, d);
  return date.getFullYear() === y && date.getMonth() === m - 1 && date.getDate() === d ? v : "";
}

function positiveInt(v: string | null): number {
  const n = Number(v);
  return Number.isInteger(n) && n > 0 ? n : 1;
}

/** Read the filters from a URL query; unknown or malformed values fall back to the defaults. */
export function parseEmailFilters(params: URLSearchParams): EmailFilters {
  const read = params.get("read");
  const sort = params.get("sort");
  return {
    q: (params.get("q") ?? "").slice(0, MAX_QUERY_LENGTH),
    read: read === "unread" || read === "read" ? read : "all",
    attachments: params.get("attachments") === "1",
    from: validDay(params.get("from")),
    to: validDay(params.get("to")),
    sort: sort === "oldest" ? "oldest" : "newest",
    page: positiveInt(params.get("page")),
  };
}

/**
 * Write the filters into a URL query, leaving out defaults so an unfiltered
 * view has a clean URL. Parameters that are not filters (an open email, for
 * example) are kept.
 */
export function serializeEmailFilters(f: EmailFilters, base?: URLSearchParams): URLSearchParams {
  const out = new URLSearchParams(base);
  const set = (key: string, value: string, isDefault: boolean) => {
    if (isDefault) out.delete(key);
    else out.set(key, value);
  };
  set("q", f.q, f.q === "");
  set("read", f.read, f.read === "all");
  set("attachments", "1", !f.attachments);
  set("from", f.from, f.from === "");
  set("to", f.to, f.to === "");
  set("sort", f.sort, f.sort === "newest");
  set("page", String(f.page), f.page <= 1);
  return out;
}

/** Start of a local calendar day as an instant. */
function startOfLocalDay(day: string): Date {
  const [y, m, d] = day.split("-").map(Number);
  return new Date(y, m - 1, d);
}

/** Query parameters for GET /inboxes/{id}/emails. */
export function emailFilterParams(f: EmailFilters, perPage: number): Record<string, string> {
  const params: Record<string, string> = { page: String(f.page), per_page: String(perPage) };
  const q = f.q.trim();
  if (q) params.q = q;
  if (f.read !== "all") params.read = f.read === "read" ? "true" : "false";
  if (f.attachments) params.has_attachments = "true";
  if (f.from) params.received_from = startOfLocalDay(f.from).toISOString();
  if (f.to) {
    const end = startOfLocalDay(f.to);
    end.setDate(end.getDate() + 1);
    params.received_before = end.toISOString();
  }
  if (f.sort !== "newest") params.sort = f.sort;
  return params;
}

/** Whether anything narrows the list (the sort and page do not). */
export function hasActiveFilters(f: EmailFilters): boolean {
  return f.q.trim() !== "" || f.read !== "all" || f.attachments || f.from !== "" || f.to !== "";
}

/** Number of active filters, for a badge on the filter control. */
export function activeFilterCount(f: EmailFilters): number {
  return (f.q.trim() ? 1 : 0) + (f.read !== "all" ? 1 : 0) + (f.attachments ? 1 : 0) + (f.from || f.to ? 1 : 0);
}

/** A "from" day after the "to" day matches nothing; the API refuses it. */
export function dateRangeError(f: Pick<EmailFilters, "from" | "to">): string | null {
  if (f.from && f.to && f.from > f.to) return "The start date is after the end date.";
  return null;
}

/** The fields of an email.received socket event this module reads. */
export interface ReceivedEmail {
  from_address?: string;
  from_name?: string;
  subject?: string;
  preview?: string;
  has_attachments?: boolean;
  is_read?: boolean;
  received_at?: string;
}

/**
 * Whether a newly received email belongs in the filtered list.
 *
 * "match" and "no-match" are certain. "unknown" means only the server can
 * tell: the search text was not in the sender, subject or the start of the
 * body the event carries, but could still be further into the body.
 */
export function matchReceivedEmail(email: ReceivedEmail, f: EmailFilters): "match" | "no-match" | "unknown" {
  if (f.read === "read" && !email.is_read) return "no-match";
  if (f.read === "unread" && email.is_read) return "no-match";
  if (f.attachments && !email.has_attachments) return "no-match";
  if (f.from || f.to) {
    const at = email.received_at ? new Date(email.received_at) : new Date();
    if (f.from && at < startOfLocalDay(f.from)) return "no-match";
    if (f.to) {
      const end = startOfLocalDay(f.to);
      end.setDate(end.getDate() + 1);
      if (at >= end) return "no-match";
    }
  }
  const q = f.q.trim().toLocaleLowerCase();
  if (!q) return "match";
  const fields = [email.from_address, email.from_name, email.subject, email.preview];
  if (fields.some((v) => v && v.toLocaleLowerCase().includes(q))) return "match";
  return "unknown";
}

export interface HighlightPart {
  text: string;
  match: boolean;
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

/**
 * Split text into the parts that match the search and those that do not,
 * case-insensitively and with the search taken literally, so the matches can
 * be marked up without injecting markup.
 */
export function highlightParts(text: string, query: string): HighlightPart[] {
  const q = query.trim();
  if (!text) return [];
  if (!q) return [{ text, match: false }];
  const re = new RegExp(escapeRegExp(q), "giu");
  const parts: HighlightPart[] = [];
  let last = 0;
  for (const m of text.matchAll(re)) {
    const start = m.index ?? 0;
    if (start > last) parts.push({ text: text.slice(last, start), match: false });
    parts.push({ text: m[0], match: true });
    last = start + m[0].length;
  }
  if (last < text.length) parts.push({ text: text.slice(last), match: false });
  return parts;
}
