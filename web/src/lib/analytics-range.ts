/**
 * Range state, formatting and calendar helpers of the analytics range view
 * (GET /orgs/{org}/analytics/range and the team route).
 *
 * The server does all bucketing and aggregation in the requested time zone;
 * this module only turns the URL into request parameters and formats what
 * comes back. Calendar dates are plain "YYYY-MM-DD" strings, so date
 * arithmetic here never depends on the browser's own zone.
 */

export type RangePreset = "24h" | "7d" | "30d" | "90d" | "12m";
export type RangeState = { preset: RangePreset } | { preset: "custom"; from: string; to: string };
export type Granularity = "hour" | "day" | "week" | "month";
export type MetricKey = "emails_received" | "inboxes_created" | "storage_bytes" | "avg_email_bytes";

export interface ActivityMetric {
  key: MetricKey;
  current: number;
  previous: number;
  delta: number;
  /** Null when the previous value is 0 (change is then "new" or "flat"). */
  delta_pct: number | null;
  change: "up" | "down" | "flat" | "new";
  /** Null when neither direction is better for this metric. */
  higher_is_better: boolean | null;
}

export interface ActivitySeriesItem {
  start: string;
  emails_received: number;
  inboxes_created: number;
  storage_bytes: number;
}

export interface ActivityRange {
  scope: "org" | "team";
  range: {
    preset: RangePreset | "custom";
    from: string;
    to: string;
    current_until: string;
    timezone: string;
    granularity: Granularity;
    days: number;
  };
  previous: { from: string; to: string; compared_until: string; partial: boolean };
  limits: { earliest: string | null; max_days: number };
  metrics: ActivityMetric[];
  series: ActivitySeriesItem[];
  previous_series: ActivitySeriesItem[];
  peak_hours: { hour: number; count: number }[];
}

export const RANGE_PRESETS: { value: RangePreset; label: string; long: string }[] = [
  { value: "24h", label: "24h", long: "Last 24 hours" },
  { value: "7d", label: "7d", long: "Last 7 days" },
  { value: "30d", label: "30d", long: "Last 30 days" },
  { value: "90d", label: "90d", long: "Last 90 days" },
  { value: "12m", label: "12m", long: "Last 12 months" },
];

export const DEFAULT_RANGE: RangeState = { preset: "30d" };
/** Longest custom range in days; the server enforces the same limit. */
export const MAX_RANGE_DAYS = 366;

const ISO_DATE = /^(\d{4})-(\d{2})-(\d{2})$/;

/** Whether s is a real calendar date written as YYYY-MM-DD. */
export function isIsoDate(s: string | null | undefined): s is string {
  if (!s) return false;
  const m = ISO_DATE.exec(s);
  if (!m) return false;
  const d = new Date(Date.UTC(+m[1], +m[2] - 1, +m[3]));
  return d.getUTCFullYear() === +m[1] && d.getUTCMonth() === +m[2] - 1 && d.getUTCDate() === +m[3];
}

function isPreset(v: string | null): v is RangePreset {
  return RANGE_PRESETS.some((p) => p.value === v);
}

/** Reads the range from the page's query string; anything unusable falls
 *  back to the default range. */
export function parseRangeParams(params: { get(name: string): string | null }): RangeState {
  const range = params.get("range");
  const from = params.get("from");
  const to = params.get("to");
  if ((range === "custom" || (range === null && (from || to))) && isIsoDate(from) && isIsoDate(to) && from <= to) {
    return { preset: "custom", from, to };
  }
  if (isPreset(range)) return { preset: range };
  return DEFAULT_RANGE;
}

/** The query string for a range, keeping the page's other parameters (such
 *  as the selected team). The default range is left out of the URL. */
export function rangeSearch(current: { toString(): string }, state: RangeState): string {
  const p = new URLSearchParams(current.toString());
  p.delete("range");
  p.delete("from");
  p.delete("to");
  if (state.preset === "custom") {
    p.set("range", "custom");
    p.set("from", state.from);
    p.set("to", state.to);
  } else if (state.preset !== DEFAULT_RANGE.preset) {
    p.set("range", state.preset);
  }
  const s = p.toString();
  return s ? `?${s}` : "";
}

/** Parameters for the range endpoints. */
export function rangeApiParams(state: RangeState, tz: string): Record<string, string> {
  if (state.preset === "custom") return { range: "custom", from: state.from, to: state.to, tz };
  return { range: state.preset, tz };
}

export function sameRange(a: RangeState, b: RangeState): boolean {
  if (a.preset !== b.preset) return false;
  if (a.preset === "custom" && b.preset === "custom") return a.from === b.from && a.to === b.to;
  return true;
}

/** The browser's IANA zone, or UTC when it cannot be read. */
export function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

// ── Calendar dates ─────────────────────────────────────────────────────────

function toUTC(iso: string): Date {
  const m = ISO_DATE.exec(iso)!;
  return new Date(Date.UTC(+m[1], +m[2] - 1, +m[3]));
}

function fromUTC(d: Date): string {
  return d.toISOString().slice(0, 10);
}

export function addDays(iso: string, n: number): string {
  const d = toUTC(iso);
  d.setUTCDate(d.getUTCDate() + n);
  return fromUTC(d);
}

export function addMonths(iso: string, n: number): string {
  const d = toUTC(iso);
  return fromUTC(new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + n, 1)));
}

/** Days from a to b (b - a). */
export function daysBetween(a: string, b: string): number {
  return Math.round((toUTC(b).getTime() - toUTC(a).getTime()) / 86400000);
}

/** Calendar days in [from, to], both included. */
export function rangeDays(from: string, to: string): number {
  return daysBetween(from, to) + 1;
}

/** The calendar date of an instant in tz. */
export function dateInZone(instant: Date | string, tz: string): string {
  const d = typeof instant === "string" ? new Date(instant) : instant;
  const parts = new Intl.DateTimeFormat("en-CA", { timeZone: tz, year: "numeric", month: "2-digit", day: "2-digit" }).formatToParts(d);
  const get = (t: string) => parts.find((p) => p.type === t)?.value ?? "";
  return `${get("year")}-${get("month")}-${get("day")}`;
}

export function firstOfMonth(iso: string): string {
  return iso.slice(0, 8) + "01";
}

/** The weeks (Monday first) of the month holding iso; days outside the
 *  month are null. */
export function monthGrid(iso: string): (string | null)[][] {
  const first = toUTC(firstOfMonth(iso));
  const lead = (first.getUTCDay() + 6) % 7;
  const days = new Date(Date.UTC(first.getUTCFullYear(), first.getUTCMonth() + 1, 0)).getUTCDate();
  const cells: (string | null)[] = Array.from({ length: lead }, () => null);
  for (let d = 1; d <= days; d++) cells.push(fromUTC(new Date(Date.UTC(first.getUTCFullYear(), first.getUTCMonth(), d))));
  // Always six weeks, so months side by side line up and the picker keeps
  // its height when paging.
  while (cells.length < 42) cells.push(null);
  const weeks: (string | null)[][] = [];
  for (let i = 0; i < cells.length; i += 7) weeks.push(cells.slice(i, i + 7));
  return weeks;
}

/** Validates a custom range against today and the retention window; returns
 *  the problem in words, or null when the server will accept it. */
export function validateCustomRange(from: string, to: string, limits: { today: string; earliest: string | null }): string | null {
  if (!isIsoDate(from) || !isIsoDate(to)) return "Pick a start and an end date.";
  if (from > to) return "The start date must be on or before the end date.";
  if (to > limits.today) return "The range cannot end after today.";
  if (limits.earliest && from < limits.earliest) return `Data before ${formatDay(limits.earliest)} is no longer kept.`;
  if (rangeDays(from, to) > MAX_RANGE_DAYS) return `A range can span at most ${MAX_RANGE_DAYS} days.`;
  return null;
}

/** First selectable day: the first whole day after the retention cutoff. */
export function earliestSelectableDay(earliest: string | null, tz: string): string | null {
  if (!earliest) return null;
  return addDays(dateInZone(earliest, tz), 1);
}

// ── Formatting ─────────────────────────────────────────────────────────────

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const v = bytes / Math.pow(1024, i);
  return `${i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`;
}

/** Short byte values for chart axes: "362 MB", "6.9 MB", "684 KB". */
export function formatBytesShort(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const v = bytes / Math.pow(1024, i);
  return `${v >= 10 || i === 0 ? Math.round(v) : v.toFixed(1)} ${units[i]}`;
}

export const METRIC_LABELS: Record<MetricKey, string> = {
  emails_received: "Emails received",
  inboxes_created: "Inboxes created",
  storage_bytes: "Storage added",
  avg_email_bytes: "Average email size",
};

export function formatMetricValue(key: MetricKey, value: number): string {
  return key === "storage_bytes" || key === "avg_email_bytes" ? formatBytes(value) : value.toLocaleString("en-US");
}

export type DeltaTone = "good" | "bad" | "neutral";

export interface DeltaDisplay {
  /** Short text for the badge: "+4.7%", "-8.1%", "New", "No change". */
  text: string;
  direction: "up" | "down" | "flat" | "new";
  tone: DeltaTone;
  /** A sentence for screen readers and the tooltip. */
  description: string;
}

/** Percentage text with a sign: one decimal under 100%, whole numbers up to
 *  999%, then ">999%" (the direction icon beside it carries the sign).
 *  Never "Infinity" or "NaN". */
export function formatPct(pct: number): string {
  if (!Number.isFinite(pct)) return "";
  const abs = Math.abs(pct);
  const sign = pct > 0 ? "+" : pct < 0 ? "-" : "";
  if (abs === 0) return "0%";
  if (abs < 0.1) return `${sign}<0.1%`;
  if (abs > 999) return ">999%";
  return `${sign}${abs < 100 ? abs.toFixed(1) : Math.round(abs).toString()}%`;
}

function toneFor(direction: "up" | "down" | "new", higherIsBetter: boolean | null): DeltaTone {
  if (higherIsBetter === null) return "neutral";
  const up = direction !== "down";
  return up === higherIsBetter ? "good" : "bad";
}

/** How a KPI's change is shown: the badge text, its direction and whether
 *  that direction is good for the metric. */
export function formatDelta(m: ActivityMetric): DeltaDisplay {
  const prev = formatMetricValue(m.key, m.previous);
  if (m.change === "new" || (m.previous === 0 && m.current !== 0)) {
    return {
      text: "New",
      direction: "new",
      tone: toneFor("new", m.higher_is_better),
      description: `New: none in the previous period, ${formatMetricValue(m.key, m.current)} now`,
    };
  }
  if (m.change === "flat" || m.delta_pct === null || m.delta === 0) {
    return { text: "No change", direction: "flat", tone: "neutral", description: `No change from the previous period (${prev})` };
  }
  const direction = m.delta > 0 ? "up" : "down";
  const pct = formatPct(m.delta_pct);
  return {
    text: pct,
    direction,
    tone: toneFor(direction, m.higher_is_better),
    description: `${direction === "up" ? "Up" : "Down"} ${pct.startsWith(">") ? `more than ${pct.slice(1)}` : pct.replace(/^[+-]/, "")} from ${prev} in the previous period`,
  };
}

function fmt(tz: string, opts: Intl.DateTimeFormatOptions, d: string | Date): string {
  return new Intl.DateTimeFormat("en-US", { timeZone: tz, ...opts }).format(typeof d === "string" ? new Date(d) : d);
}

/** Short x-axis label of a bucket. */
export function bucketAxisLabel(start: string, g: Granularity, tz: string): string {
  switch (g) {
    case "hour":
      return fmt(tz, { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }, start);
    case "month":
      return fmt(tz, { month: "short", year: "2-digit" }, start).replace(" ", " '");
    default:
      return fmt(tz, { month: "short", day: "numeric" }, start);
  }
}

/** Full label of a bucket for tooltips and the CSV-like table: the hour,
 *  the day, the week (first to last day, cut at the range end) or the
 *  month. */
export function bucketLabel(start: string, g: Granularity, tz: string, rangeEnd?: string): string {
  switch (g) {
    case "hour":
      return fmt(tz, { weekday: "short", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" }, start);
    case "day":
      return fmt(tz, { weekday: "short", month: "short", day: "numeric", year: "numeric" }, start);
    case "week": {
      const first = dateInZone(start, tz);
      let last = addDays(first, 6);
      if (rangeEnd) {
        const end = addDays(dateInZone(rangeEnd, tz), -1);
        if (end < last) last = end;
      }
      return `${formatDay(first)} – ${formatDay(last, true)}`;
    }
    case "month":
      return fmt(tz, { month: "long", year: "numeric" }, start);
  }
}

/** "Mar 4" or "Mar 4, 2026" for a calendar date. */
export function formatDay(iso: string, withYear = false): string {
  return fmt("UTC", withYear ? { month: "short", day: "numeric", year: "numeric" } : { month: "short", day: "numeric" }, `${iso}T00:00:00Z`);
}

/** Human label of a period [from, to) as the response gives it. */
export function periodLabel(from: string, to: string, g: Granularity, tz: string): string {
  if (g === "hour") {
    const opts: Intl.DateTimeFormatOptions = { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" };
    return `${fmt(tz, opts, from)} – ${fmt(tz, opts, to)}`;
  }
  const first = dateInZone(from, tz);
  const last = addDays(dateInZone(to, tz), -1);
  if (g === "month") {
    const a = fmt("UTC", { month: "short", year: "numeric" }, `${first}T00:00:00Z`);
    const b = fmt("UTC", { month: "short", year: "numeric" }, `${last}T00:00:00Z`);
    return a === b ? a : `${a} – ${b}`;
  }
  if (first === last) return formatDay(first, true);
  return first.slice(0, 4) === last.slice(0, 4)
    ? `${formatDay(first)} – ${formatDay(last, true)}`
    : `${formatDay(first, true)} – ${formatDay(last, true)}`;
}

export interface ComparisonRow {
  index: number;
  label: string;
  currentLabel: string | null;
  previousLabel: string | null;
  current: number | null;
  previous: number | null;
}

/** Pairs bucket i of the current period with bucket i of the previous one
 *  for one metric. The current series stops at "now", so trailing rows may
 *  have only a previous value. */
export function comparisonRows(data: ActivityRange, key: Exclude<MetricKey, "avg_email_bytes">): ComparisonRow[] {
  const { granularity: g, timezone: tz, to } = data.range;
  const n = Math.max(data.series.length, data.previous_series.length);
  const rows: ComparisonRow[] = [];
  for (let i = 0; i < n; i++) {
    const cur = data.series[i];
    const prev = data.previous_series[i];
    rows.push({
      index: i,
      label: cur ? bucketAxisLabel(cur.start, g, tz) : prev ? projectedAxisLabel(data, prev.start) : "",
      currentLabel: cur ? bucketLabel(cur.start, g, tz, to) : null,
      previousLabel: prev ? bucketLabel(prev.start, g, tz, data.previous.to) : null,
      current: cur ? cur[key] : null,
      previous: prev ? prev[key] : null,
    });
  }
  return rows;
}

/** The axis label of the current-period bucket that lines up with a
 *  previous-period bucket, for the part of the range still to come. */
function projectedAxisLabel(data: ActivityRange, prevStart: string): string {
  const { granularity: g, timezone: tz, from } = data.range;
  if (g === "hour") {
    const shift = new Date(from).getTime() - new Date(data.previous.from).getTime();
    return bucketAxisLabel(new Date(new Date(prevStart).getTime() + shift).toISOString(), g, tz);
  }
  const fromDay = dateInZone(from, tz);
  const prevDay = dateInZone(prevStart, tz);
  const prevFromDay = dateInZone(data.previous.from, tz);
  if (g === "month") {
    const months = (Number(fromDay.slice(0, 4)) - Number(prevFromDay.slice(0, 4))) * 12 + Number(fromDay.slice(5, 7)) - Number(prevFromDay.slice(5, 7));
    return fmt("UTC", { month: "short", year: "2-digit" }, `${addMonths(prevDay, months)}T00:00:00Z`).replace(" ", " '");
  }
  return formatDay(addDays(prevDay, daysBetween(prevFromDay, fromDay)));
}

/** "14:00" style label of a local hour of the day. */
export function hourLabel(hour: number): string {
  return `${String(hour).padStart(2, "0")}:00`;
}

/** File name of a CSV export, e.g. analytics-acme-2026-03-01-2026-03-31.csv. */
export function exportFilename(slug: string | undefined, data: Pick<ActivityRange, "range">): string {
  const tz = data.range.timezone;
  const first = dateInZone(data.range.from, tz);
  const last = dateInZone(new Date(new Date(data.range.to).getTime() - 1), tz);
  const s = (slug ?? "").replace(/[^a-z0-9-]/gi, "").toLowerCase();
  return `analytics-${s ? `${s}-` : ""}${first}-${last}.csv`;
}
