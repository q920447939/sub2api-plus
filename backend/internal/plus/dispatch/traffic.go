package dispatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Agg 一段时间内（分组 × 账号 × 模型）的真实流量汇总
type Agg struct {
	Requests   int64   `json:"requests"` // 成功
	Errors     int64   `json:"errors"`   // 兼容旧口径：account_id > 0 的上游 5xx / 超时 / 连接中断等失败（不含 429、503 无号）
	Limited    int64   `json:"limited"`  // 兼容旧口径：account_id > 0 的上游 429
	TTFTP90    float64 `json:"-"`        // 毫秒（近似：按样本数加权合并）
	TTFTN      int64   `json:"-"`
	TTFTP50    float64 `json:"-"` // 毫秒（健康分用的口径，和渠道状态一致）
	P50N       int64   `json:"-"`
	OutTokens  int64   `json:"-"` // 只统计流式、输出不少于 50 token 的请求（回答太短时「输出 ÷ 用时」没有意义）
	GenMs      int64   `json:"-"`
	TPSN       int64   `json:"-"` // 满足 stream AND output_tokens >= 50 AND duration_ms > COALESCE(first_token_ms, 0) 的真实样本数
	CacheRead  int64   `json:"-"`
	CacheTotal int64   `json:"-"`
	// 失败的请求后来怎样了（对 account_id > 0 都已计在 Errors / Limited 里）：换号救回、回答中途断开；其余是客户看到了报错
	Rescued   int64 `json:"-"`
	Midstream int64 `json:"-"`
	// 诊断新口径：客户有损失败（不含 Rescued/Midstream；包含 account_id=0 的 503 无号拒单）
	ClientErrors  int64 `json:"-"`
	ClientLimited int64 `json:"-"`
	// 多跳尝试失败（解析 upstream_errors JSONB 还原每一跳失败的 account_id > 0，包含 Rescued 记录里的失败跳）
	AttemptErrors  int64 `json:"-"`
	AttemptLimited int64 `json:"-"`
	// 客户有损失败细分类别（供 24h 失败构成和 judge 判定使用）
	AuthFail      int64 `json:"-"`
	Upstream5xx   int64 `json:"-"`
	TimeoutFail   int64 `json:"-"`
	NoAccountFail int64 `json:"-"`
}

// Total 所有请求（成功 + 出错 + 限流，保持兼容口径）
func (a Agg) Total() int64 { return a.Requests + a.Errors + a.Limited }

// Failed 没接住的请求（出错 + 限流，保持兼容口径）
func (a Agg) Failed() int64 { return a.Errors + a.Limited }

// ClientFail 客户有损失败总数（不含已救回、不含中途断流，含 503 无号拒单）
func (a Agg) ClientFail() int64 { return a.ClientErrors + a.ClientLimited }

// ClientTotal 客户请求总数（成功 + 客户有损失败，不双重计入已救回）
func (a Agg) ClientTotal() int64 { return a.Requests + a.ClientFail() }

// AttemptFails 账号尝试失败总数（多跳展开）
func (a Agg) AttemptFails() int64 { return a.AttemptErrors + a.AttemptLimited }

// accountFailed 返回账号级失败数：优先使用多跳展开的 AttemptFails()；
// 若诊断新口径字段全为 0（兼容旧内存单测 Agg{Requests, Errors, Limited} 夹具），回退到 Failed()。
func (a Agg) accountFailed() int64 {
	if a.AttemptErrors == 0 && a.AttemptLimited == 0 &&
		a.ClientErrors == 0 && a.ClientLimited == 0 &&
		a.Rescued == 0 && a.Midstream == 0 {
		return a.Failed()
	}
	return a.AttemptFails()
}

// Add 合并（分位数按样本数加权，近似值）
func (a Agg) Add(b Agg) Agg {
	out := Agg{
		Requests: a.Requests + b.Requests, Errors: a.Errors + b.Errors, Limited: a.Limited + b.Limited,
		TTFTN: a.TTFTN + b.TTFTN, P50N: a.P50N + b.P50N, OutTokens: a.OutTokens + b.OutTokens, GenMs: a.GenMs + b.GenMs,
		TPSN: a.TPSN + b.TPSN, CacheRead: a.CacheRead + b.CacheRead, CacheTotal: a.CacheTotal + b.CacheTotal,
		Rescued: a.Rescued + b.Rescued, Midstream: a.Midstream + b.Midstream,
		ClientErrors: a.ClientErrors + b.ClientErrors, ClientLimited: a.ClientLimited + b.ClientLimited,
		AttemptErrors: a.AttemptErrors + b.AttemptErrors, AttemptLimited: a.AttemptLimited + b.AttemptLimited,
		AuthFail: a.AuthFail + b.AuthFail, Upstream5xx: a.Upstream5xx + b.Upstream5xx,
		TimeoutFail: a.TimeoutFail + b.TimeoutFail, NoAccountFail: a.NoAccountFail + b.NoAccountFail,
	}
	if out.TTFTN > 0 {
		out.TTFTP90 = (a.TTFTP90*float64(a.TTFTN) + b.TTFTP90*float64(b.TTFTN)) / float64(out.TTFTN)
	}
	if out.P50N > 0 {
		out.TTFTP50 = (a.TTFTP50*float64(a.P50N) + b.TTFTP50*float64(b.P50N)) / float64(out.P50N)
	}
	return out
}

// TKey 流量的统计对象
type TKey struct {
	Group   int64
	Account int64
	Model   string
}

// TRow 一个小时桶
type TRow struct {
	Bucket int64 // unix 秒，整点
	TKey
	Agg
}

// TFilter 取数条件（零值 = 不限）
type TFilter struct {
	Account  int64
	Group    int64
	Model    string
	Accounts map[int64]bool
	Groups   map[int64]bool
	Models   map[string]bool
	From     int64 // [From, To)
	To       int64
}

func (f TFilter) match(r *TRow) bool {
	return (f.Account == 0 || r.Account == f.Account) && (f.Group == 0 || r.Group == f.Group) &&
		(f.Model == "" || r.Model == f.Model) && (f.Accounts == nil || f.Accounts[r.Account]) &&
		(f.Groups == nil || f.Groups[r.Group]) && (f.Models == nil || f.Models[r.Model]) &&
		(f.From == 0 || r.Bucket >= f.From) && (f.To == 0 || r.Bucket < f.To)
}

// TrafficSet 最近一个月的小时桶（含当前不满一小时的桶），按账号、分组建了索引
type TrafficSet struct {
	NowAt   time.Time
	Rows    []TRow
	byAcc   map[int64][]int
	byGroup map[int64][]int
}

// NewTrafficSet 由小时桶建索引
func NewTrafficSet(now time.Time, rows []TRow) *TrafficSet {
	t := &TrafficSet{NowAt: now, Rows: rows, byAcc: map[int64][]int{}, byGroup: map[int64][]int{}}
	for i := range rows {
		t.byAcc[rows[i].Account] = append(t.byAcc[rows[i].Account], i)
		t.byGroup[rows[i].Group] = append(t.byGroup[rows[i].Group], i)
	}
	return t
}

// NowBucket 当前（不满一小时的）桶（UTC 整点对齐）
func (t *TrafficSet) NowBucket() int64 { return t.NowAt.UTC().Truncate(time.Hour).Unix() }

// Each 遍历符合条件的桶
func (t *TrafficSet) Each(f TFilter, fn func(r *TRow)) {
	visit := func(i int) {
		if r := &t.Rows[i]; f.match(r) {
			fn(r)
		}
	}
	switch {
	case f.Account != 0:
		for _, i := range t.byAcc[f.Account] {
			visit(i)
		}
	case f.Group != 0:
		for _, i := range t.byGroup[f.Group] {
			visit(i)
		}
	default:
		for i := range t.Rows {
			visit(i)
		}
	}
}

// Sum 合计
func (t *TrafficSet) Sum(f TFilter) Agg {
	var out Agg
	t.Each(f, func(r *TRow) { out = out.Add(r.Agg) })
	return out
}

// ---------- 指标 ----------

// Metric 一个流量指标（账号详情、调整前后对比逐项列出）
type Metric struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Unit   string  `json:"unit"`   // % | s | tok/s
	Better string  `json:"better"` // low | high
	Abs    float64 `json:"-"`      // 前后对比：绝对变化多少才算数（百分点 / 秒）
	Rel    float64 `json:"-"`      // 或相对变化多少才算数
	value  func(a Agg) (float64, bool)
}

// Value 指标值；样本不够算不出时 ok=false
func (m Metric) Value(a Agg) (float64, bool) { return m.value(a) }

func pctOf(n, d int64) (float64, bool) {
	if d <= 0 {
		return 0, false
	}
	return float64(n) * 100 / float64(d), true
}

var metrics = []Metric{
	{Key: "err", Name: "报错率", Unit: "%", Better: "low", Abs: 1, value: func(a Agg) (float64, bool) { return pctOf(a.Errors, a.Total()) }},
	{Key: "r429", Name: "限流率", Unit: "%", Better: "low", Abs: 1, value: func(a Agg) (float64, bool) { return pctOf(a.Limited, a.Total()) }},
	{Key: "ttft", Name: "首字耗时", Unit: "s", Better: "low", Rel: 0.2, value: func(a Agg) (float64, bool) {
		if a.P50N == 0 {
			return 0, false
		}
		return a.TTFTP50 / 1000, true
	}},
	{Key: "tps", Name: "输出速度", Unit: "tok/s", Better: "high", Rel: 0.15, value: func(a Agg) (float64, bool) {
		if a.GenMs <= 0 || a.OutTokens <= 0 {
			return 0, false
		}
		return float64(a.OutTokens) / (float64(a.GenMs) / 1000), true
	}},
	{Key: "cache", Name: "缓存命中率", Unit: "%", Better: "high", Abs: 10, value: func(a Agg) (float64, bool) { return pctOf(a.CacheRead, a.CacheTotal) }},
}

// ---------- 汇总任务：从 usage_logs / ops_error_logs 汇总，写 plus_dispatch_traffic_hourly ----------

// TrafficStore 流量汇总的存取
type TrafficStore interface {
	// Aggregate ignored = 渠道状态里设成「不算失败」的错误类别
	Aggregate(ctx context.Context, from, to time.Time, hourly bool, ignored []string) (map[TKey]map[int64]Agg, error)
	SaveHourly(ctx context.Context, from, to time.Time, rows map[TKey]map[int64]Agg) error
	LoadHourly(ctx context.Context, from time.Time, groupID int64) (map[TKey]map[int64]Agg, error)
	PruneHourly(ctx context.Context, before time.Time) error
	// LoadBasis / SaveBasis 小时桶是按哪套口径算的（存在库里，重启后不用为了保险重算）
	LoadBasis(ctx context.Context) (string, bool, error)
	SaveBasis(ctx context.Context, basis string) error
	// SourceSince 原始日志（成功明细和失败记录）都还在的最早时间；零值表示没有数据
	SourceSince(ctx context.Context) (time.Time, error)
}

// SQLTraffic 原生 SQL 实现
type SQLTraffic struct{ DB *sql.DB }

var _ TrafficStore = SQLTraffic{}

// 模型口径：用户请求的模型名（requested_model，旧数据回退 model），和计划里选的模型一致。
// 错误口径：纳入 upstream / network / account_auth 及 503 无号拒单 / cyber_policy，排除用户侧业务限制。
const trafficSQL = `
WITH s AS (
  SELECT %[1]s AS b, group_id, account_id, COALESCE(NULLIF(requested_model, ''), model) AS model,
         COUNT(*) AS n,
         percentile_cont(0.9) WITHIN GROUP (ORDER BY first_token_ms) FILTER (WHERE stream AND first_token_ms IS NOT NULL) AS p90,
         COUNT(*) FILTER (WHERE stream AND first_token_ms IS NOT NULL) AS tn,
         percentile_cont(0.5) WITHIN GROUP (ORDER BY first_token_ms) FILTER (WHERE stream AND first_token_ms IS NOT NULL) AS p50,
         COALESCE(SUM(output_tokens) FILTER (WHERE stream AND output_tokens >= 50 AND duration_ms > COALESCE(first_token_ms, 0)), 0) AS ot,
         COALESCE(SUM(duration_ms - COALESCE(first_token_ms, 0)) FILTER (WHERE stream AND output_tokens >= 50 AND duration_ms > COALESCE(first_token_ms, 0)), 0) AS gm,
         COUNT(*) FILTER (WHERE stream AND output_tokens >= 50 AND duration_ms > COALESCE(first_token_ms, 0)) AS tps_n,
         COALESCE(SUM(cache_read_tokens), 0) AS cr,
         COALESCE(SUM(input_tokens + cache_read_tokens + cache_creation_tokens), 0) AS ct
  FROM usage_logs
  WHERE created_at >= $1 AND created_at < $2 AND group_id IS NOT NULL AND account_id > 0
  GROUP BY 1, 2, 3, 4
)
SELECT b, group_id, account_id, model, n, COALESCE(p90, 0), tn, COALESCE(p50, 0), ot, gm, tps_n, cr, ct FROM s`

// opsErrFilterSQL 与 channelstatus/exclusion.go 对齐的用户侧排除 + 平台/上游错误纳入条件（含 503 无号、account_auth、cyber_policy）
const opsErrFilterSQL = `
  o.group_id IS NOT NULL
  AND NOT COALESCE(o.is_count_tokens, FALSE)
  AND COALESCE(o.error_owner, '') <> 'client'
  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%not supported by any configured account%'
  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%pricing restriction%'
  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%does not support the requested model%'
  AND (
    NOT COALESCE(o.is_business_limited, FALSE)
    OR COALESCE(o.status_code, 0) = 503
    OR COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) = 503
    OR o.error_type = 'cyber_policy'
    OR o.error_phase IN ('upstream', 'network', 'account_auth')
  )
  AND (
    o.error_phase IN ('upstream', 'network', 'account_auth')
    OR COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) >= 500
    OR COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) = 429
    OR COALESCE(o.status_code, 0) = 503
    OR o.error_type = 'cyber_policy'
  )`

// trafficErrSQLHead 平台/上游侧失败，一条一行：在 Go 里按 V2 分类器过滤与多跳展开
const trafficErrSQLHead = `
SELECT %[1]s AS b, o.group_id, COALESCE(o.account_id, 0),
       COALESCE(NULLIF(o.requested_model, ''), NULLIF(o.model, ''), '') AS model,
       COALESCE(o.status_code, 0), COALESCE(o.upstream_status_code, 0),
       COALESCE(o.error_type, ''), COALESCE(o.error_owner, ''), COALESCE(o.error_source, ''),
       COALESCE(o.error_phase, ''),
       left(CONCAT_WS(' ', NULLIF(o.error_message, ''), NULLIF(o.upstream_error_message, ''), NULLIF(o.upstream_error_detail, ''), NULLIF(o.error_body, '')), 4000),
       COALESCE(o.upstream_error_message, ''), COALESCE(o.error_message, ''),
       COALESCE(o.upstream_errors, '[]'::jsonb)::text
FROM ops_error_logs o
WHERE o.created_at >= $1 AND o.created_at < $2 AND `

type opsErrRow struct {
	Bucket             time.Time
	GroupID            int64
	AccountID          int64
	Model              string
	StatusCode         int
	UpstreamStatusCode int
	ErrorType          string
	ErrorOwner         string
	ErrorSource        string
	ErrorPhase         string
	Message            string
	UpstreamErrMsg     string
	ErrorMsg           string
	UpstreamErrorsRaw  string
}

type upstreamHop struct {
	AccountID          int64  `json:"account_id"`
	UpstreamStatusCode int    `json:"upstream_status_code"`
	Kind               string `json:"kind"`
	Stage              string `json:"stage"`
	Scope              string `json:"scope"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	Detail             string `json:"detail"`
	Code               string `json:"code"`
	Type               string `json:"type"`
}

type hopOutcome struct {
	AccountID int64
	Agg       Agg
	Status    int
	Kind      string
	Scope     string
	Message   string
	Code      string
	Type      string
}

type classifiedOpsErr struct {
	Kept         bool
	CatV2        string
	ClientAccID  int64
	ClientAgg    Agg
	IsClientFail bool
	Hops         []hopOutcome
}

func effectiveStatusCode(statusCode, upstreamStatusCode int) int {
	if upstreamStatusCode != 0 {
		return upstreamStatusCode
	}
	return statusCode
}

func parseUpstreamHops(raw string) []upstreamHop {
	s := strings.TrimSpace(raw)
	if s == "" || s == "[]" || s == "null" {
		return nil
	}
	var hops []upstreamHop
	if err := json.Unmarshal([]byte(s), &hops); err != nil {
		return nil
	}
	out := make([]upstreamHop, 0, len(hops))
	for _, h := range hops {
		if h.AccountID <= 0 {
			continue
		}
		sc := strings.ToLower(strings.TrimSpace(h.Scope))
		if sc == "request" || sc == "provider" {
			continue
		}
		out = append(out, h)
	}
	return out
}

func firstNonEmptyStr(ss ...string) string {
	for _, s := range ss {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return ""
}

func classifyOpsErrRow(row opsErrRow, ignored map[string]bool) classifiedOpsErr {
	in := service.ChannelMonitorV2ErrorInput{
		ErrorType:          row.ErrorType,
		ErrorOwner:         row.ErrorOwner,
		ErrorSource:        row.ErrorSource,
		StatusCode:         row.StatusCode,
		UpstreamStatusCode: row.UpstreamStatusCode,
		Message:            row.Message,
	}
	catV2 := service.ClassifyChannelMonitorV2Error(in)
	effStatus := effectiveStatusCode(row.StatusCode, row.UpstreamStatusCode)
	errType := strings.ToLower(strings.TrimSpace(row.ErrorType))
	errPhase := strings.ToLower(strings.TrimSpace(row.ErrorPhase))

	if ignored[catV2] && !(catV2 == "account_pool_unavailable" && effStatus == 503) && errType != "cyber_policy" {
		return classifiedOpsErr{}
	}

	groupAccID := row.AccountID
	if groupAccID < 0 {
		groupAccID = 0
	}
	isRecovered := strings.HasPrefix(strings.TrimSpace(row.Message), "Recovered")

	res := classifiedOpsErr{
		Kept:        true,
		CatV2:       catV2,
		ClientAccID: groupAccID,
	}

	// 严格按 §4.2 优先级判定：
	// 1. ClientFail (cyber_policy OR status_code >= 400) 在 Rescued / Midstream 之前判定
	switch {
	case errType == "cyber_policy" || row.StatusCode >= 400:
		res.IsClientFail = true
		isNoAccount503 := row.StatusCode == 503 && (groupAccID == 0 || errPhase == "routing" || catV2 == "account_pool_unavailable")
		if !isNoAccount503 && effStatus == 429 {
			res.ClientAgg.ClientLimited = 1
			if groupAccID > 0 {
				res.ClientAgg.Limited = 1
			}
		} else {
			res.ClientAgg.ClientErrors = 1
			if groupAccID > 0 {
				res.ClientAgg.Errors = 1
			}
		}
		switch {
		case isNoAccount503:
			res.ClientAgg.NoAccountFail = 1
		case effStatus == 429:
			// 已计入 ClientLimited
		case errPhase == "account_auth" || effStatus == 401 || effStatus == 402 || effStatus == 403 ||
			catV2 == "authentication" || catV2 == "quota_or_balance" || catV2 == "upstream_forbidden":
			res.ClientAgg.AuthFail = 1
		case errPhase == "network" || catV2 == "timeout" || catV2 == "transport_or_stream":
			res.ClientAgg.TimeoutFail = 1
		case effStatus >= 500 || catV2 == "upstream_5xx":
			res.ClientAgg.Upstream5xx = 1
		}
	case row.StatusCode > 0 && row.StatusCode < 400 && isRecovered:
		res.ClientAgg.Rescued = 1
		if groupAccID > 0 {
			if effStatus == 429 {
				res.ClientAgg.Limited = 1
			} else {
				res.ClientAgg.Errors = 1
			}
		}
	case row.StatusCode > 0 && row.StatusCode < 400:
		res.ClientAgg.Midstream = 1
		if groupAccID > 0 {
			if effStatus == 429 {
				res.ClientAgg.Limited = 1
			} else {
				res.ClientAgg.Errors = 1
			}
		}
	}

	// §4.3 多跳 upstream_errors 展开（同时适用于 ClientFail 与 Rescued）
	validHops := parseUpstreamHops(row.UpstreamErrorsRaw)
	if len(validHops) > 0 {
		res.Hops = make([]hopOutcome, 0, len(validHops))
		for _, h := range validHops {
			hopStatus := h.UpstreamStatusCode
			if hopStatus == 0 && (len(validHops) == 1 || strings.ToLower(strings.TrimSpace(h.Stage)) != "account_auth") {
				hopStatus = effStatus
			}
			var ha Agg
			if hopStatus == 429 {
				ha.AttemptLimited = 1
			} else {
				ha.AttemptErrors = 1
			}
			res.Hops = append(res.Hops, hopOutcome{
				AccountID: h.AccountID,
				Agg:       ha,
				Status:    hopStatus,
				Kind:      h.Kind,
				Scope:     h.Scope,
				Message:   firstNonEmptyStr(h.Message, h.Reason, h.Detail, row.UpstreamErrMsg, row.ErrorMsg, row.Message),
				Code:      h.Code,
				Type:      h.Type,
			})
		}
	} else if groupAccID > 0 {
		var ha Agg
		if effStatus == 429 {
			ha.AttemptLimited = 1
		} else {
			ha.AttemptErrors = 1
		}
		res.Hops = []hopOutcome{{
			AccountID: groupAccID,
			Agg:       ha,
			Status:    effStatus,
			Message:   firstNonEmptyStr(row.UpstreamErrMsg, row.ErrorMsg, row.Message),
		}}
	}

	return res
}

func (t SQLTraffic) Aggregate(ctx context.Context, from, to time.Time, hourly bool, ignored []string) (map[TKey]map[int64]Agg, error) {
	bucket := "date_trunc('hour', created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'"
	errBucket := "date_trunc('hour', o.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'"
	if !hourly {
		bucket = "$1::timestamptz"
		errBucket = "$1::timestamptz"
	}
	out := map[TKey]map[int64]Agg{}
	add := func(b time.Time, k TKey, a Agg) {
		ts := b.Unix()
		if hourly {
			ts = b.UTC().Truncate(time.Hour).Unix()
		}
		m := out[k]
		if m == nil {
			m = map[int64]Agg{}
			out[k] = m
		}
		m[ts] = m[ts].Add(a)
	}
	rows, err := t.DB.QueryContext(ctx, fmt.Sprintf(trafficSQL, bucket), from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			b time.Time
			k TKey
			a Agg
		)
		if err := rows.Scan(&b, &k.Group, &k.Account, &k.Model, &a.Requests, &a.TTFTP90, &a.TTFTN,
			&a.TTFTP50, &a.OutTokens, &a.GenMs, &a.TPSN, &a.CacheRead, &a.CacheTotal); err != nil {
			return nil, err
		}
		a.P50N = a.TTFTN
		add(b, k, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	skip := map[string]bool{}
	for _, c := range ignored {
		skip[c] = true
	}
	erows, err := t.DB.QueryContext(ctx, fmt.Sprintf(trafficErrSQLHead, errBucket)+opsErrFilterSQL, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = erows.Close() }()
	for erows.Next() {
		var r opsErrRow
		if err := erows.Scan(&r.Bucket, &r.GroupID, &r.AccountID, &r.Model, &r.StatusCode, &r.UpstreamStatusCode,
			&r.ErrorType, &r.ErrorOwner, &r.ErrorSource, &r.ErrorPhase, &r.Message,
			&r.UpstreamErrMsg, &r.ErrorMsg, &r.UpstreamErrorsRaw); err != nil {
			return nil, err
		}
		cl := classifyOpsErrRow(r, skip)
		if !cl.Kept {
			continue
		}
		if cl.ClientAgg != (Agg{}) {
			add(r.Bucket, TKey{Group: r.GroupID, Account: cl.ClientAccID, Model: r.Model}, cl.ClientAgg)
		}
		for _, h := range cl.Hops {
			add(r.Bucket, TKey{Group: r.GroupID, Account: h.AccountID, Model: r.Model}, h.Agg)
		}
	}
	return out, erows.Err()
}

func (t SQLTraffic) SaveHourly(ctx context.Context, from, to time.Time, data map[TKey]map[int64]Agg) error {
	from = from.UTC().Truncate(time.Hour)
	to = to.UTC()
	tx, err := t.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM plus_dispatch_traffic_hourly WHERE bucket >= $1 AND bucket < $2`, from, to); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO plus_dispatch_traffic_hourly
		(bucket, group_id, account_id, model, requests, errors, limited, ttft_p90, ttft_n, out_tokens, gen_ms, cache_read, cache_total,
		 ttft_p50, p50_n, rescued, midstream, tps_n, client_errors, client_limited, attempt_errors, attempt_limited,
		 auth_fail, upstream_5xx, timeout_fail, no_account_fail)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26)
		ON CONFLICT (bucket, group_id, account_id, model) DO UPDATE SET
		  requests = EXCLUDED.requests, errors = EXCLUDED.errors, limited = EXCLUDED.limited,
		  ttft_p90 = EXCLUDED.ttft_p90, ttft_n = EXCLUDED.ttft_n, out_tokens = EXCLUDED.out_tokens,
		  gen_ms = EXCLUDED.gen_ms, cache_read = EXCLUDED.cache_read, cache_total = EXCLUDED.cache_total,
		  ttft_p50 = EXCLUDED.ttft_p50, p50_n = EXCLUDED.p50_n, rescued = EXCLUDED.rescued, midstream = EXCLUDED.midstream,
		  tps_n = EXCLUDED.tps_n, client_errors = EXCLUDED.client_errors, client_limited = EXCLUDED.client_limited,
		  attempt_errors = EXCLUDED.attempt_errors, attempt_limited = EXCLUDED.attempt_limited,
		  auth_fail = EXCLUDED.auth_fail, upstream_5xx = EXCLUDED.upstream_5xx,
		  timeout_fail = EXCLUDED.timeout_fail, no_account_fail = EXCLUDED.no_account_fail`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for k, m := range data {
		for b, a := range m {
			var p90, p50 any
			if a.TTFTN > 0 {
				p90 = a.TTFTP90
			}
			if a.P50N > 0 {
				p50 = a.TTFTP50
			}
			bucketUTC := time.Unix(b, 0).UTC().Truncate(time.Hour)
			if _, err := stmt.ExecContext(ctx, bucketUTC, k.Group, k.Account, k.Model, a.Requests, a.Errors, a.Limited,
				p90, a.TTFTN, a.OutTokens, a.GenMs, a.CacheRead, a.CacheTotal, p50, a.P50N, a.Rescued, a.Midstream,
				a.TPSN, a.ClientErrors, a.ClientLimited, a.AttemptErrors, a.AttemptLimited,
				a.AuthFail, a.Upstream5xx, a.TimeoutFail, a.NoAccountFail); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (t SQLTraffic) LoadHourly(ctx context.Context, from time.Time, groupID int64) (map[TKey]map[int64]Agg, error) {
	q := `SELECT bucket, group_id, account_id, model, requests, errors, limited, COALESCE(ttft_p90, 0), ttft_n,
	             out_tokens, gen_ms, cache_read, cache_total, COALESCE(ttft_p50, 0), p50_n, rescued, midstream,
	             tps_n, client_errors, client_limited, attempt_errors, attempt_limited,
	             auth_fail, upstream_5xx, timeout_fail, no_account_fail
	      FROM plus_dispatch_traffic_hourly WHERE bucket >= $1`
	args := []any{from.UTC().Truncate(time.Hour)}
	if groupID > 0 {
		q += ` AND group_id = $2`
		args = append(args, groupID)
	}
	rows, err := t.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[TKey]map[int64]Agg{}
	for rows.Next() {
		var (
			b time.Time
			k TKey
			a Agg
		)
		if err := rows.Scan(&b, &k.Group, &k.Account, &k.Model, &a.Requests, &a.Errors, &a.Limited, &a.TTFTP90, &a.TTFTN,
			&a.OutTokens, &a.GenMs, &a.CacheRead, &a.CacheTotal, &a.TTFTP50, &a.P50N, &a.Rescued, &a.Midstream,
			&a.TPSN, &a.ClientErrors, &a.ClientLimited, &a.AttemptErrors, &a.AttemptLimited,
			&a.AuthFail, &a.Upstream5xx, &a.TimeoutFail, &a.NoAccountFail); err != nil {
			return nil, err
		}
		m := out[k]
		if m == nil {
			m = map[int64]Agg{}
			out[k] = m
		}
		m[b.UTC().Truncate(time.Hour).Unix()] = a
	}
	return out, rows.Err()
}

func (t SQLTraffic) PruneHourly(ctx context.Context, before time.Time) error {
	_, err := t.DB.ExecContext(ctx, `DELETE FROM plus_dispatch_traffic_hourly WHERE bucket < $1`, before)
	return err
}

// TrafficLoader 汇总 + 读取（口径变了时回填）
type TrafficLoader struct {
	Store TrafficStore
	// Ignored 当前「不算失败」的错误类别（和健康分同一套规则）。变了以后按新口径回填
	Ignored func(ctx context.Context) []string
	started bool        // 进程里第一次 Refresh 做完了
	applied string      // 小时桶现在是按哪套口径算的（启动时从库里读）
	known   bool        // applied 有没有读到
	ready   atomic.Bool // 启动后的第一次刷新做完了（自动权重要等它）
}

// Ready 启动后的第一次刷新做完了没有
func (l *TrafficLoader) Ready() bool { return l.ready.Load() }

const (
	trafficBackfill  = 8 * 24 * time.Hour  // 口径变了时最多重算多久
	trafficWindow    = 31 * 24 * time.Hour // 页面最多看多久（按天的状态条 30 天）
	trafficRetention = 35 * 24 * time.Hour
	// trafficBasisVersion 汇总方式的版本：改了 Aggregate 的口径或加了列，就把它加一，下次启动按新口径回填
	trafficBasisVersion = "3"
)

// trafficBasis 口径 = 汇总方式版本 + 不算失败的错误类别
func trafficBasis(ignored []string) string {
	sorted := append([]string(nil), ignored...)
	sort.Strings(sorted)
	return trafficBasisVersion + "|" + strings.Join(sorted, ",")
}

// backfillFrom 回填从哪个小时开始：最多往前 trafficBackfill，但不早于原始日志都还在的第一个完整小时。
// 原始日志（请求明细保留天数可以设得很短）已经删掉的小时不重算：重算会把成功数算成 0、页面上那几天变成全失败，
// 不如保留当时算好的值。
func backfillFrom(now, since time.Time) time.Time {
	nowUTC := now.UTC()
	from := nowUTC.Truncate(time.Hour).Add(-trafficBackfill)
	if since.IsZero() {
		return from
	}
	sinceUTC := since.UTC()
	first := sinceUTC.Truncate(time.Hour)
	if first.Before(sinceUTC) {
		first = first.Add(time.Hour) // since 所在的小时可能只剩一部分
	}
	if first.After(from) {
		from = first
	}
	if latest := nowUTC.Truncate(time.Hour).Add(-time.Hour); from.After(latest) {
		from = latest
	}
	return from
}

// Refresh 重算最近两个小时的小时桶（含当前小时）；口径变了（或库里没记过口径）时回填，范围见 backfillFrom
func (l *TrafficLoader) Refresh(ctx context.Context, now time.Time) error {
	nowUTC := now.UTC()
	var ignored []string
	if l.Ignored != nil {
		ignored = l.Ignored(ctx)
	}
	basis := trafficBasis(ignored)
	if !l.started && !l.known {
		stored, ok, err := l.Store.LoadBasis(ctx)
		if err != nil {
			log.Printf("[plus.dispatch] 读取流量口径失败，按口径未知处理: %v", err)
		}
		l.applied, l.known = stored, ok && err == nil
	}
	from := nowUTC.Truncate(time.Hour).Add(-time.Hour)
	if !l.known || basis != l.applied {
		since, err := l.Store.SourceSince(ctx)
		if err != nil {
			return err
		}
		from = backfillFrom(nowUTC, since)
		log.Printf("[plus.dispatch] 流量口径变了（或第一次记录），从 %s 起按新口径重算", from.Format("2006-01-02 15:04"))
	}
	to := nowUTC.Truncate(time.Hour).Add(time.Hour)
	// 回填按天分段，避免一次扫太多
	for start := from; start.Before(to); start = start.Add(24 * time.Hour) {
		end := start.Add(24 * time.Hour)
		if end.After(to) {
			end = to
		}
		data, err := l.Store.Aggregate(ctx, start, end, true, ignored)
		if err != nil {
			return err
		}
		if err := l.Store.SaveHourly(ctx, start, end, data); err != nil {
			return err
		}
	}
	if !l.known || basis != l.applied {
		if err := l.Store.SaveBasis(ctx, basis); err != nil {
			log.Printf("[plus.dispatch] 保存流量口径失败（下次启动会再回填一次）: %v", err)
		} else {
			l.applied, l.known = basis, true
		}
	}
	l.ready.Store(true)
	if !l.started {
		l.started = true
		if err := l.Store.PruneHourly(ctx, nowUTC.Add(-trafficRetention)); err != nil {
			log.Printf("[plus.dispatch] prune traffic: %v", err)
		}
	}
	return nil
}

// Load 读最近一个月的小时桶
func (l *TrafficLoader) Load(ctx context.Context, now time.Time) (*TrafficSet, error) {
	h, err := l.Store.LoadHourly(ctx, now.UTC().Truncate(time.Hour).Add(-trafficWindow), 0)
	if err != nil {
		return nil, err
	}
	rows := make([]TRow, 0, 4096)
	for k, m := range h {
		for b, a := range m {
			rows = append(rows, TRow{Bucket: b, TKey: k, Agg: a})
		}
	}
	return NewTrafficSet(now, rows), nil
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
