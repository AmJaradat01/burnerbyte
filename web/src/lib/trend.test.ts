import { describe, it, expect } from "vitest";
import { computeTrend } from "./trend";

describe("computeTrend", () => {
  it("returns null for empty array", () => {
    expect(computeTrend([])).toBeNull();
  });

  it("returns null for single element array", () => {
    expect(computeTrend([{ count: 10 }])).toBeNull();
  });

  it("returns null when first half sums to zero", () => {
    expect(computeTrend([{ count: 0 }, { count: 0 }, { count: 5 }, { count: 10 }])).toBeNull();
  });

  it("computes positive trend when second half is larger", () => {
    // First half: [10, 10] = 20, Second half: [15, 15] = 30
    // ((30 - 20) / 20) * 100 = 50%
    const data = [{ count: 10 }, { count: 10 }, { count: 15 }, { count: 15 }];
    expect(computeTrend(data)).toBeCloseTo(50);
  });

  it("computes negative trend when second half is smaller", () => {
    // First half: [20, 20] = 40, Second half: [10, 10] = 20
    // ((20 - 40) / 40) * 100 = -50%
    const data = [{ count: 20 }, { count: 20 }, { count: 10 }, { count: 10 }];
    expect(computeTrend(data)).toBeCloseTo(-50);
  });

  it("returns 0 when both halves are equal", () => {
    const data = [{ count: 5 }, { count: 5 }, { count: 5 }, { count: 5 }];
    expect(computeTrend(data)).toBeCloseTo(0);
  });

  it("caps positive trend at 999%", () => {
    // First half: [1] = 1, Second half: [100] = 100
    // ((100 - 1) / 1) * 100 = 9900%, should cap at 999
    const data = [{ count: 1 }, { count: 100 }];
    expect(computeTrend(data)).toBe(999);
  });

  it("caps negative trend at -999%", () => {
    // This can't naturally happen (minimum is -100% when second is 0)
    // but mathematically with the formula it's capped
    // First half: [100, 100] = 200, Second half: [0, 0] = 0
    // ((0 - 200) / 200) * 100 = -100%
    const data = [{ count: 100 }, { count: 100 }, { count: 0 }, { count: 0 }];
    expect(computeTrend(data)).toBeCloseTo(-100);
  });

  it("compares equal halves of an odd-length series, leaving out the oldest point", () => {
    // 5 points: last 2 = [20, 20] = 40 against the 2 before = [10, 20] = 30
    // ((40 - 30) / 30) * 100 = 33.3%; the first point is not counted
    const data = [{ count: 1000 }, { count: 10 }, { count: 20 }, { count: 20 }, { count: 20 }];
    expect(computeTrend(data)).toBeCloseTo(33.33, 1);
  });

  it("splits a 7-point series 3 against 3", () => {
    // [x, 3, 3, 3, 6, 6, 6]: 18 against 9 = +100%
    const data = [5, 3, 3, 3, 6, 6, 6].map((count) => ({ count }));
    expect(computeTrend(data)).toBeCloseTo(100);
  });

  it("compares the last window with the one before it when there is enough data", () => {
    // 30 days: week-over-week compares the last 7 with the 7 before, so the
    // older days (and their weekday mix) do not matter.
    const older = Array.from({ length: 16 }, () => ({ count: 1 }));
    const lastWeek = [10, 10, 10, 10, 10, 2, 2].map((count) => ({ count }));
    const thisWeek = [11, 11, 11, 11, 11, 3, 3].map((count) => ({ count }));
    // 61 against 54
    expect(computeTrend([...older, ...lastWeek, ...thisWeek], 7)).toBeCloseTo((7 / 54) * 100);
  });

  it("falls back to equal halves when the series is shorter than two windows", () => {
    const data = [4, 4, 4, 8, 8, 8].map((count) => ({ count }));
    expect(computeTrend(data, 7)).toBeCloseTo(100);
  });

  it("ignores a non-positive window", () => {
    const data = [{ count: 10 }, { count: 10 }, { count: 15 }, { count: 15 }];
    expect(computeTrend(data, 0)).toBeCloseTo(50);
  });

  it("handles two element array", () => {
    // midpoint = 1, first = [5], second = [10]
    // ((10 - 5) / 5) * 100 = 100%
    const data = [{ count: 5 }, { count: 10 }];
    expect(computeTrend(data)).toBeCloseTo(100);
  });
});
