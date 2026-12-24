import { describe, it, expect } from "vitest";
import {
  activeFilterCount, DEFAULT_EMAIL_FILTERS, dateRangeError, emailFilterParams, hasActiveFilters, highlightParts,
  matchReceivedEmail, parseEmailFilters, serializeEmailFilters, type EmailFilters,
} from "./email-filters";
import { loadOpenAPI, queryParameters } from "@/test/openapi-schema";

const f = (patch: Partial<EmailFilters> = {}): EmailFilters => ({ ...DEFAULT_EMAIL_FILTERS, ...patch });

describe("email filter URL state", () => {
  it("round-trips every filter through the query string", () => {
    const filters = f({ q: "invoice 50%", read: "unread", attachments: true, from: "2026-03-01", to: "2026-03-31", sort: "oldest", page: 3 });
    const qs = serializeEmailFilters(filters);
    expect(parseEmailFilters(new URLSearchParams(qs.toString()))).toEqual(filters);
  });

  it("leaves defaults out so the unfiltered view has a clean URL", () => {
    expect(serializeEmailFilters(DEFAULT_EMAIL_FILTERS).toString()).toBe("");
  });

  it("keeps parameters that are not filters", () => {
    const qs = serializeEmailFilters(f({ q: "x" }), new URLSearchParams("tab=raw&q=old&page=4"));
    expect(qs.get("tab")).toBe("raw");
    expect(qs.get("q")).toBe("x");
    expect(qs.has("page")).toBe(false);
  });

  it("falls back to defaults for malformed values", () => {
    const parsed = parseEmailFilters(new URLSearchParams("read=maybe&sort=size&page=-2&from=2026-02-30&to=yesterday&attachments=yes"));
    expect(parsed).toEqual(DEFAULT_EMAIL_FILTERS);
  });

  it("truncates an over-long query to the API's limit", () => {
    expect(parseEmailFilters(new URLSearchParams(`q=${"a".repeat(500)}`)).q).toHaveLength(200);
  });
});

describe("emailFilterParams", () => {
  it("maps the filters onto the API's parameters", () => {
    const p = emailFilterParams(f({ q: "  otp ", read: "read", attachments: true, sort: "oldest", page: 2 }), 30);
    expect(p).toEqual({ page: "2", per_page: "30", q: "otp", read: "true", has_attachments: "true", sort: "oldest" });
    expect(emailFilterParams(f({ read: "unread" }), 30).read).toBe("false");
  });

  it("turns a day range into local-midnight bounds with an exclusive end", () => {
    const p = emailFilterParams(f({ from: "2026-03-01", to: "2026-03-01" }), 30);
    expect(new Date(p.received_from).getTime()).toBe(new Date(2026, 2, 1).getTime());
    expect(new Date(p.received_before).getTime()).toBe(new Date(2026, 2, 2).getTime());
  });

  it("only sends parameters the API documents for the email list", () => {
    const documented = new Set(queryParameters(loadOpenAPI(), "/inboxes/{inboxId}/emails").keys());
    const sent = Object.keys(emailFilterParams(f({ q: "a", read: "read", attachments: true, from: "2026-01-01", to: "2026-01-02", sort: "oldest" }), 30));
    for (const name of sent) expect(documented, name).toContain(name);
  });
});

describe("filter state helpers", () => {
  it("counts and detects active filters, ignoring sort and page", () => {
    expect(hasActiveFilters(f({ sort: "oldest", page: 4 }))).toBe(false);
    expect(hasActiveFilters(f({ q: "   " }))).toBe(false);
    expect(activeFilterCount(f({ q: "a", read: "unread", attachments: true, from: "2026-01-01", to: "2026-01-02" }))).toBe(4);
  });

  it("rejects a start date after the end date", () => {
    expect(dateRangeError({ from: "2026-03-02", to: "2026-03-01" })).toMatch(/after/);
    expect(dateRangeError({ from: "2026-03-01", to: "2026-03-01" })).toBeNull();
    expect(dateRangeError({ from: "", to: "2026-03-01" })).toBeNull();
  });
});

describe("matchReceivedEmail", () => {
  const email = {
    from_address: "noreply@bank.example", from_name: "البنك الأهلي", subject: "Your code is 482913",
    preview: "Use this code to sign in.", has_attachments: false, is_read: false, received_at: "2026-03-10T12:00:00Z",
  };

  it("matches when no filter is set", () => {
    expect(matchReceivedEmail(email, DEFAULT_EMAIL_FILTERS)).toBe("match");
  });

  it("rules out a new email for read, attachment and date filters", () => {
    expect(matchReceivedEmail(email, f({ read: "read" }))).toBe("no-match");
    expect(matchReceivedEmail(email, f({ read: "unread" }))).toBe("match");
    expect(matchReceivedEmail(email, f({ attachments: true }))).toBe("no-match");
    expect(matchReceivedEmail({ ...email, has_attachments: true }, f({ attachments: true }))).toBe("match");
    expect(matchReceivedEmail(email, f({ to: "2026-03-01" }))).toBe("no-match");
    expect(matchReceivedEmail(email, f({ from: "2026-04-01" }))).toBe("no-match");
  });

  it("matches the search in sender, display name, subject or preview, case-insensitively", () => {
    expect(matchReceivedEmail(email, f({ q: "BANK.example" }))).toBe("match");
    expect(matchReceivedEmail(email, f({ q: "الأهلي" }))).toBe("match");
    expect(matchReceivedEmail(email, f({ q: "4829" }))).toBe("match");
    expect(matchReceivedEmail(email, f({ q: "SIGN IN" }))).toBe("match");
  });

  it("leaves the decision to the server when the text may be further into the body", () => {
    expect(matchReceivedEmail(email, f({ q: "unsubscribe" }))).toBe("unknown");
    // A certain exclusion wins over an unknown search.
    expect(matchReceivedEmail(email, f({ q: "unsubscribe", read: "read" }))).toBe("no-match");
  });
});

describe("highlightParts", () => {
  it("splits on every case-insensitive match", () => {
    expect(highlightParts("Order ORDER order", "order")).toEqual([
      { text: "Order", match: true }, { text: " ", match: false },
      { text: "ORDER", match: true }, { text: " ", match: false }, { text: "order", match: true },
    ]);
  });

  it("treats the search literally, including regex characters", () => {
    expect(highlightParts("50% off (today) [x]", "(today)")).toEqual([
      { text: "50% off ", match: false }, { text: "(today)", match: true }, { text: " [x]", match: false },
    ]);
    expect(highlightParts("a.b", ".").filter((p) => p.match)).toEqual([{ text: ".", match: true }]);
    expect(highlightParts("c:\\path", "\\")).toEqual([{ text: "c:", match: false }, { text: "\\", match: true }, { text: "path", match: false }]);
  });

  it("handles Arabic and an empty search", () => {
    expect(highlightParts("رمز التحقق الخاص بك", "التحقق")).toEqual([
      { text: "رمز ", match: false }, { text: "التحقق", match: true }, { text: " الخاص بك", match: false },
    ]);
    expect(highlightParts("plain", "  ")).toEqual([{ text: "plain", match: false }]);
    expect(highlightParts("", "x")).toEqual([]);
  });
});
