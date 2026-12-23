"use client";

import { useState, type ReactNode } from "react";
import { usePathname, useSearchParams } from "next/navigation";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { CalendarX, ChevronDown, ChevronUp, Download, Globe, Loader2 } from "lucide-react";
import { toast } from "sonner";
import { NoAccessState } from "@/components/no-access-state";
import { NoOrgState } from "@/components/no-org-state";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { useAuthStore } from "@/stores/auth-store";
import { useOrgStore } from "@/stores/org-store";
import { api, ApiError, API_BASE } from "@/lib/api";
import { downloadError, fetchAuthenticated, saveBlob } from "@/lib/download";
import {
  DEFAULT_RANGE, browserTimeZone, dateInZone, earliestSelectableDay, exportFilename, formatBytes,
  parseRangeParams, periodLabel, rangeApiParams, rangeDays, rangeSearch, sameRange,
  type ActivityRange, type RangeState,
} from "@/lib/analytics-range";
import { DomainDetailChart } from "./domain-detail-chart";
import { RangePicker } from "./range-picker";
import { ComparisonChart, KpiTiles, PeakHoursChart, RangeSectionSkeleton } from "./range-view";
import { AllTimeSkeleton, AnalyticsHeader, AnalyticsPageSkeleton } from "./analytics-skeleton";

interface OrgStats {
  total_members: number; total_teams: number; total_domains: number;
  total_inboxes: number; total_emails: number; active_inboxes: number;
  storage_used_bytes: number; top_sender_domains?: { domain: string; count: number }[];
  total_emails_received: number; total_inboxes_created: number;
  total_storage_bytes: number;
}
interface TeamStats { total_members: number; total_inboxes: number; total_emails: number; active_inboxes: number; }
interface Insights { domain_breakdown: { domain: string; count: number }[] }

/** The analytics zone: the user's date and time setting (their own, or the
 *  platform default), as every other date in the app is shown; the
 *  browser's zone only if that setting cannot be loaded. */
function useAnalyticsTimeZone(): { tz: string; ready: boolean } {
  const user = useAuthStore((s) => s.user);
  const { data, isError } = useQuery({
    queryKey: ["datetime-settings"],
    queryFn: () => api.get<{ timezone: string; date_format: string; time_format: string }>("/auth/datetime-settings"),
    enabled: !!user,
    staleTime: 300000,
  });
  if (data?.timezone) return { tz: data.timezone, ready: true };
  if (isError || !user) return { tz: browserTimeZone(), ready: true };
  return { tz: "UTC", ready: false };
}

export default function AnalyticsPage() {
  const { currentOrg, teams, roleLoaded, hasPermission } = useOrgStore();
  const isSystemAdmin = useAuthStore((s) => !!s.user?.is_system_admin);
  const searchParams = useSearchParams();
  const pathname = usePathname();
  if (!currentOrg) return <NoOrgState />;
  // The org analytics need org.analytics.view; without it every request
  // would fail with 403. Until the role is loaded, permissions are unknown.
  if (!isSystemAdmin && !roleLoaded) return <AnalyticsPageSkeleton />;
  if (!isSystemAdmin && !hasPermission("org.analytics.view")) return <NoAccessState what="analytics" />;

  const range = parseRangeParams(searchParams);
  const teamParam = searchParams.get("team") ?? "";
  const selectedTeam = teams.find((t) => t.id === teamParam);

  // The range and view live in the query string, so a link or a reload
  // shows the same thing. The History API updates it without a server
  // round trip; useSearchParams follows it.
  const navigate = (search: string) => window.history.pushState(null, "", `${pathname}${search}`);
  const setRange = (next: RangeState) => { if (!sameRange(next, range)) navigate(rangeSearch(searchParams, next)); };
  const setTeam = (id: string) => {
    const p = new URLSearchParams(searchParams.toString());
    if (id) p.set("team", id);
    else p.delete("team");
    const s = p.toString();
    navigate(s ? `?${s}` : "");
  };

  const viewSelector = (
    <Select value={selectedTeam ? selectedTeam.id : "__org__"} onValueChange={(v) => setTeam(v === "__org__" ? "" : v)}>
      <SelectTrigger className="h-8 w-full sm:w-56 text-xs" aria-label="View">
        <SelectValue placeholder="Organization overview" />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value="__org__">Organization overview</SelectItem>
        {teams.map((t) => (
          <SelectItem key={t.id} value={t.id}>Team: {t.name}</SelectItem>
        ))}
      </SelectContent>
    </Select>
  );

  return (
    <div className="space-y-6">
      <AnalyticsHeader />
      <RangeSection
        key={selectedTeam?.id ?? "org"}
        orgId={currentOrg.id}
        orgSlug={currentOrg.slug}
        teamId={selectedTeam?.id}
        range={range}
        onRangeChange={setRange}
        viewSelector={viewSelector}
      />
      {selectedTeam ? (
        <TeamAllTime orgId={currentOrg.id} teamId={selectedTeam.id} />
      ) : (
        <OrgAllTime orgId={currentOrg.id} range={range} />
      )}
    </div>
  );
}

function RangeSection({ orgId, orgSlug, teamId, range, onRangeChange, viewSelector }: {
  orgId: string;
  orgSlug?: string;
  teamId?: string;
  range: RangeState;
  onRangeChange: (r: RangeState) => void;
  viewSelector: ReactNode;
}) {
  const { tz, ready } = useAnalyticsTimeZone();
  const base = teamId ? `/orgs/${orgId}/teams/${teamId}/analytics/range` : `/orgs/${orgId}/analytics/range`;
  const params = rangeApiParams(range, tz);
  const query = useQuery({
    queryKey: ["analytics-range", orgId, teamId ?? "org", params],
    queryFn: () => api.get<ActivityRange>(base, params),
    enabled: ready,
    placeholderData: keepPreviousData,
    // A refused range (400) will not change on a retry.
    retry: (n, err) => !(err instanceof ApiError && err.status === 400) && n < 1,
  });
  const data = query.data;
  const today = dateInZone(new Date(), tz);
  const earliest = earliestSelectableDay(data?.limits.earliest ?? null, tz);
  const updating = query.isFetching && query.isPlaceholderData;

  let body: ReactNode;
  if (!data && query.isError) {
    const refused = query.error instanceof ApiError && query.error.status === 400;
    body = refused ? (
      <EmptyState
        icon={CalendarX}
        title="This range cannot be shown"
        description={`${query.error.message.charAt(0).toUpperCase()}${query.error.message.slice(1)}.`}
        action={{ label: "Show the last 30 days", onClick: () => onRangeChange(DEFAULT_RANGE) }}
      />
    ) : (
      <ErrorState message="Failed to load analytics for this range" onRetry={() => query.refetch()} />
    );
  } else if (!data) {
    body = <RangeSectionSkeleton />;
  } else {
    body = <RangeBody data={data} updating={updating} />;
  }

  return (
    <section aria-labelledby="range-heading" className="space-y-4">
      <h2 id="range-heading" className="sr-only">Selected period</h2>
      <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
        <div className="flex items-center gap-2">{viewSelector}</div>
        <div className="flex flex-wrap items-center gap-2">
          <RangePicker value={range} onChange={onRangeChange} today={today} earliest={earliest} />
          <ExportRangeButton path={`${base}/export`} params={params} orgSlug={orgSlug} data={data} disabled={!data || updating} />
        </div>
      </div>
      <div aria-busy={!data || updating} aria-live="polite" className="sr-only">
        {!data ? "Loading analytics" : updating ? "Updating analytics" : ""}
      </div>
      {body}
    </section>
  );
}

function RangeBody({ data, updating }: { data: ActivityRange; updating: boolean }) {
  const { range, previous } = data;
  return (
    <div className={updating ? "space-y-4 opacity-60 transition-opacity" : "space-y-4 transition-opacity"}>
      <p className="flex flex-wrap items-center gap-x-1.5 text-sm text-muted-foreground">
        <span className="font-medium text-foreground">{periodLabel(range.from, range.to, range.granularity, range.timezone)}</span>
        <span>compared with {periodLabel(previous.from, previous.to, range.granularity, range.timezone)}</span>
        <span aria-hidden="true">·</span>
        <span>Times in {range.timezone}</span>
        {updating && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
      </p>
      <KpiTiles metrics={data.metrics} partial={previous.partial} />
      {previous.partial && (
        <p className="text-xs text-muted-foreground">
          * Part of the previous period is older than the analytics retention window, so it is compared with less data.
        </p>
      )}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <ComparisonChart data={data} metric="emails_received" />
        <ComparisonChart data={data} metric="inboxes_created" />
        <ComparisonChart data={data} metric="storage_bytes" />
        <PeakHoursChart data={data} />
      </div>
    </div>
  );
}

/** CSV of the visible range, built by the server like the audit export. */
function ExportRangeButton({ path, params, orgSlug, data, disabled }: {
  path: string;
  params: Record<string, string>;
  orgSlug?: string;
  data?: ActivityRange;
  disabled: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const run = async () => {
    if (!data) return;
    setBusy(true);
    try {
      const qs = new URLSearchParams({ ...params, format: "csv" });
      const res = await fetchAuthenticated(`${API_BASE}${path}?${qs}`);
      if (!res.ok) throw await downloadError(res, "Export failed");
      saveBlob(await res.blob(), exportFilename(orgSlug, data));
      toast.success("Analytics exported as CSV");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to export analytics");
    } finally {
      setBusy(false);
    }
  };
  return (
    <Button variant="outline" size="sm" className="h-8 gap-1.5 px-2 text-xs sm:px-3" onClick={run} disabled={disabled || busy} aria-label={busy ? "Exporting CSV" : "Export CSV"}>
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" /> : <Download className="h-3.5 w-3.5" aria-hidden="true" />}
      <span className="hidden sm:inline">{busy ? "Exporting…" : "Export CSV"}</span>
    </Button>
  );
}

function AllTimeHeading({ children }: { children: ReactNode }) {
  return <h2 className="text-base font-semibold tracking-tight">{children}</h2>;
}

/** The range in days for the per-domain daily chart (which reads whole UTC
 *  days, at most 365). */
function domainChartDays(range: RangeState): string {
  if (range.preset === "custom") return String(Math.min(365, Math.max(1, rangeDays(range.from, range.to))));
  return { "24h": "1", "7d": "7", "30d": "30", "90d": "90", "12m": "365" }[range.preset];
}

function OrgAllTime({ orgId, range }: { orgId: string; range: RangeState }) {
  const [expandedDomain, setExpandedDomain] = useState<string | null>(null);
  const { data: stats, isLoading, isError, refetch } = useQuery({
    queryKey: ["analytics-org", orgId],
    queryFn: () => api.get<OrgStats>(`/orgs/${orgId}/analytics`),
  });
  const { data: insights, isLoading: insightsLoading } = useQuery({
    queryKey: ["analytics-org-insights", orgId],
    queryFn: () => api.get<Insights>(`/orgs/${orgId}/analytics/insights`),
  });
  const days = domainChartDays(range);

  const totalSenderEmails = stats?.top_sender_domains?.reduce((s, d) => s + d.count, 0) ?? 0;
  const totalDomainEmails = insights?.domain_breakdown?.reduce((s, d) => s + d.count, 0) ?? 0;

  return (
    <section aria-labelledby="all-time-heading" className="space-y-4">
      <AllTimeHeading><span id="all-time-heading">All time</span></AllTimeHeading>
      {isError ? (
        <ErrorState message="Failed to load analytics" onRetry={() => refetch()} />
      ) : isLoading || !stats ? (
        <AllTimeSkeleton count={8} />
      ) : (
        <div className="grid grid-cols-2 gap-4 md:grid-cols-4 xl:grid-cols-8">
          {/* For an org, total_emails is the same all-time counter as
              total_emails_received, so it is shown once. Active Inboxes is
              the live count; Total Inboxes counts the inbox rows kept. */}
          <MetricCard label="Emails Received" value={stats.total_emails_received.toLocaleString()} />
          <MetricCard label="Inboxes Created" value={stats.total_inboxes_created.toLocaleString()} />
          <MetricCard label="Active Inboxes" value={stats.active_inboxes.toLocaleString()} />
          <MetricCard label="Total Inboxes" value={stats.total_inboxes.toLocaleString()} />
          <MetricCard label="Total Domains" value={stats.total_domains.toLocaleString()} />
          {/* The all-time storage counter survives inbox expiry; it is the
              number the dashboard shows. */}
          <MetricCard label="Storage" value={formatBytes(stats.storage_used_bytes)} />
          <MetricCard label="Members" value={stats.total_members.toLocaleString()} />
          <MetricCard label="Teams" value={stats.total_teams.toLocaleString()} />
        </div>
      )}

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div>
          <h3 className="mb-2 text-sm font-medium text-muted-foreground">Emails by Domain</h3>
          {insightsLoading && <Skeleton className="h-[120px] w-full rounded-xl" />}
          {insights?.domain_breakdown && (
            insights.domain_breakdown.length > 0 ? (
              <Card>
                <CardContent className="pt-5 pb-4">
                  <div className="space-y-1">
                    {insights.domain_breakdown.map((d) => {
                      const pct = totalDomainEmails > 0 ? (d.count / totalDomainEmails) * 100 : 0;
                      const isExpanded = expandedDomain === d.domain;
                      return (
                        <div key={d.domain}>
                          <button
                            type="button"
                            onClick={() => setExpandedDomain(isExpanded ? null : d.domain)}
                            className="flex items-center gap-3 w-full text-left hover:bg-muted/40 -mx-2 px-2 py-1.5 rounded-md transition-colors"
                            aria-expanded={isExpanded}
                            aria-label={`${d.domain}: ${d.count.toLocaleString()} emails, ${pct.toFixed(1)}%`}
                          >
                            {isExpanded ? (
                              <ChevronUp className="h-3.5 w-3.5 text-muted-foreground shrink-0" aria-hidden="true" />
                            ) : (
                              <ChevronDown className="h-3.5 w-3.5 text-muted-foreground shrink-0" aria-hidden="true" />
                            )}
                            <div className="flex-1 min-w-0">
                              <span className="text-sm font-mono truncate block">{d.domain}</span>
                            </div>
                            <span className="text-sm text-muted-foreground tabular-nums shrink-0">{d.count.toLocaleString()}</span>
                            <span className="text-xs text-muted-foreground/70 tabular-nums shrink-0 w-12 text-right">{pct.toFixed(1)}%</span>
                          </button>
                          {isExpanded && <DomainDetailChart orgId={orgId} domain={d.domain} days={days} />}
                        </div>
                      );
                    })}
                  </div>
                </CardContent>
              </Card>
            ) : (
              <Card>
                <CardContent className="py-16 flex flex-col items-center justify-center text-center">
                  <Globe className="h-8 w-8 text-muted-foreground mb-3" aria-hidden="true" />
                  <p className="text-sm font-medium text-muted-foreground">No domain data</p>
                  <p className="text-xs text-muted-foreground/70 mt-1">Emails will appear here once your domains receive traffic.</p>
                </CardContent>
              </Card>
            )
          )}
        </div>

        {stats?.top_sender_domains && stats.top_sender_domains.length > 0 && (
          <div>
            <h3 className="mb-2 text-sm font-medium text-muted-foreground">Top Sender Domains</h3>
            <Card>
              <CardContent className="pt-5 pb-4">
                <div className="space-y-3">
                  {stats.top_sender_domains.map((sd, i) => {
                    const totalPct = totalSenderEmails > 0 ? (sd.count / totalSenderEmails) * 100 : 0;
                    return (
                      <div key={sd.domain} className="flex items-center gap-3">
                        <span className="w-5 text-xs font-mono text-muted-foreground text-right tabular-nums shrink-0">{i + 1}</span>
                        <div className="flex-1 min-w-0">
                          <span className="text-sm font-mono truncate block">{sd.domain}</span>
                        </div>
                        <span className="text-sm text-muted-foreground tabular-nums shrink-0">{sd.count.toLocaleString()}</span>
                        <span className="text-xs text-muted-foreground/70 tabular-nums shrink-0 w-12 text-right">{totalPct.toFixed(1)}%</span>
                      </div>
                    );
                  })}
                </div>
              </CardContent>
            </Card>
          </div>
        )}
      </div>
    </section>
  );
}

function TeamAllTime({ orgId, teamId }: { orgId: string; teamId: string }) {
  const { data: stats, isLoading, isError, refetch } = useQuery({
    queryKey: ["analytics-team", teamId],
    queryFn: () => api.get<TeamStats>(`/orgs/${orgId}/teams/${teamId}/analytics`),
  });
  return (
    <section aria-labelledby="team-all-time-heading" className="space-y-4">
      <AllTimeHeading><span id="team-all-time-heading">All time</span></AllTimeHeading>
      {isError ? (
        <ErrorState message="Failed to load team analytics" onRetry={() => refetch()} />
      ) : isLoading || !stats ? (
        <AllTimeSkeleton count={4} />
      ) : (
        <div className="grid grid-cols-2 gap-4 md:grid-cols-4">
          <MetricCard label="Total Emails" value={stats.total_emails.toLocaleString()} />
          <MetricCard label="Total Inboxes" value={stats.total_inboxes.toLocaleString()} />
          <MetricCard label="Active Inboxes" value={stats.active_inboxes.toLocaleString()} />
          <MetricCard label="Members" value={stats.total_members.toLocaleString()} />
        </div>
      )}
    </section>
  );
}

function MetricCard({ label, value }: { label: string; value: string }) {
  return (
    <div className="border-t pt-4 space-y-1">
      <span className="text-label text-muted-foreground">{label}</span>
      <p className="text-lg font-semibold tabular-nums whitespace-nowrap truncate" title={value}>{value}</p>
    </div>
  );
}
