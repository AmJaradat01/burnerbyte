/**
 * Percentage change between the two most recent, equally long windows of a
 * daily series (oldest point first).
 *
 * With `window` set and at least two windows of data, the last `window`
 * points are compared with the `window` points before them (for example,
 * this week against last week, so both sides cover the same weekdays).
 * Otherwise the series is split into two equal halves; with an odd length
 * the oldest point is left out rather than giving one side an extra day.
 *
 * Returns null when there is nothing to compare against (fewer than two
 * points, or an empty previous window). Capped at ±999%.
 */
export function computeTrend(data: { count: number }[], window?: number): number | null {
  if (!data || data.length < 2) return null;

  const n = window && window > 0 && data.length >= 2 * window ? window : Math.floor(data.length / 2);
  const current = data.slice(-n);
  const previous = data.slice(-2 * n, -n);

  const previousSum = previous.reduce((sum, point) => sum + point.count, 0);
  const currentSum = current.reduce((sum, point) => sum + point.count, 0);
  if (previousSum === 0) return null;

  const trend = ((currentSum - previousSum) / previousSum) * 100;
  return Math.max(-999, Math.min(999, trend));
}
