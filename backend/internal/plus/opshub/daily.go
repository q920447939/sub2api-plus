package opshub

import (
	"context"
	"database/sql"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch"
)

var shanghaiLoc = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("Asia/Shanghai", 8*3600)
	}
	return loc
}()

// ShanghaiTodayStartUTC returns the UTC timestamp corresponding to 00:00:00 Asia/Shanghai
// of the calendar day containing now.
func ShanghaiTodayStartUTC(now time.Time) time.Time {
	t := now.In(shanghaiLoc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, shanghaiLoc).UTC()
}

// AccountDailyUsage holds today's successful request count and original-price cost from usage_logs.
type AccountDailyUsage struct {
	TodayOK         int64
	TodayOurCostUSD float64
}

// BillingDeltaReading is the minimal read-only projection of plus_dispatch_billing needed to compute today_upstream_used_usd.
type BillingDeltaReading struct {
	AccountID int64
	At        time.Time
	Kind      string
	Status    string
	Used      *float64
	UsedTotal *float64
}

// DailyMetricsStore provides read-only Tier-2 daily source aggregates for [shanghai_today_00:00_utc, now).
type DailyMetricsStore interface {
	AccountDailyUsage(ctx context.Context, from, to time.Time) (map[int64]AccountDailyUsage, error)
	AccountDailyFailures(ctx context.Context, from, to time.Time) (map[int64]int64, error)
	AccountDailyGuardAvoids(ctx context.Context, from, to time.Time) (map[int64]int, error)
	AccountDailyBillingReadings(ctx context.Context, from, to time.Time) (map[int64][]BillingDeltaReading, error)
}

// SiteTrafficAnalyticsReader is an optional read-only extension implemented by SQLDailyMetricsStore
// aligned 100% with sub2api Dashboard & UserTokenRanking rules.
type SiteTrafficAnalyticsReader interface {
	SiteDailyTokens(ctx context.Context, now time.Time, days int) ([]DailyTokenStat, error)
	SiteTopUsersToday(ctx context.Context, todayStartUTC, now time.Time, limit int) ([]TopUserStat, error)
	SiteRealtimePerf(ctx context.Context, todayStartUTC, now time.Time) (activeUsers, rpm, tpm int64, err error)
}

// SQLDailyMetricsStore implements DailyMetricsStore using direct read-only SQL queries.
type SQLDailyMetricsStore struct {
	DB *sql.DB
}

var _ DailyMetricsStore = (*SQLDailyMetricsStore)(nil)

func (s *SQLDailyMetricsStore) AccountDailyUsage(ctx context.Context, from, to time.Time) (map[int64]AccountDailyUsage, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT account_id, COUNT(*), COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0)
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2 AND account_id > 0
		GROUP BY account_id`, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[int64]AccountDailyUsage{}
	for rows.Next() {
		var (
			accID int64
			u     AccountDailyUsage
		)
		if err := rows.Scan(&accID, &u.TodayOK, &u.TodayOurCostUSD); err != nil {
			return nil, err
		}
		out[accID] = u
	}
	return out, rows.Err()
}

func (s *SQLDailyMetricsStore) AccountDailyFailures(ctx context.Context, from, to time.Time) (map[int64]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT o.account_id, COUNT(*)
		FROM ops_error_logs o
		WHERE o.created_at >= $1 AND o.created_at < $2
		  AND o.account_id IS NOT NULL AND o.account_id > 0
		  AND NOT COALESCE(o.is_count_tokens, FALSE)
		  AND COALESCE(o.error_owner, '') <> 'client'
		  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%not supported by any configured account%'
		  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%pricing restriction%'
		  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%does not support the requested model%'
		  AND (NOT COALESCE(o.is_business_limited, FALSE) OR o.error_phase IN ('upstream', 'network', 'account_auth') OR o.error_type = 'cyber_policy')
		  AND (o.error_phase IN ('upstream', 'network', 'account_auth')
		       OR COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) >= 500
		       OR COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) = 429
		       OR o.error_type = 'cyber_policy')
		GROUP BY o.account_id`, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[int64]int64{}
	for rows.Next() {
		var (
			accID int64
			cnt   int64
		)
		if err := rows.Scan(&accID, &cnt); err != nil {
			return nil, err
		}
		out[accID] = cnt
	}
	return out, rows.Err()
}

func (s *SQLDailyMetricsStore) AccountDailyGuardAvoids(ctx context.Context, from, to time.Time) (map[int64]int, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT account_id, COUNT(*)
		FROM plus_dispatch_timeline
		WHERE at >= $1 AND at < $2 AND kind = 'avoid' AND account_id > 0
		GROUP BY account_id`, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[int64]int{}
	for rows.Next() {
		var (
			accID int64
			cnt   int
		)
		if err := rows.Scan(&accID, &cnt); err != nil {
			return nil, err
		}
		out[accID] = cnt
	}
	return out, rows.Err()
}

func (s *SQLDailyMetricsStore) AccountDailyBillingReadings(ctx context.Context, from, to time.Time) (map[int64][]BillingDeltaReading, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT account_id, at, kind, status, used, used_total
		FROM (
			(SELECT DISTINCT ON (account_id) id, account_id, at, kind, status, used, used_total
			 FROM plus_dispatch_billing
			 WHERE status = 'ok' AND at < $1
			 ORDER BY account_id, at DESC, id DESC)
			UNION ALL
			(SELECT id, account_id, at, kind, status, used, used_total
			 FROM plus_dispatch_billing
			 WHERE status = 'ok' AND at >= $1 AND at < $2)
		) t
		ORDER BY account_id ASC, at ASC, id ASC`, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[int64][]BillingDeltaReading{}
	for rows.Next() {
		var (
			r               BillingDeltaReading
			used, usedTotal sql.NullFloat64
		)
		if err := rows.Scan(&r.AccountID, &r.At, &r.Kind, &r.Status, &used, &usedTotal); err != nil {
			return nil, err
		}
		if used.Valid {
			v := used.Float64
			r.Used = &v
		}
		if usedTotal.Valid {
			v := usedTotal.Float64
			r.UsedTotal = &v
		}
		out[r.AccountID] = append(out[r.AccountID], r)
	}
	return out, rows.Err()
}

// billingUsedDelta matches dispatch.usedDelta semantics for consecutive status='ok' readings of the same kind.
func billingUsedDelta(a, b BillingDeltaReading) (float64, bool) {
	if a.Status != dispatch.BillingOK || b.Status != dispatch.BillingOK || a.Kind == "" || a.Kind != b.Kind {
		return 0, false
	}
	if a.Used == nil || b.Used == nil || *b.Used < *a.Used {
		return 0, false
	}
	d := *b.Used - *a.Used
	if a.Kind == dispatch.BillingSub2API {
		if a.UsedTotal == nil || b.UsedTotal == nil {
			return 0, false
		}
		dt := *b.UsedTotal - *a.UsedTotal
		if math.Abs(dt-d) > math.Max(0.01, 0.02*d) {
			return 0, false
		}
	}
	return d, true
}

// computeTodayUpstreamUsed sums valid usedDelta increments across consecutive status='ok' readings
// where the later reading b has b.At >= todayStartUTC (including the latest prior ok reading as baseline).
func computeTodayUpstreamUsed(rs []BillingDeltaReading, todayStartUTC time.Time) float64 {
	if len(rs) < 2 {
		return 0
	}
	okReadings := make([]BillingDeltaReading, 0, len(rs))
	for _, r := range rs {
		if r.Status == dispatch.BillingOK {
			okReadings = append(okReadings, r)
		}
	}
	if len(okReadings) < 2 {
		return 0
	}
	sort.SliceStable(okReadings, func(i, j int) bool {
		return okReadings[i].At.Before(okReadings[j].At)
	})

	var total float64
	for i := 1; i < len(okReadings); i++ {
		a, b := okReadings[i-1], okReadings[i]
		if b.At.Before(todayStartUTC) || !b.At.After(a.At) {
			continue
		}
		if d, ok := billingUsedDelta(a, b); ok {
			total += d
		}
	}
	return total
}

// SiteDailyTokens aligns 100% with sub2api's usage_dashboard_daily + live today usage_logs 3-cost formula.
func (s *SQLDailyMetricsStore) SiteDailyTokens(ctx context.Context, now time.Time, days int) ([]DailyTokenStat, error) {
	if days <= 0 {
		days = 5
	}
	todayCST := now.In(shanghaiLoc)
	todayMidnightCST := time.Date(todayCST.Year(), todayCST.Month(), todayCST.Day(), 0, 0, 0, 0, shanghaiLoc)
	fromDateStr := todayMidnightCST.AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	todayDateStr := todayMidnightCST.Format("2006-01-02")

	byDate := make(map[string]DailyTokenStat, days)

	// 1. Read pre-aggregated days (including today!) from usage_dashboard_daily (sub2api Dashboard primary table, <2ms)
	aggRows, aggErr := s.DB.QueryContext(ctx, `
		SELECT
			TO_CHAR(bucket_date, 'YYYY-MM-DD') AS day_str,
			COALESCE(total_requests, 0),
			COALESCE(input_tokens, 0),
			COALESCE(output_tokens, 0),
			COALESCE(cache_read_tokens, 0),
			COALESCE(cache_creation_tokens, 0),
			COALESCE(actual_cost, 0),
			COALESCE(account_cost, 0),
			COALESCE(total_cost, 0)
		FROM usage_dashboard_daily
		WHERE bucket_date >= $1::date AND bucket_date <= $2::date
		ORDER BY bucket_date ASC`, fromDateStr, todayDateStr)
	if aggErr == nil {
		for aggRows.Next() {
			var st DailyTokenStat
			if err := aggRows.Scan(
				&st.Date,
				&st.Requests,
				&st.InputTokens,
				&st.OutputTokens,
				&st.CacheReadTokens,
				&st.CacheCreationTokens,
				&st.ActualCostUSD,
				&st.AccountCostUSD,
				&st.StandardCostUSD,
			); err == nil {
				st.TotalTokens = st.InputTokens + st.OutputTokens + st.CacheReadTokens + st.CacheCreationTokens
				st.ActualCostUSD = round2f(st.ActualCostUSD)
				st.AccountCostUSD = round2f(st.AccountCostUSD)
				st.StandardCostUSD = round2f(st.StandardCostUSD)
				st.CostUSD = st.ActualCostUSD
				byDate[st.Date] = st
			}
		}
		_ = aggRows.Close()
	}

	// 2. Always refresh TODAY live from usage_logs using sub2api's exact 3-cost formula
	// (only scans today's partition/index, ~200ms; only falls back to 5d if usage_dashboard_daily had <2 rows).
	fromUTC := todayMidnightCST.UTC()
	if len(byDate) < 2 {
		fromUTC = todayMidnightCST.AddDate(0, 0, -(days - 1)).UTC()
	}
	liveRows, err := s.DB.QueryContext(ctx, `
		SELECT
			TO_CHAR(created_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD') AS day_cst,
			COUNT(*),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(cache_creation_tokens), 0),
			COALESCE(SUM(actual_cost), 0),
			COALESCE(SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), 0),
			COALESCE(SUM(total_cost), 0)
		FROM usage_logs
		WHERE created_at >= $1 AND created_at < $2
		GROUP BY 1
		ORDER BY 1 ASC`, fromUTC, now.UTC().Add(time.Second))
	if err != nil {
		return nil, err
	}
	defer func() { _ = liveRows.Close() }()

	for liveRows.Next() {
		var st DailyTokenStat
		if err := liveRows.Scan(
			&st.Date,
			&st.Requests,
			&st.InputTokens,
			&st.OutputTokens,
			&st.CacheReadTokens,
			&st.CacheCreationTokens,
			&st.ActualCostUSD,
			&st.AccountCostUSD,
			&st.StandardCostUSD,
		); err != nil {
			return nil, err
		}
		st.TotalTokens = st.InputTokens + st.OutputTokens + st.CacheReadTokens + st.CacheCreationTokens
		st.ActualCostUSD = round2f(st.ActualCostUSD)
		st.AccountCostUSD = round2f(st.AccountCostUSD)
		st.StandardCostUSD = round2f(st.StandardCostUSD)
		st.CostUSD = st.ActualCostUSD
		// Prefer live usage_logs for today (or if usage_dashboard_daily row was smaller/absent)
		if prev, has := byDate[st.Date]; !has || st.Date == todayDateStr || st.TotalTokens > prev.TotalTokens {
			byDate[st.Date] = st
		}
	}
	if err := liveRows.Err(); err != nil {
		return nil, err
	}

	out := make([]DailyTokenStat, 0, days)
	for i := days - 1; i >= 0; i-- {
		ds := todayMidnightCST.AddDate(0, 0, -i).Format("2006-01-02")
		if st, ok := byDate[ds]; ok {
			out = append(out, st)
		} else {
			out = append(out, DailyTokenStat{Date: ds})
		}
	}
	return out, nil
}

// SiteRealtimePerf matches sub2api usage_log_repo_dashboard.go getPerformanceStats (5m RPM/TPM) + today active_users.
func (s *SQLDailyMetricsStore) SiteRealtimePerf(ctx context.Context, todayStartUTC, now time.Time) (activeUsers, rpm, tpm int64, err error) {
	fiveMinAgo := now.UTC().Add(-5 * time.Minute)
	var req5m, tok5m int64
	if qErr := s.DB.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(input_tokens + output_tokens), 0)
		FROM usage_logs
		WHERE created_at >= $1 AND created_at <= $2`, fiveMinAgo, now.UTC()).Scan(&req5m, &tok5m); qErr != nil {
		return 0, 0, 0, qErr
	}
	rpm = req5m / 5
	tpm = tok5m / 5

	_ = s.DB.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT user_id)
		FROM usage_logs
		WHERE created_at >= $1 AND created_at <= $2`, todayStartUTC, now.UTC()).Scan(&activeUsers)
	return activeUsers, rpm, tpm, nil
}

// SiteTopUsersToday aligns with sub2api UserTokenRanking & GetUserSpendingRanking, excluding role='admin'.
// Returns the union of top-by-tokens and top-by-actual_cost so the client can switch sort instantaneously.
func (s *SQLDailyMetricsStore) SiteTopUsersToday(ctx context.Context, todayStartUTC, now time.Time, limit int) ([]TopUserStat, error) {
	if limit <= 0 {
		limit = 12
	}
	rows, err := s.DB.QueryContext(ctx, `
		WITH user_agg AS MATERIALIZED (
			SELECT
				COALESCE(l.user_id, 0) AS uid,
				COALESCE(NULLIF(TRIM(u.username), ''), split_part(COALESCE(u.email, ''), '@', 1), '') AS label,
				LEFT(COALESCE(TRIM(u.notes), ''), 24) AS note,
				COUNT(*) AS reqs,
				COALESCE(SUM(l.input_tokens), 0) AS in_tok,
				COALESCE(SUM(l.output_tokens), 0) AS out_tok,
				COALESCE(SUM(l.cache_creation_tokens), 0) AS cc_tok,
				COALESCE(SUM(l.cache_read_tokens), 0) AS cr_tok,
				COALESCE(SUM(COALESCE(l.input_tokens,0) + COALESCE(l.output_tokens,0) + COALESCE(l.cache_creation_tokens,0) + COALESCE(l.cache_read_tokens,0)), 0) AS total_tok,
				COALESCE(SUM(l.actual_cost), 0) AS actual_cost,
				COALESCE(SUM(COALESCE(l.account_stats_cost, l.total_cost) * COALESCE(l.account_rate_multiplier, 1)), 0) AS account_cost,
				COALESCE(SUM(l.total_cost), 0) AS std_cost
			FROM usage_logs l
			LEFT JOIN users u ON u.id = l.user_id
			WHERE l.created_at >= $1 AND l.created_at < $2
			  AND COALESCE(u.role, '') <> 'admin'
			GROUP BY COALESCE(l.user_id, 0), u.username, u.email, u.notes
		),
		top_tok AS (
			SELECT * FROM user_agg ORDER BY total_tok DESC, uid ASC LIMIT $3
		),
		top_cost AS (
			SELECT * FROM user_agg ORDER BY actual_cost DESC, total_tok DESC, uid ASC LIMIT $3
		)
		SELECT uid, label, note, reqs, in_tok, out_tok, cc_tok, cr_tok, total_tok, actual_cost, account_cost, std_cost
		FROM (
			SELECT * FROM top_tok
			UNION
			SELECT * FROM top_cost
		) u
		ORDER BY total_tok DESC, actual_cost DESC, uid ASC`, todayStartUTC, now.UTC().Add(time.Second), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []TopUserStat
	for rows.Next() {
		var u TopUserStat
		if err := rows.Scan(
			&u.UserID,
			&u.Label,
			&u.Note,
			&u.Requests,
			&u.InputTokens,
			&u.OutputTokens,
			&u.CacheCreationTokens,
			&u.CacheReadTokens,
			&u.TotalTokens,
			&u.ActualCostUSD,
			&u.AccountCostUSD,
			&u.StandardCostUSD,
		); err != nil {
			return nil, err
		}
		u.Label = strings.TrimSpace(u.Label)
		if u.Label == "" {
			u.Label = "User #" + itoaInt64(u.UserID)
		}
		u.CacheTokens = u.CacheCreationTokens + u.CacheReadTokens
		u.ActualCostUSD = round4f(u.ActualCostUSD)
		u.AccountCostUSD = round4f(u.AccountCostUSD)
		u.StandardCostUSD = round4f(u.StandardCostUSD)
		u.CostUSD = u.ActualCostUSD
		out = append(out, u)
	}
	return out, rows.Err()
}

func round2f(v float64) float64 {
	return math.Round(v*100) / 100
}

func round4f(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func itoaInt64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
