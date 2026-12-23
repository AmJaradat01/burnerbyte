import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { renderWithClient } from "@/test/query";

vi.mock("@/lib/api", async (importActual) => {
  const actual = await importActual<typeof import("@/lib/api")>();
  return { ...actual, api: { get: vi.fn(), post: vi.fn(), put: vi.fn(), patch: vi.fn(), del: vi.fn() } };
});

let search = new URLSearchParams();
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn(), back: vi.fn() }),
  usePathname: () => "/analytics",
  useSearchParams: () => search,
}));

import { api, ApiError } from "@/lib/api";
import { useOrgStore } from "@/stores/org-store";
import { useAuthStore } from "@/stores/auth-store";
import type { ActivityRange } from "@/lib/analytics-range";
import AnalyticsPage from "./page";

const org = { id: "org-1", name: "Acme", slug: "acme" };
const teams = [{ id: "team-1", org_id: "org-1", name: "Engineering", slug: "eng" }];

const orgStats = {
  total_members: 12, total_teams: 4, total_domains: 3, total_inboxes: 150, total_emails: 45230,
  active_inboxes: 89, storage_used_bytes: 1073741824, total_storage_bytes: 1073741824,
  total_emails_received: 45230, total_inboxes_created: 312,
  top_sender_domains: [{ domain: "github.com", count: 1200 }, { domain: "stripe.com", count: 800 }],
};
const teamStats = { total_members: 6, total_inboxes: 23, total_emails: 890, active_inboxes: 18 };
const insights = { domain_breakdown: [{ domain: "acme.test", count: 300 }, { domain: "mail.acme.test", count: 100 }] };

function rangeResponse(over: Partial<ActivityRange> = {}): ActivityRange {
  return {
    scope: "org",
    range: {
      preset: "7d", from: "2026-03-23T23:00:00Z", to: "2026-03-30T22:00:00Z", current_until: "2026-03-30T10:00:00Z",
      timezone: "Europe/Berlin", granularity: "day", days: 7,
    },
    previous: { from: "2026-03-16T23:00:00Z", to: "2026-03-23T23:00:00Z", compared_until: "2026-03-23T10:00:00Z", partial: false },
    limits: { earliest: "2024-12-01T00:00:00Z", max_days: 366 },
    metrics: [
      { key: "emails_received", current: 1250, previous: 1000, delta: 250, delta_pct: 25, change: "up", higher_is_better: true },
      { key: "inboxes_created", current: 40, previous: 50, delta: -10, delta_pct: -20, change: "down", higher_is_better: true },
      { key: "storage_bytes", current: 5242880, previous: 0, delta: 5242880, delta_pct: null, change: "new", higher_is_better: false },
      { key: "avg_email_bytes", current: 4194, previous: 4194, delta: 0, delta_pct: 0, change: "flat", higher_is_better: null },
    ],
    series: [
      { start: "2026-03-23T23:00:00Z", emails_received: 200, inboxes_created: 5, storage_bytes: 800000 },
      { start: "2026-03-24T23:00:00Z", emails_received: 180, inboxes_created: 6, storage_bytes: 700000 },
    ],
    previous_series: [
      { start: "2026-03-16T23:00:00Z", emails_received: 150, inboxes_created: 7, storage_bytes: 0 },
      { start: "2026-03-17T23:00:00Z", emails_received: 140, inboxes_created: 8, storage_bytes: 0 },
    ],
    peak_hours: Array.from({ length: 24 }, (_, hour) => ({ hour, count: hour === 14 ? 90 : 10 })),
    ...over,
  };
}

let rangeImpl: (path: string, params?: Record<string, string>) => Promise<unknown>;

function setup() {
  useAuthStore.setState({ user: { id: "u1", email: "a@b.c", is_system_admin: false } as never });
  useOrgStore.setState({ currentOrg: org as never, teams: teams as never, roleLoaded: true, permissions: ["org.view", "org.analytics.view"], teamPermissions: {} });
  rangeImpl = async () => rangeResponse();
  vi.mocked(api.get).mockImplementation(async (path: string, params?: Record<string, string>) => {
    if (path === "/auth/datetime-settings") return { timezone: "Europe/Berlin", date_format: "YYYY-MM-DD", time_format: "24h" } as never;
    if (path.endsWith("/analytics/range")) return rangeImpl(path, params) as never;
    if (path.endsWith("/analytics/insights")) return insights as never;
    if (path === "/orgs/org-1/teams/team-1/analytics") return teamStats as never;
    if (path === "/orgs/org-1/analytics") return orgStats as never;
    throw new Error(`unexpected ${path}`);
  });
}

function rangeCalls() {
  return vi.mocked(api.get).mock.calls.filter(([p]) => String(p).endsWith("/analytics/range"));
}

describe("analytics page", () => {
  beforeEach(() => {
    vi.mocked(api.get).mockReset();
    search = new URLSearchParams();
    setup();
  });

  it("asks for the default range in the user's time zone and shows the KPIs with their changes", async () => {
    renderWithClient(<AnalyticsPage />);
    await screen.findByText("1,250");
    expect(rangeCalls()[0]).toEqual(["/orgs/org-1/analytics/range", { range: "30d", tz: "Europe/Berlin" }]);

    const emails = document.querySelector('[data-metric="emails_received"]')!;
    expect(within(emails as HTMLElement).getByText("Up 25.0% from 1,000 in the previous period")).toBeInTheDocument();
    expect(emails.querySelector("[data-tone]")!.getAttribute("data-tone")).toBe("good");

    const inboxes = document.querySelector('[data-metric="inboxes_created"]')!;
    expect(inboxes.querySelector("[data-tone]")!.getAttribute("data-tone")).toBe("bad");
    expect(within(inboxes as HTMLElement).getByText("-20.0%")).toBeInTheDocument();

    // Storage was zero before: "New", and more storage is not good news.
    const storage = document.querySelector('[data-metric="storage_bytes"]')!;
    expect(within(storage as HTMLElement).getByText("New")).toBeInTheDocument();
    expect(storage.querySelector("[data-tone]")!.getAttribute("data-tone")).toBe("bad");

    const avg = document.querySelector('[data-metric="avg_email_bytes"]')!;
    expect(within(avg as HTMLElement).getByText("No change")).toBeInTheDocument();
    expect(avg.querySelector("[data-tone]")!.getAttribute("data-tone")).toBe("neutral");

    expect(screen.getByText(/Times in Europe\/Berlin/)).toBeInTheDocument();
  });

  it("reads a custom range from the URL", async () => {
    search = new URLSearchParams("range=custom&from=2026-01-01&to=2026-01-31");
    renderWithClient(<AnalyticsPage />);
    await screen.findByText("1,250");
    expect(rangeCalls()[0][1]).toEqual({ range: "custom", from: "2026-01-01", to: "2026-01-31", tz: "Europe/Berlin" });
    expect(screen.getByRole("button", { name: /Custom range: Jan 1, 2026 to Jan 31, 2026/ })).toHaveAttribute("aria-pressed", "true");
  });

  it("writes a preset to the URL and keeps the selected team", async () => {
    search = new URLSearchParams("team=team-1");
    const push = vi.spyOn(window.history, "pushState");
    renderWithClient(<AnalyticsPage />);
    await screen.findByText("1,250");
    fireEvent.click(screen.getByRole("button", { name: "Last 90 days" }));
    expect(push).toHaveBeenCalledWith(null, "", "/analytics?team=team-1&range=90d");
    push.mockRestore();
  });

  it("uses the team routes when a team is selected and shows the team's all-time figures", async () => {
    search = new URLSearchParams("team=team-1&range=7d");
    renderWithClient(<AnalyticsPage />);
    await screen.findByText("890");
    expect(rangeCalls()[0]).toEqual(["/orgs/org-1/teams/team-1/analytics/range", { range: "7d", tz: "Europe/Berlin" }]);
    expect(vi.mocked(api.get).mock.calls.some(([p]) => p === "/orgs/org-1/analytics")).toBe(false);
  });

  it("ignores a team id that is not one of the org's teams", async () => {
    search = new URLSearchParams("team=elsewhere");
    renderWithClient(<AnalyticsPage />);
    await screen.findByText("1,250");
    expect(rangeCalls()[0][0]).toBe("/orgs/org-1/analytics/range");
  });

  it("shows the all-time org figures, domains and senders", async () => {
    renderWithClient(<AnalyticsPage />);
    expect(await screen.findByText("45,230")).toBeInTheDocument();
    expect(screen.getByText("1.0 GB")).toBeInTheDocument();
    expect(screen.getByText("acme.test")).toBeInTheDocument();
    expect(screen.getByText("github.com")).toBeInTheDocument();
    expect(screen.getByText("60.0%")).toBeInTheDocument();
  });

  it("explains a refused range and offers the default instead of a retry", async () => {
    search = new URLSearchParams("range=custom&from=2020-01-01&to=2020-01-31");
    rangeImpl = async () => { throw new ApiError("from is before the retention window", 400, { code: "validation_error" }); };
    const push = vi.spyOn(window.history, "pushState");
    renderWithClient(<AnalyticsPage />);
    expect(await screen.findByText("This range cannot be shown")).toBeInTheDocument();
    expect(screen.getByText("From is before the retention window.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show the last 30 days" }));
    expect(push).toHaveBeenCalledWith(null, "", "/analytics");
    expect(rangeCalls()).toHaveLength(1);
    push.mockRestore();
  });

  it("offers a retry when the range request fails", async () => {
    rangeImpl = async () => { throw new ApiError("boom", 500, null); };
    renderWithClient(<AnalyticsPage />);
    // A server error is retried once (as everywhere in the app) before the
    // error shows.
    expect(await screen.findByText("Failed to load analytics for this range", {}, { timeout: 4000 })).toBeInTheDocument();
    expect(rangeCalls()).toHaveLength(2);
  });

  it("marks the previous period as partial when part of it is past retention", async () => {
    rangeImpl = async () => rangeResponse({ previous: { ...rangeResponse().previous, partial: true } });
    renderWithClient(<AnalyticsPage />);
    expect(await screen.findByText(/older than the analytics retention window/)).toBeInTheDocument();
  });

  it("falls back to the browser zone when the date settings cannot be loaded", async () => {
    const impl = vi.mocked(api.get).getMockImplementation()!;
    vi.mocked(api.get).mockImplementation(async (path: string, params?: Record<string, string>) => {
      if (path === "/auth/datetime-settings") throw new ApiError("nope", 500, null);
      return impl(path, params);
    });
    renderWithClient(<AnalyticsPage />);
    await waitFor(() => expect(rangeCalls().length).toBeGreaterThan(0));
    expect(rangeCalls()[0][1]!.tz).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone);
  });

  it("shows the empty state of each chart for a range without activity", async () => {
    const empty = rangeResponse();
    rangeImpl = async () => ({
      ...empty,
      series: empty.series.map((s) => ({ ...s, emails_received: 0, inboxes_created: 0, storage_bytes: 0 })),
      previous_series: empty.previous_series.map((s) => ({ ...s, emails_received: 0, inboxes_created: 0, storage_bytes: 0 })),
      peak_hours: empty.peak_hours.map((h) => ({ ...h, count: 0 })),
    });
    renderWithClient(<AnalyticsPage />);
    expect(await screen.findAllByText("No activity in this period or the one before.")).toHaveLength(3);
    expect(screen.getByText("No emails in this period.")).toBeInTheDocument();
  });
});
