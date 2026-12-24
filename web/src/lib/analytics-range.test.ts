import { describe, it, expect } from "vitest";
import * as fc from "fast-check";
import {
  DEFAULT_RANGE, addDays, formatBytesShort, addMonths, bucketAxisLabel, bucketLabel, comparisonRows, dateInZone, daysBetween,
  earliestSelectableDay, exportFilename, formatDelta, formatPct, isIsoDate, monthGrid, parseRangeParams,
  periodLabel, rangeApiParams, rangeDays, rangeSearch, sameRange, validateCustomRange,
  type ActivityMetric, type ActivityRange, type RangeState,
} from "./analytics-range";

const params = (s: string) => new URLSearchParams(s);

function metric(over: Partial<ActivityMetric>): ActivityMetric {
  return { key: "emails_received", current: 0, previous: 0, delta: 0, delta_pct: 0, change: "flat", higher_is_better: true, ...over };
}

describe("formatPct", () => {
  it.each([
    [25, "+25.0%"],
    [-8.06, "-8.1%"],
    [0, "0%"],
    [0.04, "+<0.1%"],
    [-0.04, "-<0.1%"],
    [99.96, "+100.0%"],
    [100, "+100%"],
    [250.4, "+250%"],
    [999, "+999%"],
    [1000.5, ">999%"],
    [-1000.5, ">999%"],
    [-100, "-100%"],
  ])("%s -> %s", (v, want) => {
    expect(formatPct(v)).toBe(want);
  });

  it("never prints Infinity or NaN", async () => {
    expect(formatPct(Infinity)).toBe("");
    expect(formatPct(NaN)).toBe("");
    await fc.assert(fc.property(fc.double({ noNaN: true, min: -1e9, max: 1e9 }), (v) => {
      const s = formatPct(v);
      return !/Infinity|NaN/.test(s) && s.endsWith("%") && s.length <= 7;
    }));
  });
});

describe("formatDelta", () => {
  it("shows an increase of a metric where up is good as good", () => {
    const d = formatDelta(metric({ current: 125, previous: 100, delta: 25, delta_pct: 25, change: "up" }));
    expect(d).toMatchObject({ text: "+25.0%", direction: "up", tone: "good" });
    expect(d.description).toBe("Up 25.0% from 100 in the previous period");
  });

  it("shows a decrease of a metric where up is good as bad", () => {
    const d = formatDelta(metric({ current: 80, previous: 100, delta: -20, delta_pct: -20, change: "down" }));
    expect(d).toMatchObject({ text: "-20.0%", direction: "down", tone: "bad" });
    expect(d.description).toBe("Down 20.0% from 100 in the previous period");
  });

  it("inverts the tone where up is bad", () => {
    const up = formatDelta(metric({ key: "storage_bytes", current: 2048, previous: 1024, delta: 1024, delta_pct: 100, change: "up", higher_is_better: false }));
    expect(up.tone).toBe("bad");
    expect(up.description).toBe("Up 100% from 1.0 KB in the previous period");
    const down = formatDelta(metric({ key: "storage_bytes", current: 512, previous: 1024, delta: -512, delta_pct: -50, change: "down", higher_is_better: false }));
    expect(down.tone).toBe("good");
  });

  it("describes very large changes in words", () => {
    const d = formatDelta(metric({ current: 173846, previous: 8384, delta: 165462, delta_pct: 1973.5, change: "up" }));
    expect(d.text).toBe(">999%");
    expect(d.description).toBe("Up more than 999% from 8,384 in the previous period");
  });

  it("is neutral for metrics without a better direction", () => {
    expect(formatDelta(metric({ key: "avg_email_bytes", current: 2, previous: 1, delta: 1, delta_pct: 100, change: "up", higher_is_better: null })).tone).toBe("neutral");
  });

  it("shows New when the previous period had none", () => {
    const d = formatDelta(metric({ current: 12, previous: 0, delta: 12, delta_pct: null, change: "new" }));
    expect(d).toMatchObject({ text: "New", direction: "new", tone: "good" });
    expect(d.description).toBe("New: none in the previous period, 12 now");
  });

  it("shows No change for equal or empty periods", () => {
    expect(formatDelta(metric({ current: 0, previous: 0, delta: 0, delta_pct: 0, change: "flat" }))).toMatchObject({ text: "No change", tone: "neutral" });
    expect(formatDelta(metric({ current: 7, previous: 7, delta: 0, delta_pct: 0, change: "flat" })).description).toBe("No change from the previous period (7)");
  });

  it("agrees with the sign of the delta for any values", async () => {
    await fc.assert(fc.property(fc.nat(1e9), fc.nat(1e9), fc.boolean(), (cur, prev, hib) => {
      const delta = cur - prev;
      const change = prev === 0 ? (cur === 0 ? "flat" : "new") : delta > 0 ? "up" : delta < 0 ? "down" : "flat";
      const d = formatDelta(metric({ current: cur, previous: prev, delta, delta_pct: prev === 0 ? (cur === 0 ? 0 : null) : (delta / prev) * 100, change, higher_is_better: hib }));
      if (change === "new") return d.text === "New";
      if (change === "flat") return d.text === "No change" && d.tone === "neutral";
      const goodWhenUp = d.direction === "up" ? hib : !hib;
      return d.direction === change && d.tone === (goodWhenUp ? "good" : "bad") && (d.text === ">999%" || d.text.startsWith(change === "up" ? "+" : "-"));
    }));
  });
});

describe("range state in the URL", () => {
  it("defaults to 30 days", () => {
    expect(parseRangeParams(params(""))).toEqual(DEFAULT_RANGE);
    expect(parseRangeParams(params("range=nonsense"))).toEqual(DEFAULT_RANGE);
  });

  it.each(["24h", "7d", "30d", "90d", "12m"])("reads the %s preset", (p) => {
    expect(parseRangeParams(params(`range=${p}`))).toEqual({ preset: p });
  });

  it("reads a custom range, with or without range=custom", () => {
    expect(parseRangeParams(params("range=custom&from=2026-01-01&to=2026-01-31"))).toEqual({ preset: "custom", from: "2026-01-01", to: "2026-01-31" });
    expect(parseRangeParams(params("from=2026-01-01&to=2026-01-31"))).toEqual({ preset: "custom", from: "2026-01-01", to: "2026-01-31" });
  });

  it("rejects malformed or reversed custom ranges", () => {
    expect(parseRangeParams(params("range=custom&from=2026-02-30&to=2026-03-01"))).toEqual(DEFAULT_RANGE);
    expect(parseRangeParams(params("range=custom&from=2026-03-02&to=2026-03-01"))).toEqual(DEFAULT_RANGE);
    expect(parseRangeParams(params("range=custom&from=2026-3-1&to=2026-03-09"))).toEqual(DEFAULT_RANGE);
    expect(parseRangeParams(params("range=7d&from=x&to=y"))).toEqual({ preset: "7d" });
  });

  it("writes ranges and keeps other parameters", () => {
    expect(rangeSearch(params("team=t1"), { preset: "90d" })).toBe("?team=t1&range=90d");
    expect(rangeSearch(params("team=t1&range=90d"), DEFAULT_RANGE)).toBe("?team=t1");
    expect(rangeSearch(params("range=7d"), { preset: "custom", from: "2026-01-01", to: "2026-01-02" })).toBe("?range=custom&from=2026-01-01&to=2026-01-02");
    expect(rangeSearch(params("range=custom&from=2026-01-01&to=2026-01-02"), { preset: "24h" })).toBe("?range=24h");
    expect(rangeSearch(params(""), DEFAULT_RANGE)).toBe("");
  });

  it("round-trips any range through the URL", async () => {
    const day = fc.date({ min: new Date("2000-01-01T00:00:00Z"), max: new Date("2099-12-31T00:00:00Z"), noInvalidDate: true }).map((d) => d.toISOString().slice(0, 10));
    const state: fc.Arbitrary<RangeState> = fc.oneof(
      fc.constantFrom<RangeState>({ preset: "24h" }, { preset: "7d" }, { preset: "30d" }, { preset: "90d" }, { preset: "12m" }),
      fc.tuple(day, day).map(([a, b]) => ({ preset: "custom" as const, from: a < b ? a : b, to: a < b ? b : a })),
    );
    await fc.assert(fc.property(state, fc.constantFrom("", "team=x", "team=x&range=7d"), (s, other) => {
      const back = parseRangeParams(params(rangeSearch(params(other), s).replace(/^\?/, "")));
      return sameRange(back, s);
    }));
  });

  it("builds the API parameters", () => {
    expect(rangeApiParams({ preset: "12m" }, "UTC")).toEqual({ range: "12m", tz: "UTC" });
    expect(rangeApiParams({ preset: "custom", from: "2026-01-01", to: "2026-01-05" }, "Asia/Kolkata"))
      .toEqual({ range: "custom", from: "2026-01-01", to: "2026-01-05", tz: "Asia/Kolkata" });
  });

  it("compares ranges", () => {
    expect(sameRange({ preset: "7d" }, { preset: "7d" })).toBe(true);
    expect(sameRange({ preset: "7d" }, { preset: "30d" })).toBe(false);
    expect(sameRange({ preset: "custom", from: "2026-01-01", to: "2026-01-02" }, { preset: "custom", from: "2026-01-01", to: "2026-01-03" })).toBe(false);
  });
});

describe("calendar dates", () => {
  it("validates dates", () => {
    expect(isIsoDate("2024-02-29")).toBe(true);
    expect(isIsoDate("2025-02-29")).toBe(false);
    expect(isIsoDate("2025-13-01")).toBe(false);
    expect(isIsoDate("")).toBe(false);
    expect(isIsoDate(null)).toBe(false);
  });

  it("adds days and months across month, year and DST boundaries", () => {
    expect(addDays("2026-03-28", 2)).toBe("2026-03-30");
    expect(addDays("2026-12-31", 1)).toBe("2027-01-01");
    expect(addDays("2024-03-01", -1)).toBe("2024-02-29");
    expect(addMonths("2026-01-31", 1)).toBe("2026-02-01");
    expect(addMonths("2026-01-15", -1)).toBe("2025-12-01");
    expect(daysBetween("2026-03-01", "2026-04-01")).toBe(31);
    expect(rangeDays("2026-03-29", "2026-03-29")).toBe(1);
  });

  it("lays out months Monday first", () => {
    const grid = monthGrid("2026-03-15");
    // 1 March 2026 is a Sunday.
    expect(grid[0]).toEqual([null, null, null, null, null, null, "2026-03-01"]);
    expect(grid.flat().filter(Boolean)).toHaveLength(31);
    expect(grid.every((w) => w.length === 7)).toBe(true);
    const feb = monthGrid("2021-02-01");
    // February 2021 starts on a Monday and fills exactly four weeks; every
    // month is laid out in six.
    expect(feb).toHaveLength(6);
    expect(feb[0][0]).toBe("2021-02-01");
    expect(feb[4].every((d) => d === null)).toBe(true);
  });

  it("reads the calendar date of an instant in a zone", () => {
    expect(dateInZone("2026-03-29T22:30:00Z", "Europe/Berlin")).toBe("2026-03-30");
    expect(dateInZone("2026-03-29T22:30:00Z", "UTC")).toBe("2026-03-29");
    expect(dateInZone("2026-03-29T22:30:00Z", "America/Los_Angeles")).toBe("2026-03-29");
  });

  it("starts selection on the first whole day of retention", () => {
    expect(earliestSelectableDay(null, "UTC")).toBeNull();
    expect(earliestSelectableDay("2025-01-01T10:00:00Z", "UTC")).toBe("2025-01-02");
    expect(earliestSelectableDay("2025-01-01T23:30:00Z", "Europe/Berlin")).toBe("2025-01-03");
  });

  it("explains why a custom range is refused", () => {
    const limits = { today: "2026-06-15", earliest: "2025-06-01" };
    expect(validateCustomRange("2026-06-01", "2026-06-15", limits)).toBeNull();
    expect(validateCustomRange("2026-06-02", "2026-06-01", limits)).toMatch(/on or before/);
    expect(validateCustomRange("2026-06-01", "2026-06-16", limits)).toMatch(/after today/);
    expect(validateCustomRange("2025-05-31", "2025-06-30", limits)).toMatch(/no longer kept/);
    expect(validateCustomRange("2025-06-01", "2026-06-02", { today: "2026-06-15", earliest: null })).toMatch(/at most 366 days/);
    expect(validateCustomRange("2025-06-01", "2026-06-01", { today: "2026-06-15", earliest: null })).toBeNull();
  });
});

describe("formatBytesShort", () => {
  it.each([[0, "0"], [512, "512 B"], [700000, "684 KB"], [7235174, "6.9 MB"], [380000000, "362 MB"], [3.2e9, "3.0 GB"]])("%s -> %s", (v, want) => {
    expect(formatBytesShort(v)).toBe(want);
  });
});

describe("labels", () => {
  it("labels buckets in the analytics zone", () => {
    expect(bucketAxisLabel("2026-03-29T00:00:00Z", "hour", "Europe/Berlin")).toBe("01:00");
    // The hour after the spring-forward gap is 03:00 local.
    expect(bucketAxisLabel("2026-03-29T01:00:00Z", "hour", "Europe/Berlin")).toBe("03:00");
    expect(bucketAxisLabel("2026-03-28T23:00:00Z", "day", "Europe/Berlin")).toBe("Mar 29");
    expect(bucketAxisLabel("2026-02-28T23:00:00Z", "month", "Europe/Berlin")).toBe("Mar '26");
    expect(bucketLabel("2026-02-28T23:00:00Z", "month", "Europe/Berlin")).toBe("March 2026");
    expect(bucketLabel("2026-03-28T23:00:00Z", "day", "Europe/Berlin")).toBe("Sun, Mar 29, 2026");
  });

  it("cuts the last week at the end of the range", () => {
    expect(bucketLabel("2026-03-01T00:00:00Z", "week", "UTC")).toBe("Mar 1 – Mar 7, 2026");
    expect(bucketLabel("2026-03-29T00:00:00Z", "week", "UTC", "2026-04-01T00:00:00Z")).toBe("Mar 29 – Mar 31, 2026");
  });

  it("labels periods", () => {
    expect(periodLabel("2026-02-28T23:00:00Z", "2026-03-31T22:00:00Z", "day", "Europe/Berlin")).toBe("Mar 1 – Mar 31, 2026");
    expect(periodLabel("2025-12-01T00:00:00Z", "2026-01-01T00:00:00Z", "day", "UTC")).toBe("Dec 1 – Dec 31, 2025");
    expect(periodLabel("2025-12-15T00:00:00Z", "2026-01-15T00:00:00Z", "day", "UTC")).toBe("Dec 15, 2025 – Jan 14, 2026");
    expect(periodLabel("2025-02-01T00:00:00Z", "2026-02-01T00:00:00Z", "month", "UTC")).toBe("Feb 2025 – Jan 2026");
    expect(periodLabel("2026-03-04T00:00:00Z", "2026-03-05T00:00:00Z", "day", "UTC")).toBe("Mar 4, 2026");
    expect(periodLabel("2026-03-04T10:00:00Z", "2026-03-05T10:00:00Z", "hour", "UTC")).toBe("Mar 4, 10:00 – Mar 5, 10:00");
  });

  it("names exports after the org and the local days of the range", () => {
    const data = { range: { from: "2026-02-28T23:00:00Z", to: "2026-03-31T22:00:00Z", timezone: "Europe/Berlin" } } as ActivityRange;
    expect(exportFilename("acme", data)).toBe("analytics-acme-2026-03-01-2026-03-31.csv");
    expect(exportFilename(undefined, data)).toBe("analytics-2026-03-01-2026-03-31.csv");
  });
});

describe("comparisonRows", () => {
  const base = {
    range: { preset: "7d", from: "2026-03-01T00:00:00Z", to: "2026-03-04T00:00:00Z", current_until: "2026-03-02T12:00:00Z", timezone: "UTC", granularity: "day", days: 3 },
    previous: { from: "2026-02-26T00:00:00Z", to: "2026-03-01T00:00:00Z", compared_until: "2026-02-27T12:00:00Z", partial: false },
  } as Pick<ActivityRange, "range" | "previous">;

  it("pairs bucket i of both periods and keeps previous-only rows", () => {
    const rows = comparisonRows({
      ...base,
      series: [
        { start: "2026-03-01T00:00:00Z", emails_received: 5, inboxes_created: 1, storage_bytes: 10 },
        { start: "2026-03-02T00:00:00Z", emails_received: 3, inboxes_created: 0, storage_bytes: 5 },
      ],
      previous_series: [
        { start: "2026-02-26T00:00:00Z", emails_received: 4, inboxes_created: 2, storage_bytes: 1 },
        { start: "2026-02-27T00:00:00Z", emails_received: 0, inboxes_created: 0, storage_bytes: 0 },
        { start: "2026-02-28T00:00:00Z", emails_received: 9, inboxes_created: 1, storage_bytes: 2 },
      ],
    } as ActivityRange, "emails_received");
    expect(rows.map((r) => [r.label, r.current, r.previous])).toEqual([
      ["Mar 1", 5, 4],
      ["Mar 2", 3, 0],
      ["Mar 3", null, 9],
    ]);
    expect(rows[0].currentLabel).toBe("Sun, Mar 1, 2026");
    expect(rows[0].previousLabel).toBe("Thu, Feb 26, 2026");
    expect(rows[2].currentLabel).toBeNull();
  });
});
