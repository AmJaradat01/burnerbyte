package domain

import "time"

type OrgStats struct {
	TotalEmails         int64          `json:"total_emails"`
	TotalInboxes        int64          `json:"total_inboxes"`
	ActiveInboxes       int64          `json:"active_inboxes"`
	TotalDomains        int64          `json:"total_domains"`
	TotalTeams          int64          `json:"total_teams"`
	TotalMembers        int64          `json:"total_members"`
	StorageUsedBytes    int64          `json:"storage_used_bytes"`
	TopSenderDomains    []SenderDomain `json:"top_sender_domains"`
	TotalEmailsReceived int64          `json:"total_emails_received"`
	TotalInboxesCreated int64          `json:"total_inboxes_created"`
	TotalStorageBytes   int64          `json:"total_storage_bytes"`
}

type OrgCounters struct {
	TotalEmailsReceived int64 `json:"total_emails_received"`
	TotalInboxesCreated int64 `json:"total_inboxes_created"`
	TotalStorageBytes   int64 `json:"total_storage_bytes"`
}

type DailyStat struct {
	Date           string `json:"date"`
	EmailsReceived int    `json:"emails_received"`
	InboxesCreated int    `json:"inboxes_created"`
	StorageBytes   int64  `json:"storage_bytes"`
}

type TeamStats struct {
	TotalEmails   int64 `json:"total_emails"`
	TotalInboxes  int64 `json:"total_inboxes"`
	ActiveInboxes int64 `json:"active_inboxes"`
	TotalMembers  int64 `json:"total_members"`
}

type SenderDomain struct {
	Domain string `json:"domain"`
	Count  int64  `json:"count"`
}

type TimeSeriesPoint struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
}

type HourlyPoint struct {
	Hour  int   `json:"hour"`
	Count int64 `json:"count"`
}

type DomainBreakdown struct {
	Domain string `json:"domain"`
	Count  int64  `json:"count"`
}

type StoragePoint struct {
	Date         string `json:"date"`
	StorageBytes int64  `json:"storage_bytes"`
}

type SystemStats struct {
	TotalUsers          int64 `json:"total_users"`
	TotalTeams          int64 `json:"total_teams"`
	TotalDomains        int64 `json:"total_domains"`
	TotalEmails         int64 `json:"total_emails"`
	TotalInboxes        int64 `json:"total_inboxes"`
	ActiveInboxes       int64 `json:"active_inboxes"`
	TotalSessions       int64 `json:"total_sessions"`
	TotalInboxesCreated int64 `json:"total_inboxes_created"`
	StorageUsedBytes    int64 `json:"storage_used_bytes"`
	TotalWebhooks       int64 `json:"total_webhooks"`
	TotalAPIKeys        int64 `json:"total_api_keys"`
}

// ActivityRange is the analytics range view: the metrics of a date range,
// bucketed in the viewer's time zone, next to the same metrics for the
// period of equal length just before it.
type ActivityRange struct {
	Scope          string               `json:"scope"`
	Range          ActivityWindow       `json:"range"`
	Previous       ActivityComparison   `json:"previous"`
	Limits         ActivityRangeLimits  `json:"limits"`
	Metrics        []ActivityMetric     `json:"metrics"`
	Series         []ActivitySeriesItem `json:"series"`
	PreviousSeries []ActivitySeriesItem `json:"previous_series"`
	PeakHours      []HourlyPoint        `json:"peak_hours"`
}

// ActivityWindow is the requested range: [From, To) in Timezone, with the
// series cut at CurrentUntil (now, while the range has not ended yet).
type ActivityWindow struct {
	Preset       string    `json:"preset"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	CurrentUntil time.Time `json:"current_until"`
	Timezone     string    `json:"timezone"`
	Granularity  string    `json:"granularity"`
	Days         int       `json:"days"`
}

// ActivityComparison is the previous period. Its series covers [From, To);
// the metric totals stop at ComparedUntil, as far into the previous period
// as the current one has run, so a range that ends today is compared with
// the same stretch of the period before. Partial is set when part of the
// previous period is older than the retention window.
type ActivityComparison struct {
	From          time.Time `json:"from"`
	To            time.Time `json:"to"`
	ComparedUntil time.Time `json:"compared_until"`
	Partial       bool      `json:"partial"`
}

// ActivityRangeLimits bound a custom range: Earliest is the first instant
// still inside the retention window (null when data is kept forever).
type ActivityRangeLimits struct {
	Earliest *time.Time `json:"earliest"`
	MaxDays  int        `json:"max_days"`
}

// ActivityMetric is one KPI of the range view. DeltaPct is null when the
// previous value is zero; Change is then "new" (or "flat" when both are
// zero). HigherIsBetter is null for a metric where neither direction is
// better.
type ActivityMetric struct {
	Key            string   `json:"key"`
	Current        int64    `json:"current"`
	Previous       int64    `json:"previous"`
	Delta          int64    `json:"delta"`
	DeltaPct       *float64 `json:"delta_pct"`
	Change         string   `json:"change"`
	HigherIsBetter *bool    `json:"higher_is_better"`
}

// ActivitySeriesItem is one bucket of a range series; Start is the bucket's
// first instant, given with the zone's offset.
type ActivitySeriesItem struct {
	Start          time.Time `json:"start"`
	EmailsReceived int64     `json:"emails_received"`
	InboxesCreated int64     `json:"inboxes_created"`
	StorageBytes   int64     `json:"storage_bytes"`
}
