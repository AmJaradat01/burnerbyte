"use client";

import { Bar, CartesianGrid, ComposedChart, Line, ResponsiveContainer, Tooltip, XAxis, YAxis, BarChart } from "recharts";
import { Minus, Sparkles, TrendingDown, TrendingUp } from "lucide-react";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import {
  METRIC_LABELS, comparisonRows, formatBytesShort, formatDelta, formatMetricValue, formatPct, hourLabel,
  type ActivityMetric, type ActivityRange, type ComparisonRow, type DeltaDisplay, type MetricKey,
} from "@/lib/analytics-range";

const TONE_CLASS: Record<DeltaDisplay["tone"], string> = {
  good: "bg-success/10 text-[oklch(0.45_0.15_150)] border-success/20",
  bad: "bg-destructive/10 text-destructive border-destructive/20",
  neutral: "bg-muted text-muted-foreground border-border",
};

const DIRECTION_ICON = { up: TrendingUp, down: TrendingDown, flat: Minus, new: Sparkles } as const;

/** The change of a KPI: an icon and text always go with the colour. */
export function DeltaBadge({ metric }: { metric: ActivityMetric }) {
  const d = formatDelta(metric);
  const Icon = DIRECTION_ICON[d.direction];
  return (
    <span
      className={cn("inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] font-semibold tabular-nums", TONE_CLASS[d.tone])}
      title={d.description}
      data-tone={d.tone}
      data-direction={d.direction}
    >
      <Icon className="h-3 w-3" aria-hidden="true" />
      <span aria-hidden="true">{d.text}</span>
      <span className="sr-only">{d.description}</span>
    </span>
  );
}

export function KpiTiles({ metrics, partial }: { metrics: ActivityMetric[]; partial: boolean }) {
  return (
    <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
      {metrics.map((m) => (
        <div key={m.key} className="rounded-xl border bg-card p-4" data-metric={m.key}>
          <p className="text-xs font-medium uppercase tracking-wider text-muted-foreground">{METRIC_LABELS[m.key]}</p>
          <p className="mt-1.5 truncate text-2xl font-semibold tabular-nums tracking-tight" title={formatMetricValue(m.key, m.current)}>
            {formatMetricValue(m.key, m.current)}
          </p>
          <div className="mt-1.5 flex min-h-5 flex-wrap items-center gap-x-2 gap-y-1">
            <DeltaBadge metric={m} />
            <span className="text-[11px] text-muted-foreground tabular-nums" aria-hidden="true">
              vs {formatMetricValue(m.key, m.previous)}{partial ? "*" : ""}
            </span>
          </div>
        </div>
      ))}
    </div>
  );
}

const SERIES: Record<Exclude<MetricKey, "avg_email_bytes">, { title: string; color: string; unit: string }> = {
  emails_received: { title: "Emails received", color: "var(--chart-1)", unit: "emails" },
  inboxes_created: { title: "Inboxes created", color: "var(--chart-2)", unit: "inboxes" },
  storage_bytes: { title: "Storage added", color: "var(--chart-4)", unit: "" },
};

function ComparisonTooltip({ active, payload, metric }: {
  active?: boolean;
  payload?: { payload: ComparisonRow }[];
  metric: Exclude<MetricKey, "avg_email_bytes">;
}) {
  if (!active || !payload?.length) return null;
  const row = payload[0].payload;
  const unit = SERIES[metric].unit;
  const value = (v: number | null) => (v === null ? "No data yet" : `${formatMetricValue(metric, v)}${unit ? ` ${unit}` : ""}`);
  let change: string | null = null;
  if (row.current !== null && row.previous !== null) {
    if (row.previous === 0) change = row.current === 0 ? "No change" : "New";
    else change = formatPct(((row.current - row.previous) / row.previous) * 100) || null;
  }
  return (
    <div className="min-w-48 rounded-md border bg-popover px-3 py-2 text-sm text-popover-foreground shadow-md">
      {row.currentLabel && (
        <div className="flex items-start gap-2">
          <span className="mt-1.5 h-2 w-2 shrink-0 rounded-sm" style={{ backgroundColor: SERIES[metric].color }} aria-hidden="true" />
          <div>
            <p className="text-xs text-muted-foreground">{row.currentLabel}</p>
            <p className="font-semibold tabular-nums">{value(row.current)}</p>
          </div>
        </div>
      )}
      {row.previousLabel && (
        <div className="mt-1.5 flex items-start gap-2">
          <span className="mt-2 h-0.5 w-2 shrink-0 bg-muted-foreground" aria-hidden="true" />
          <div>
            <p className="text-xs text-muted-foreground">Previous: {row.previousLabel}</p>
            <p className="tabular-nums text-muted-foreground">{value(row.previous)}</p>
          </div>
        </div>
      )}
      {change && <p className="mt-1.5 border-t pt-1.5 text-xs tabular-nums text-muted-foreground">Change: {change}</p>}
    </div>
  );
}

/** One metric of the range as bars, with the previous period as a muted
 *  dashed line over them. */
export function ComparisonChart({ data, metric }: { data: ActivityRange; metric: Exclude<MetricKey, "avg_email_bytes"> }) {
  const rows = comparisonRows(data, metric);
  const s = SERIES[metric];
  const total = data.metrics.find((m) => m.key === metric);
  const empty = rows.every((r) => !r.current && !r.previous);
  const isBytes = metric === "storage_bytes";
  return (
    <Card className="gap-0 py-0">
      <CardHeader className="flex flex-row items-center justify-between gap-2 px-4 pt-4 pb-2">
        <CardTitle className="text-sm font-medium">{s.title}</CardTitle>
        <div className="flex items-center gap-3 text-[11px] text-muted-foreground" aria-hidden="true">
          <span className="flex items-center gap-1.5"><span className="h-2 w-2 rounded-sm" style={{ backgroundColor: s.color }} />This period</span>
          <span className="flex items-center gap-1.5"><span className="w-3 border-t-2 border-dashed border-muted-foreground/70" />Previous</span>
        </div>
      </CardHeader>
      <CardContent className="px-2 pb-3">
        {empty ? (
          <p className="flex h-[240px] items-center justify-center text-sm text-muted-foreground">No activity in this period or the one before.</p>
        ) : (
          <div
            role="img"
            aria-label={total ? `${s.title} per ${data.range.granularity}: ${formatMetricValue(metric, total.current)} this period, ${formatMetricValue(metric, total.previous)} in the previous period.` : s.title}
          >
            <ResponsiveContainer width="100%" height={240}>
              <ComposedChart data={rows} margin={{ top: 8, right: 8, left: 0, bottom: 0 }}>
                <CartesianGrid strokeDasharray="3 3" vertical={false} stroke="var(--border)" />
                <XAxis dataKey="label" tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} minTickGap={16} />
                <YAxis
                  tick={{ fontSize: 11, fill: "var(--muted-foreground)" }}
                  tickLine={false}
                  axisLine={false}
                  allowDecimals={false}
                  width={isBytes ? 66 : 48}
                  tickFormatter={(v: number) => (isBytes ? formatBytesShort(v) : v.toLocaleString("en-US"))}
                />
                <Tooltip cursor={{ fill: "var(--muted)", opacity: 0.5 }} content={<ComparisonTooltip metric={metric} />} />
                <Bar dataKey="current" fill={s.color} radius={[3, 3, 0, 0]} maxBarSize={36} isAnimationActive={false} />
                <Line dataKey="previous" type="monotone" stroke="var(--muted-foreground)" strokeOpacity={0.7} strokeWidth={1.5} strokeDasharray="5 4" dot={false} activeDot={{ r: 3 }} isAnimationActive={false} connectNulls />
              </ComposedChart>
            </ResponsiveContainer>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

/** Emails per local hour of the day over the range. */
export function PeakHoursChart({ data }: { data: ActivityRange }) {
  const peak = data.peak_hours.reduce((a, b) => (b.count > a.count ? b : a), { hour: 0, count: 0 });
  return (
    <Card className="gap-0 py-0">
      <CardHeader className="flex flex-row items-center justify-between gap-2 px-4 pt-4 pb-2">
        <CardTitle className="text-sm font-medium">Email activity by hour</CardTitle>
        <span className="text-[11px] text-muted-foreground">{data.range.timezone}</span>
      </CardHeader>
      <CardContent className="px-2 pb-3">
        {peak.count === 0 ? (
          <p className="flex h-[240px] items-center justify-center text-sm text-muted-foreground">No emails in this period.</p>
        ) : (
          <div role="img" aria-label={`Emails by hour of the day. The busiest hour is ${hourLabel(peak.hour)} with ${peak.count.toLocaleString("en-US")} emails.`}>
            <ResponsiveContainer width="100%" height={240}>
              <BarChart data={data.peak_hours} margin={{ top: 8, right: 8, left: 0, bottom: 0 }}>
                <CartesianGrid strokeDasharray="3 3" vertical={false} stroke="var(--border)" />
                <XAxis dataKey="hour" tickFormatter={hourLabel} tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} minTickGap={12} />
                <YAxis tick={{ fontSize: 11, fill: "var(--muted-foreground)" }} tickLine={false} axisLine={false} allowDecimals={false} width={48} tickFormatter={(v: number) => v.toLocaleString("en-US")} />
                <Tooltip
                  cursor={{ fill: "var(--muted)", opacity: 0.5 }}
                  content={({ active, payload }) => active && payload?.length ? (
                    <div className="rounded-md border bg-popover px-3 py-2 text-sm text-popover-foreground shadow-md">
                      <p className="text-xs text-muted-foreground">{hourLabel(Number(payload[0].payload.hour))}–{hourLabel((Number(payload[0].payload.hour) + 1) % 24)}</p>
                      <p className="font-semibold tabular-nums">{Number(payload[0].value).toLocaleString("en-US")} emails</p>
                    </div>
                  ) : null}
                />
                <Bar dataKey="count" fill="var(--chart-3)" radius={[3, 3, 0, 0]} isAnimationActive={false} />
              </BarChart>
            </ResponsiveContainer>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

/** Placeholder for the range section while it loads: the period line, the
 *  KPI tiles and the four chart cards, built like the real ones so they
 *  take the same space. */
export function RangeSectionSkeleton() {
  return (
    <div className="space-y-4" aria-hidden="true">
      {/* The period line: one line on wide screens, two on phones. */}
      <div className="flex h-10 flex-col justify-around sm:h-5 sm:justify-center">
        <Skeleton className="h-3.5 w-40 sm:w-80" />
        <Skeleton className="h-3.5 w-72 max-w-full sm:hidden" />
      </div>
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <div key={i} className="rounded-xl border bg-card p-4">
            <div className="flex h-4 items-center"><Skeleton className="h-3 w-24" /></div>
            <div className="mt-1.5 flex h-8 items-center"><Skeleton className="h-7 w-28 max-w-full" /></div>
            <div className="mt-1.5 flex min-h-5 items-center"><Skeleton className="h-5 w-24" /></div>
          </div>
        ))}
      </div>
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        {Array.from({ length: 4 }).map((_, i) => (
          <Card key={i} className="gap-0 py-0">
            <CardHeader className="flex flex-row items-center justify-between gap-2 px-4 pt-4 pb-2">
              <Skeleton className="h-3.5 w-32" />
              <Skeleton className="h-4 w-36" />
            </CardHeader>
            <CardContent className="px-2 pb-3">
              <Skeleton className="h-[240px] w-full" />
            </CardContent>
          </Card>
        ))}
      </div>
    </div>
  );
}
