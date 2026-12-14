// Package channelstatus — [plus] 排除用户侧业务限制错误。
//
// 上游 V2 错误分类把「Insufficient account balance」等用户侧 403 归为 upstream_forbidden，
// 余额为 0 的用户反复调用就会把分组错误率拉到很高，而运维监控 SLA 按 is_business_limited
// 把它们排除了。这里与 SLA 口径对齐：用户侧（error_owner=client）的业务限制错误从请求数和
// 错误数中一并扣除；平台侧（无可用账号、分组不支持模型等）仍计为失败。
//
//   - ExcludedCounter（Strategy）：按分组 + 桶统计要扣除的错误数；
//   - ExclusionSource（Decorator）：包装任意 SignalSource 做扣除，开关来自配置；
//   - ExcludedProducer：后台按小时汇总 ops_error_logs，供历史条使用（原始表太大，不能每次全扫）。
package channelstatus

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/lib/pq"
)

// userSideErrorFilterCore 按「原因」识别用户侧错误（作用于去重后的 dedup 行 o），而不是只看 is_business_limited 标记：
//   - 归属客户端、且是业务限制或 4xx 的错误（余额/订阅不足、图片未开通、参数错误、
//     上下文超限、客户端取消、鉴权失败等）；
//   - 平台归属但原因明确是「模型不在本分组提供」（404 未配置 / 503 渠道定价限制）
//     或内容安全拦截（含 HTTP 200 流式拦截 error_type = 'cyber_policy'）的错误。
//
// 平台侧的真故障仍然计入：账号全部冷却（Service temporarily unavailable）、
// 上游 5xx/403、超时、流中断、限流。这些同样是 is_business_limited=true 的
// 「无可用账号」类错误，只按标记排除会把真实宕机一起吞掉。
const userSideErrorFilterCore = `(
		(o.error_owner = 'client' AND (o.is_business_limited OR o.status_code BETWEEN 400 AND 499))
		OR lower(o.error_message) LIKE '%not supported by any configured account%'
		OR lower(o.error_message) LIKE '%pricing restriction%'
		OR lower(o.error_message) LIKE '%does not support the requested model%'
		OR o.error_type = 'cyber_policy'
		OR lower(o.error_message) LIKE '%cyber_policy%'
		OR lower(o.error_message) LIKE '%content policy%'
	)`

// v2ErrorCategoryCaseSQL 与上游 channel_monitor_v2_aggregation.go:286-302 完全一致的 V2 分类 CASE（作用于 dedup 行）
const v2ErrorCategoryCaseSQL = `CASE
		WHEN error_type = 'cyber_policy' OR text LIKE ANY(ARRAY['%content policy%','%content_policy%','%safety policy%','%moderation%','%blocked keyword%']) THEN 'content_policy'
		WHEN status_code = 401 OR upstream_status_code = 401 OR text LIKE ANY(ARRAY['%unauthorized%','%invalid api key%','%invalid_api_key%','%authentication%','%api_key_disabled%']) THEN 'authentication'
		WHEN text LIKE ANY(ARRAY['%context window%','%context length%','%maximum prompt length%','%too many tokens%','%max_tokens%']) THEN 'context_limit'
		WHEN text LIKE ANY(ARRAY['%failed to deserialize%','%missing required parameter%','%invalid request%','%invalid_request%','%tool_choice%']) THEN 'invalid_request'
		WHEN text LIKE ANY(ARRAY['%does not support the requested model%','%not supported by any configured account%','%model not supported%','%unsupported model%']) THEN 'model_unsupported'
		WHEN text LIKE ANY(ARRAY['%group not allowed%','%group_not_allowed%','%group access%']) THEN 'group_access'
		WHEN text LIKE ANY(ARRAY['%run out of credits%','%insufficient balance%','%insufficient quota%','%subscription%','%quota exceeded%','%billing hard limit%']) THEN 'quota_or_balance'
		WHEN text LIKE ANY(ARRAY['%no available accounts%','%no healthy account%','%no healthy upstream account%','%failover budget exhausted%','%account pool%']) THEN 'account_pool_unavailable'
		WHEN status_code = 429 OR upstream_status_code = 429 OR text LIKE ANY(ARRAY['%rate limit%','%rate_limit%','%high demand%','%overloaded%','%concurrency limit%','%capacity%']) THEN 'rate_or_capacity'
		WHEN status_code IN (408,504) OR text LIKE ANY(ARRAY['%timeout%','%deadline exceeded%','%error code: 524%','%gateway time-out%','%gateway timeout%']) THEN 'timeout'
		WHEN text LIKE ANY(ARRAY['%transport%','%stream_read_error%','%connection reset%','%connection refused%','%tls%','%http2%','%missing terminal event%','%unexpected eof%']) THEN 'transport_or_stream'
		WHEN status_code = 403 OR upstream_status_code = 403 THEN 'upstream_forbidden'
		WHEN status_code = 404 OR upstream_status_code = 404 THEN 'not_found'
		WHEN status_code = 499 OR text LIKE ANY(ARRAY['%client cancelled%','%client canceled%','%context canceled%']) THEN 'client_cancelled'
		WHEN upstream_status_code >= 500 OR (error_owner = 'provider' AND status_code >= 500) THEN 'upstream_5xx'
		WHEN status_code >= 500 OR error_type = 'internal' OR error_owner = 'system' THEN 'internal'
		ELSE 'other'
	END`

func dedupAndClassifyCTE(groupFilter, startParam, endParam string) string {
	return `WITH dedup AS (
		SELECT DISTINCT ON (COALESCE(NULLIF(o.request_id, ''), 'error:' || o.id::text))
			o.group_id,
			o.created_at,
			COALESCE(o.error_type, '') AS error_type,
			COALESCE(o.error_owner, '') AS error_owner,
			COALESCE(o.error_source, '') AS error_source,
			COALESCE(o.status_code, 0) AS status_code,
			COALESCE(o.upstream_status_code, 0) AS upstream_status_code,
			COALESCE(o.is_business_limited, FALSE) AS is_business_limited,
			COALESCE(o.error_message, '') AS error_message,
			lower(CONCAT_WS(' ', o.error_type, o.error_source, o.error_message, o.upstream_error_message, o.upstream_error_detail, o.error_body)) AS text
		FROM ops_error_logs o
		WHERE o.created_at >= ` + startParam + ` AND o.created_at < ` + endParam + `
		  AND o.group_id IS NOT NULL` + groupFilter + `
		  AND NOT COALESCE(o.is_count_tokens, FALSE)
		  AND (COALESCE(o.status_code, 0) >= 400 OR o.error_type = 'cyber_policy')
		ORDER BY COALESCE(NULLIF(o.request_id, ''), 'error:' || o.id::text), o.created_at DESC, o.id DESC
	), classified AS (
		SELECT group_id, created_at, ` + v2ErrorCategoryCaseSQL + ` AS error_category
		FROM dedup o
		WHERE ` + userSideErrorFilterCore + `
	)`
}

const utcOrigin = `TIMESTAMPTZ '1970-01-01 00:00:00+00'`

// ExcludedCounter 返回 map[groupID]map[桶起点 unix 秒]应扣除的错误数；分桶规则与 SignalSource 相同
type ExcludedCounter interface {
	Count(ctx context.Context, groupIDs []int64, start, end time.Time, bucket time.Duration) (map[int64]map[int64]int64, error)
}

// DBExcludedCounter 桶小于 1 小时（当前状态判定窗口）直接查 ops_error_logs；
// 否则按游标 id=2 水位分段读取 plus_channel_status_excluded_cat_1h（[catWatermark, end)）与
// plus_channel_status_excluded_1h（[start, catWatermark)），保证回填期间零黑窗。
type DBExcludedCounter struct{ db *sql.DB }

func NewDBExcludedCounter(db *sql.DB) *DBExcludedCounter { return &DBExcludedCounter{db: db} }

var (
	_ ExcludedCounter         = (*DBExcludedCounter)(nil)
	_ DetailedExcludedCounter = (*DBExcludedCounter)(nil)
)

func (c *DBExcludedCounter) Count(ctx context.Context, groupIDs []int64, start, end time.Time, bucket time.Duration) (map[int64]map[int64]int64, error) {
	detailed, err := c.CountDetailed(ctx, groupIDs, start, end, bucket, nil)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]map[int64]int64, len(detailed))
	for g, buckets := range detailed {
		m := make(map[int64]int64, len(buckets))
		for b, cnt := range buckets {
			m[b] = cnt.Total
		}
		out[g] = m
	}
	return out, nil
}

func (c *DBExcludedCounter) CountDetailed(ctx context.Context, groupIDs []int64, start, end time.Time, bucket time.Duration, ignored []string) (map[int64]map[int64]ExcludedCounts, error) {
	out := map[int64]map[int64]ExcludedCounts{}
	if len(groupIDs) == 0 || !end.After(start) || bucket <= 0 {
		return out, nil
	}
	if ignored == nil {
		ignored = []string{}
	}
	interval := fmt.Sprintf("%d seconds", int64(bucket/time.Second))
	startUTC := start.UTC()
	endUTC := end.UTC()

	addCount := func(g int64, b time.Time, total, overlap int64) {
		if out[g] == nil {
			out[g] = map[int64]ExcludedCounts{}
		}
		cur := out[g][b.Unix()]
		cur.Total += total
		cur.IgnoredOverlap += overlap
		out[g][b.Unix()] = cur
	}

	if bucket < time.Hour {
		q := dedupAndClassifyCTE(` AND o.group_id = ANY($3)`, `$4`, `$5`) + `
			SELECT group_id, date_bin($1::interval, created_at, $2::timestamptz),
			       COUNT(*), COUNT(*) FILTER (WHERE error_category = ANY($6))
			FROM classified
			GROUP BY 1, 2`
		rows, err := c.db.QueryContext(ctx, q, interval, startUTC, pq.Array(groupIDs), startUTC, endUTC, pq.Array(ignored))
		if err != nil {
			return nil, fmt.Errorf("channelstatus: load excluded errors: %w", err)
		}
		err = scanRows(rows, func() error {
			var (
				g              int64
				b              time.Time
				total, overlap int64
			)
			if err := rows.Scan(&g, &b, &total, &overlap); err != nil {
				return err
			}
			addCount(g, b, total, overlap)
			return nil
		})
		return out, err
	}

	var backfillBefore sql.NullTime
	err := c.db.QueryRowContext(ctx, `SELECT backfill_before FROM plus_channel_status_excluded_cursor WHERE id = 2`).Scan(&backfillBefore)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("channelstatus: load excluded cat cursor: %w", err)
	}

	queryLegacy := func(qStart, qEnd time.Time) error {
		rows, err := c.db.QueryContext(ctx, `SELECT t.group_id, date_bin($1::interval, t.bucket_start, $2::timestamptz), SUM(t.error_requests)
			FROM plus_channel_status_excluded_1h t
			WHERE t.bucket_start >= $4 AND t.bucket_start < $5 AND t.group_id = ANY($3)
			GROUP BY 1, 2`, interval, startUTC, pq.Array(groupIDs), qStart, qEnd)
		if err != nil {
			return fmt.Errorf("channelstatus: load excluded errors: %w", err)
		}
		return scanRows(rows, func() error {
			var (
				g     int64
				b     time.Time
				total int64
			)
			if err := rows.Scan(&g, &b, &total); err != nil {
				return err
			}
			addCount(g, b, total, 0)
			return nil
		})
	}

	if errors.Is(err, sql.ErrNoRows) || !backfillBefore.Valid {
		if err := queryLegacy(startUTC, endUTC); err != nil {
			return nil, err
		}
		return out, nil
	}

	catWatermark := backfillBefore.Time.UTC()
	if endUTC.After(catWatermark) {
		catStart := startUTC
		if catWatermark.After(catStart) {
			catStart = catWatermark
		}
		rows, err := c.db.QueryContext(ctx, `SELECT t.group_id, date_bin($1::interval, t.bucket_start, $2::timestamptz),
				SUM(t.error_requests),
				COALESCE(SUM(t.error_requests) FILTER (WHERE t.error_category = ANY($6)), 0)
			FROM plus_channel_status_excluded_cat_1h t
			WHERE t.bucket_start >= $4 AND t.bucket_start < $5 AND t.group_id = ANY($3)
			GROUP BY 1, 2`, interval, startUTC, pq.Array(groupIDs), catStart, endUTC, pq.Array(ignored))
		if err != nil {
			return nil, fmt.Errorf("channelstatus: load excluded cat errors: %w", err)
		}
		if err := scanRows(rows, func() error {
			var (
				g              int64
				b              time.Time
				total, overlap int64
			)
			if err := rows.Scan(&g, &b, &total, &overlap); err != nil {
				return err
			}
			addCount(g, b, total, overlap)
			return nil
		}); err != nil {
			return nil, err
		}
	}

	if startUTC.Before(catWatermark) {
		legacyEnd := endUTC
		if catWatermark.Before(legacyEnd) {
			legacyEnd = catWatermark
		}
		if err := queryLegacy(startUTC, legacyEnd); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ExclusionEnabledFunc 是否启用排除（按次读取配置）
type ExclusionEnabledFunc func(ctx context.Context) bool

// ExclusionSource 装饰器：从内层信号中扣除用户侧业务限制错误
type ExclusionSource struct {
	inner   SignalSource
	counter ExcludedCounter
	enabled ExclusionEnabledFunc
	ignored IgnoredCategoriesFunc
}

func NewExclusionSource(inner SignalSource, counter ExcludedCounter, enabled ExclusionEnabledFunc) *ExclusionSource {
	return &ExclusionSource{inner: inner, counter: counter, enabled: enabled}
}

// WithIgnored 注入当前忽略的错误分类读取函数，避免与 PassiveSource 对重叠错误做双重扣减
func (s *ExclusionSource) WithIgnored(ignored IgnoredCategoriesFunc) *ExclusionSource {
	s.ignored = ignored
	return s
}

var _ SignalSource = (*ExclusionSource)(nil)

func (s *ExclusionSource) Fetch(ctx context.Context, groupIDs []int64, start, end time.Time, bucket time.Duration) (map[int64]map[int64]Signal, error) {
	out, err := s.inner.Fetch(ctx, groupIDs, start, end, bucket)
	if err != nil || s.enabled == nil || !s.enabled(ctx) {
		return out, err
	}
	if dc, ok := s.counter.(DetailedExcludedCounter); ok {
		var cats []string
		if s.ignored != nil {
			cats = s.ignored(ctx)
		}
		ex, err := dc.CountDetailed(ctx, groupIDs, start, end, bucket, cats)
		if err != nil {
			return nil, err
		}
		for g, buckets := range ex {
			for b, c := range buckets {
				sig, ok := out[g][b]
				if !ok {
					continue
				}
				if sig = subtractExcludedCounts(sig, c); sig.Requests <= 0 {
					delete(out[g], b)
					continue
				}
				out[g][b] = sig
			}
		}
		return out, nil
	}

	ex, err := s.counter.Count(ctx, groupIDs, start, end, bucket)
	if err != nil {
		return nil, err
	}
	for g, buckets := range ex {
		for b, n := range buckets {
			sig, ok := out[g][b]
			if !ok {
				continue
			}
			if sig = subtractExcluded(sig, n); sig.Requests <= 0 {
				delete(out[g], b)
				continue
			}
			out[g][b] = sig
		}
	}
	return out, nil
}

// subtractExcluded 被排除的错误既不算请求也不算失败（与 SLA 分母一致）
func subtractExcluded(sig Signal, n int64) Signal {
	return subtractExcludedCounts(sig, ExcludedCounts{Total: n})
}

func subtractExcludedCounts(sig Signal, c ExcludedCounts) Signal {
	total := c.Total
	if total <= 0 {
		return sig
	}
	overlap := c.IgnoredOverlap
	if overlap < 0 {
		overlap = 0
	}
	if overlap > total {
		overlap = total
	}
	if total > sig.Requests {
		total = sig.Requests
		if overlap > total {
			overlap = total
		}
	}
	errSub := total - overlap
	sig.Requests -= total
	sig.Errors -= errSub
	if sig.Errors < 0 {
		sig.Errors = 0
	}
	if sig.Errors > sig.Requests {
		sig.Errors = sig.Requests
	}
	return sig
}

// ─── 小时汇总生产者 ──────────────────────────────────────────────────────

const (
	excludedTickInterval  = time.Minute
	excludedTrailing      = 2 * time.Hour       // 每轮重算最近 2 小时（覆盖迟到写入）
	excludedBackfillChunk = 6 * time.Hour       // 每段补算 6 小时
	excludedBackfillPerTk = 4                   // 每轮最多补 4 段
	excludedRetention     = 91 * 24 * time.Hour // 与 V2 最长保留（90 天）对齐
)

var (
	excludedCatInsertSQL = dedupAndClassifyCTE("", "$1", "$2") + `
INSERT INTO plus_channel_status_excluded_cat_1h (bucket_start, group_id, error_category, error_requests, computed_at)
SELECT date_bin('1 hour'::interval, created_at, ` + utcOrigin + `), group_id, error_category, COUNT(*), NOW()
FROM classified
GROUP BY 1, 2, 3
ON CONFLICT (bucket_start, group_id, error_category) DO UPDATE
SET error_requests = EXCLUDED.error_requests, computed_at = EXCLUDED.computed_at`

	excludedTotalInsertSQL = dedupAndClassifyCTE("", "$1", "$2") + `
INSERT INTO plus_channel_status_excluded_1h (bucket_start, group_id, error_requests, computed_at)
SELECT date_bin('1 hour'::interval, created_at, ` + utcOrigin + `), group_id, COUNT(*), NOW()
FROM classified
GROUP BY 1, 2
ON CONFLICT (bucket_start, group_id) DO UPDATE
SET error_requests = EXCLUDED.error_requests, computed_at = EXCLUDED.computed_at`
)

// ExcludedProducer 维护小时汇总表；只在新渠道状态开启且启用排除时运行。
// upsert 是幂等的，多实例同时跑结果一致，因此不需要 leader 锁。
type ExcludedProducer struct {
	db    *sql.DB
	store ConfigStore
	now   func() time.Time

	stopOnce sync.Once
	stop     chan struct{}
}

func NewExcludedProducer(db *sql.DB, store ConfigStore) *ExcludedProducer {
	return &ExcludedProducer{db: db, store: store, now: time.Now, stop: make(chan struct{})}
}

func (p *ExcludedProducer) Start() {
	go func() {
		t := time.NewTicker(excludedTickInterval)
		defer t.Stop()
		for {
			p.tick()
			select {
			case <-t.C:
			case <-p.stop:
				return
			}
		}
	}()
}

func (p *ExcludedProducer) Stop() { p.stopOnce.Do(func() { close(p.stop) }) }

func (p *ExcludedProducer) tick() {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	cfg, _, err := p.store.Load(ctx)
	if err != nil || !cfg.Enabled || !cfg.Rules.ExcludeUserSideErrors {
		return
	}
	if err := p.RunOnce(ctx); err != nil {
		log.Printf("[plus.channelstatus] excluded rollup: %v", err)
	}
}

func (p *ExcludedProducer) recomputeWindow(ctx context.Context, winStart, winEnd time.Time) error {
	winStart = winStart.UTC()
	winEnd = winEnd.UTC()
	delStart := winStart.Truncate(time.Hour)

	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM plus_channel_status_excluded_cat_1h WHERE bucket_start >= $1 AND bucket_start < $2`,
		delStart, winEnd); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, excludedCatInsertSQL, winStart, winEnd); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM plus_channel_status_excluded_1h WHERE bucket_start >= $1 AND bucket_start < $2`,
		delStart, winEnd); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, excludedTotalInsertSQL, winStart, winEnd); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *ExcludedProducer) syncLegacyCursor(ctx context.Context, t time.Time) error {
	_, err := p.db.ExecContext(ctx, `INSERT INTO plus_channel_status_excluded_cursor (id, backfill_before)
		VALUES (1, $1)
		ON CONFLICT (id) DO UPDATE
		SET backfill_before = LEAST(COALESCE(plus_channel_status_excluded_cursor.backfill_before, EXCLUDED.backfill_before), EXCLUDED.backfill_before),
		    updated_at = NOW()`, t.UTC())
	return err
}

// RunOnce 重算最近一段 + 向前补算若干段 + 清理过期数据
func (p *ExcludedProducer) RunOnce(ctx context.Context) error {
	now := p.now().UTC()
	trailStart := now.Truncate(time.Hour).Add(-excludedTrailing + time.Hour)
	if err := p.recomputeWindow(ctx, trailStart, now.Add(time.Minute)); err != nil {
		return fmt.Errorf("trailing: %w", err)
	}

	floor := now.Truncate(time.Hour).Add(-excludedRetention + 24*time.Hour)
	for i := 0; i < excludedBackfillPerTk; i++ {
		var cur sql.NullTime
		err := p.db.QueryRowContext(ctx, `SELECT backfill_before FROM plus_channel_status_excluded_cursor WHERE id = 2`).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err = p.db.ExecContext(ctx, `INSERT INTO plus_channel_status_excluded_cursor (id, backfill_before) VALUES (2, $1) ON CONFLICT (id) DO NOTHING`, trailStart); err != nil {
				return fmt.Errorf("init cursor: %w", err)
			}
			if err = p.syncLegacyCursor(ctx, trailStart); err != nil {
				return fmt.Errorf("init legacy cursor: %w", err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("load cursor: %w", err)
		}
		end := trailStart
		if cur.Valid {
			end = cur.Time.UTC()
		}
		if !end.After(floor) {
			break
		}
		start := end.Add(-excludedBackfillChunk)
		if start.Before(floor) {
			start = floor
		}
		if err := p.recomputeWindow(ctx, start, end); err != nil {
			return fmt.Errorf("backfill %s..%s: %w", start, end, err)
		}
		if _, err := p.db.ExecContext(ctx, `UPDATE plus_channel_status_excluded_cursor SET backfill_before = $1, updated_at = NOW() WHERE id = 2`, start); err != nil {
			return fmt.Errorf("save cursor: %w", err)
		}
		if err := p.syncLegacyCursor(ctx, start); err != nil {
			return fmt.Errorf("sync legacy cursor: %w", err)
		}
	}

	cutoff := now.Add(-excludedRetention)
	if _, err := p.db.ExecContext(ctx, `DELETE FROM plus_channel_status_excluded_1h WHERE bucket_start < $1`, cutoff); err != nil {
		return err
	}
	_, err := p.db.ExecContext(ctx, `DELETE FROM plus_channel_status_excluded_cat_1h WHERE bucket_start < $1`, cutoff)
	return err
}
