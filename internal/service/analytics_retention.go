package service

import "time"

// MaxRangeDays is the longest custom range, in calendar days (a leap year).
const MaxRangeDays = 366

// MinActivityRetention is the shortest analytics retention window the range
// view works with: every preset, 12 months included, must fit inside it.
const MinActivityRetention = MaxRangeDays * 24 * time.Hour

// EffectiveActivityRetention is the retention window actually applied to the
// activity rollups: 0 (keep forever) stays 0, and a configured window
// shorter than MinActivityRetention is raised to it.
func EffectiveActivityRetention(configured time.Duration) time.Duration {
	if configured <= 0 {
		return 0
	}
	if configured < MinActivityRetention {
		return MinActivityRetention
	}
	return configured
}
