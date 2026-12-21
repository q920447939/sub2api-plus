package opshub

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// SnapshotData is the read-only payload returned by GET /api/v1/plus/ops-hub/snapshot.
type SnapshotData struct {
	SchemaVersion          string                      `json:"schema_version"`
	GeneratedAt            time.Time                   `json:"generated_at"`
	WindowSec              int                         `json:"window_sec"`
	ChannelStatusAvailable bool                        `json:"channel_status_available"`
	DispatchAvailable      bool                        `json:"dispatch_available"`
	DispatchAsOf           *time.Time                  `json:"dispatch_as_of,omitempty"`
	Site                   SiteSnapshot                `json:"site"`
	Platforms              []dispatch.OverviewPlatform `json:"platforms,omitempty"`
	Groups                 []GroupSnapshot             `json:"groups"`
	Accounts               []AccountSnapshot           `json:"accounts"`
	Incidents              []IncidentSnapshot          `json:"incidents"`
	IncidentSummary        IncidentSummarySnapshot     `json:"incident_summary"`
	DetectHealth           *DetectHealthSnapshot       `json:"detect_health"`
	DailyTokens            []DailyTokenStat            `json:"daily_tokens,omitempty"`
	TopUsersToday          []TopUserStat               `json:"top_users_today,omitempty"`
	ActiveUsersToday       int64                       `json:"active_users_today"`
	RPM                    int64                       `json:"rpm"`
	TPM                    int64                       `json:"tpm"`
}

// DailyTokenStat summarizes token throughput and 3-tier costs aligned 100% with sub2api Dashboard.
type DailyTokenStat struct {
	Date                string  `json:"date"`
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	TotalTokens         int64   `json:"total_tokens"`
	ActualCostUSD       float64 `json:"actual_cost_usd"`
	AccountCostUSD      float64 `json:"account_cost_usd"`
	StandardCostUSD     float64 `json:"standard_cost_usd"`
	CostUSD             float64 `json:"cost_usd"`
}

// TopUserStat summarizes one non-admin top consumer today aligned with sub2api UserTokenRanking & SpendingRanking.
type TopUserStat struct {
	UserID              int64   `json:"user_id"`
	Label               string  `json:"label"`
	Note                string  `json:"note,omitempty"`
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	CacheTokens         int64   `json:"cache_tokens"`
	TotalTokens         int64   `json:"total_tokens"`
	ActualCostUSD       float64 `json:"actual_cost_usd"`
	AccountCostUSD      float64 `json:"account_cost_usd"`
	StandardCostUSD     float64 `json:"standard_cost_usd"`
	CostUSD             float64 `json:"cost_usd"`
}

// SiteSnapshot represents site-level ops metrics and system health.
type SiteSnapshot struct {
	OpsMonitoringEnabled bool                              `json:"ops_monitoring_enabled"`
	HealthScore          int                               `json:"health_score"`
	SLAPct               float64                           `json:"sla_pct"`
	ErrorRatePct         float64                           `json:"error_rate_pct"`
	UpstreamErrorRatePct float64                           `json:"upstream_error_rate_pct"`
	Upstream429Count     int64                             `json:"upstream_429_count"`
	Upstream529Count     int64                             `json:"upstream_529_count"`
	SuccessCount         int64                             `json:"success_count"`
	RequestCountTotal    int64                             `json:"request_count_total"`
	RequestCountSLA      int64                             `json:"request_count_sla"`
	TokenConsumed        int64                             `json:"token_consumed"`
	QPS                  service.OpsRateSummary            `json:"qps"`
	TPS                  service.OpsRateSummary            `json:"tps"`
	DurationMs           service.OpsPercentiles            `json:"duration_ms"`
	TTFTMs               service.OpsPercentiles            `json:"ttft_ms"`
	SystemMetrics        *service.OpsSystemMetricsSnapshot `json:"system_metrics"`
	JobHeartbeats        []*service.OpsJobHeartbeat        `json:"job_heartbeats"`
	ChannelDataThrough   *time.Time                        `json:"channel_data_through"`
}

// GroupSnapshot merges channelstatus verdicts with dispatch group diagnostics.
type GroupSnapshot struct {
	GroupID         int64                `json:"group_id"`
	Name            string               `json:"name"`
	Platform        string               `json:"platform"`
	Strategy        string               `json:"strategy,omitempty"`
	RateMultiplier  float64              `json:"rate_multiplier"`
	Status          channelstatus.Status `json:"status"`
	Score           *float64             `json:"score"`
	MinSample       int64                `json:"min_sample"`
	WindowMinutes   int                  `json:"window_minutes"`
	Requests        int64                `json:"requests"`
	ClientTotal     int64                `json:"client_total"`
	ClientFailRate  *float64             `json:"client_fail_rate,omitempty"`
	SLAPct          *float64             `json:"sla_pct"`
	CacheRatePct    *float64             `json:"cache_rate_pct"`
	CacheDeltaPP    *float64             `json:"cache_delta_pp"`
	TTFTP50Ms       *int64               `json:"ttft_p50_ms"`
	TPS             *float64             `json:"tps"`
	ServingAccounts int                  `json:"serving_accounts"`
	TotalAccounts   int                  `json:"total_accounts"`
	BlockedAccounts int                  `json:"blocked_accounts"`
	ZeroAccounts    int                  `json:"zero_accounts"`
	DeadLanes       int                  `json:"dead_lanes"`
	DeadModels      []string             `json:"dead_models"`
	GuardedCount    int                  `json:"guarded_count"`
	DispatchLevel   string               `json:"dispatch_level"`
	DispatchVerdict string               `json:"dispatch_verdict"`
	DispatchSummary string               `json:"dispatch_summary,omitempty"`
}

// AccountSnapshot holds read-only account metrics, probes, gate, billing, and Asia/Shanghai daily totals.
type AccountSnapshot struct {
	ID                   int64                   `json:"id"`
	Name                 string                  `json:"name"`
	Platform             string                  `json:"platform"`
	Serving              bool                    `json:"serving"`
	Schedulable          bool                    `json:"schedulable"`
	AccountStatus        string                  `json:"account_status"`
	IsNew                bool                    `json:"is_new"`
	GroupIDs             []int64                 `json:"group_ids"`
	GroupNames           []string                `json:"group_names,omitempty"`
	State                string                  `json:"state"`
	FailReason           string                  `json:"fail_reason"`
	NeedsAttention       bool                    `json:"needs_attention"`
	SnoozeUntil          *time.Time              `json:"snooze_until,omitempty"`
	LastAt               *time.Time              `json:"last_at"`
	Cols                 AccountColsSnapshot     `json:"cols"`
	WeekOK               int64                   `json:"week_ok"`
	WeekFail             int64                   `json:"week_fail"`
	TodayOK              int64                   `json:"today_ok"`
	TodayFail            int64                   `json:"today_fail"`
	TodayGuardAvoidCount int                     `json:"today_guard_avoid_count"`
	FailModels           []dispatch.FailModel    `json:"fail_models"`
	Probes               []dispatch.ProbeTag     `json:"probes"`
	Guard                []dispatch.GuardTag     `json:"guard"`
	Gate                 *dispatch.GateBrief     `json:"gate"`
	Billing              *AccountBillingSnapshot `json:"billing"`
}

// AccountColsSnapshot mirrors dispatch.Cols with explicit snapshot field names (ttft_sec, cache_pct).
type AccountColsSnapshot struct {
	Score    *int                 `json:"score"`
	Status   channelstatus.Status `json:"status"`
	Hours    int                  `json:"hours"`
	N24      int64                `json:"n24"`
	Failed   int64                `json:"failed"`
	ErrPct   *float64             `json:"err_pct"`
	TTFTSec  *float64             `json:"ttft_sec"`
	TPS      *float64             `json:"tps"`
	CachePct *float64             `json:"cache_pct"`
}

// AccountBillingSnapshot combines upstream billing summary, batch rate multipliers, and Asia/Shanghai daily spend.
type AccountBillingSnapshot struct {
	Kind                 string     `json:"kind"`
	Status               string     `json:"status"`
	Message              string     `json:"message,omitempty"`
	At                   *time.Time `json:"at,omitempty"`
	NextAt               *time.Time `json:"next_at,omitempty"`
	Balance              *float64   `json:"balance,omitempty"`
	BalanceAt            *time.Time `json:"balance_at,omitempty"`
	Unlimited            bool       `json:"unlimited"`
	Plan                 string     `json:"plan,omitempty"`
	BurnPerHour          *float64   `json:"burn_per_hour,omitempty"`
	BurnSource           string     `json:"burn_source,omitempty"`
	HoursLeft            *float64   `json:"hours_left,omitempty"`
	Rate                 *float64   `json:"rate,omitempty"`
	RateSample           float64    `json:"rate_sample"`
	RateNote             string     `json:"rate_note,omitempty"`
	DeclaredRate         *float64   `json:"declared_rate,omitempty"`
	AccountRate          *float64   `json:"account_rate,omitempty"`
	Low                  bool       `json:"low"`
	Empty                bool       `json:"empty"`
	TodayOurCostUSD      float64    `json:"today_our_cost_usd"`
	TodayUpstreamUsedUSD float64    `json:"today_upstream_used_usd"`
}

// DetectHealthSnapshot exposes flattened dispatch detection health metrics.
type DetectHealthSnapshot struct {
	Enabled           bool    `json:"enabled"`
	Queued            int     `json:"queued"`
	Running           int     `json:"running"`
	OldestWaitSeconds int     `json:"oldest_wait_seconds"`
	OverduePlansCount int     `json:"overdue_plans_count"`
	CoverageTested    int     `json:"coverage_tested"`
	CoverageTotal     int     `json:"coverage_total"`
	Runs24h           int     `json:"runs_24h"`
	Faults24h         int     `json:"faults_24h"`
	FaultRate24h      float64 `json:"fault_rate_24h"`
}
