import { describe, it, expect } from "vitest";
import {
  DEFAULT_INBOX_FILTERS, EXPIRING_SOON_MS, INBOX_SORT_OPTIONS, INBOX_STATUS_OPTIONS, hasActiveInboxFilters, inboxFilterParams, inboxStatusOf,
  parseInboxFilters, serializeInboxFilters, type InboxFilters,
} from "./inbox-filters";
import { loadOpenAPI, queryParameters } from "@/test/openapi-schema";

const DOMAIN = "6f1c2a8e-4b1d-4c2e-9f3a-1b2c3d4e5f60";
const TEAM = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d";

describe("inbox filter URL state", () => {
  it("round-trips", () => {
    const f: InboxFilters = { q: "otp", status: "expiring", domain: DOMAIN, team: TEAM, unread: true, sort: "last_email_desc", page: 2 };
    expect(parseInboxFilters(new URLSearchParams(serializeInboxFilters(f).toString()))).toEqual(f);
    expect(serializeInboxFilters(DEFAULT_INBOX_FILTERS).toString()).toBe("");
  });

  it("ignores values the API would refuse", () => {
    expect(parseInboxFilters(new URLSearchParams("status=deleted&sort=name&domain=x&team=1&page=0"))).toEqual(DEFAULT_INBOX_FILTERS);
  });

  it("detects filtering beyond the default active view", () => {
    expect(hasActiveInboxFilters(DEFAULT_INBOX_FILTERS)).toBe(false);
    expect(hasActiveInboxFilters({ ...DEFAULT_INBOX_FILTERS, sort: "expires_asc" })).toBe(false);
    expect(hasActiveInboxFilters({ ...DEFAULT_INBOX_FILTERS, status: "all" })).toBe(true);
  });
});

describe("inboxFilterParams", () => {
  it("maps onto GET /inboxes parameters the API documents", () => {
    const p = inboxFilterParams({ q: " a ", status: "all", domain: DOMAIN, team: TEAM, unread: true, sort: "expires_asc", page: 3 }, 25);
    expect(p).toEqual({ page: "3", per_page: "25", status: "all", sort: "expires_asc", search: "a", domain_id: DOMAIN, team_id: TEAM, has_unread: "true" });
    const params = queryParameters(loadOpenAPI(), "/inboxes");
    for (const k of Object.keys(p)) expect([...params.keys()], k).toContain(k);
    expect(params.get("sort")?.enum).toEqual(INBOX_SORT_OPTIONS.map((o) => o.value));
    expect(params.get("status")?.enum).toEqual(INBOX_STATUS_OPTIONS.map((o) => o.value));
  });
});

describe("inboxStatusOf", () => {
  const now = Date.parse("2026-03-10T12:00:00Z");
  const at = (ms: number) => new Date(now + ms).toISOString();
  it("uses the same expiring-soon mark as the server", () => {
    expect(inboxStatusOf({ is_active: true, expires_at: at(EXPIRING_SOON_MS + 1000) }, now)).toBe("active");
    expect(inboxStatusOf({ is_active: true, expires_at: at(EXPIRING_SOON_MS) }, now)).toBe("expiring");
    expect(inboxStatusOf({ is_active: true, expires_at: at(-1) }, now)).toBe("expired");
    expect(inboxStatusOf({ is_active: false, expires_at: at(3_600_000) }, now)).toBe("expired");
  });
});
