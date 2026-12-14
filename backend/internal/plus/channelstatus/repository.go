// Package channelstatus — [plus] 配置存储（单行 + 乐观锁，沿用 plus_checkin_config 的做法）
package channelstatus

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

var ErrVersionMismatch = errors.New("channelstatus: config version mismatch")

// Repository 封装渠道状态模块的数据访问
type Repository struct{ db *sql.DB }

func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

var (
	_ ConfigStore     = (*Repository)(nil)
	_ GroupCatalog    = (*Repository)(nil)
	_ CoverageReader  = (*Repository)(nil)
	_ CacheRateReader = (*Repository)(nil)
)

// FetchGroupCacheWindows 委托给 DBCacheRateReader 读取各分组的 1h/6h/24h 模型缓存统计
func (r *Repository) FetchGroupCacheWindows(ctx context.Context, groupIDs []int64, now time.Time) (map[int64]GroupCacheWindows, error) {
	return (&DBCacheRateReader{db: r.db}).FetchGroupCacheWindows(ctx, groupIDs, now)
}

// DBCacheRateReader 从 V2 预聚合表读取分组 1h / 6h / 24h 按模型聚合的缓存 token 统计；
// 优先读 1m 表（7 天保留），对 1m 表完全无行的分组回退到 3600s rollup 表。
type DBCacheRateReader struct{ db *sql.DB }

func NewDBCacheRateReader(db *sql.DB) *DBCacheRateReader { return &DBCacheRateReader{db: db} }

var _ CacheRateReader = (*DBCacheRateReader)(nil)

func (r *DBCacheRateReader) FetchGroupCacheWindows(ctx context.Context, groupIDs []int64, now time.Time) (map[int64]GroupCacheWindows, error) {
	out := map[int64]GroupCacheWindows{}
	if len(groupIDs) == 0 {
		return out, nil
	}
	nowUTC := now.UTC()
	t1h := nowUTC.Add(-time.Hour)
	t6h := nowUTC.Add(-6 * time.Hour)
	t24h := nowUTC.Add(-24 * time.Hour)

	seen1m, err := r.queryCacheWindows(ctx, out, `
		SELECT group_id, COALESCE(model, ''),
		       COALESCE(SUM(success_requests) FILTER (WHERE bucket_start >= $2), 0),
		       COALESCE(SUM(input_tokens) FILTER (WHERE bucket_start >= $2), 0),
		       COALESCE(SUM(cache_creation_tokens) FILTER (WHERE bucket_start >= $2), 0),
		       COALESCE(SUM(cache_read_tokens) FILTER (WHERE bucket_start >= $2), 0),
		       COALESCE(SUM(success_requests) FILTER (WHERE bucket_start >= $3), 0),
		       COALESCE(SUM(input_tokens) FILTER (WHERE bucket_start >= $3), 0),
		       COALESCE(SUM(cache_creation_tokens) FILTER (WHERE bucket_start >= $3), 0),
		       COALESCE(SUM(cache_read_tokens) FILTER (WHERE bucket_start >= $3), 0),
		       COALESCE(SUM(success_requests), 0),
		       COALESCE(SUM(input_tokens), 0),
		       COALESCE(SUM(cache_creation_tokens), 0),
		       COALESCE(SUM(cache_read_tokens), 0)
		FROM channel_monitor_v2_metrics_1m
		WHERE group_id = ANY($1)
		  AND bucket_start >= $4
		  AND bucket_start < $5
		GROUP BY group_id, model`,
		pq.Array(groupIDs), t1h, t6h, t24h, nowUTC)
	if err != nil {
		return nil, fmt.Errorf("channelstatus: load cache rate 1m: %w", err)
	}

	var missing []int64
	seenMissing := map[int64]bool{}
	for _, id := range groupIDs {
		if !seen1m[id] && !seenMissing[id] {
			seenMissing[id] = true
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		if _, err := r.queryCacheWindows(ctx, out, `
			SELECT group_id, COALESCE(model, ''),
			       COALESCE(SUM(success_requests) FILTER (WHERE bucket_start >= $2), 0),
			       COALESCE(SUM(input_tokens) FILTER (WHERE bucket_start >= $2), 0),
			       COALESCE(SUM(cache_creation_tokens) FILTER (WHERE bucket_start >= $2), 0),
			       COALESCE(SUM(cache_read_tokens) FILTER (WHERE bucket_start >= $2), 0),
			       COALESCE(SUM(success_requests) FILTER (WHERE bucket_start >= $3), 0),
			       COALESCE(SUM(input_tokens) FILTER (WHERE bucket_start >= $3), 0),
			       COALESCE(SUM(cache_creation_tokens) FILTER (WHERE bucket_start >= $3), 0),
			       COALESCE(SUM(cache_read_tokens) FILTER (WHERE bucket_start >= $3), 0),
			       COALESCE(SUM(success_requests), 0),
			       COALESCE(SUM(input_tokens), 0),
			       COALESCE(SUM(cache_creation_tokens), 0),
			       COALESCE(SUM(cache_read_tokens), 0)
			FROM channel_monitor_v2_metrics_rollup
			WHERE group_id = ANY($1)
			  AND bucket_seconds = 3600
			  AND bucket_start >= $4
			  AND bucket_start < $5
			GROUP BY group_id, model`,
			pq.Array(missing), t1h, t6h, t24h, nowUTC); err != nil {
			return nil, fmt.Errorf("channelstatus: load cache rate rollup: %w", err)
		}
	}
	return out, nil
}

func (r *DBCacheRateReader) queryCacheWindows(ctx context.Context, out map[int64]GroupCacheWindows, q string, args ...any) (map[int64]bool, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	err = scanRows(rows, func() error {
		var (
			gid        int64
			model      string
			s1, s6, s24 ModelTokenStats
		)
		if err := rows.Scan(
			&gid, &model,
			&s1.SuccessRequests, &s1.InputTokens, &s1.CacheCreationTokens, &s1.CacheReadTokens,
			&s6.SuccessRequests, &s6.InputTokens, &s6.CacheCreationTokens, &s6.CacheReadTokens,
			&s24.SuccessRequests, &s24.InputTokens, &s24.CacheCreationTokens, &s24.CacheReadTokens,
		); err != nil {
			return err
		}
		seen[gid] = true
		w := out[gid]
		if hasAnyTokens(s1) {
			if w.W1h == nil {
				w.W1h = map[string]ModelTokenStats{}
			}
			w.W1h[model] = addModelTokenStats(w.W1h[model], s1)
		}
		if hasAnyTokens(s6) {
			if w.W6h == nil {
				w.W6h = map[string]ModelTokenStats{}
			}
			w.W6h[model] = addModelTokenStats(w.W6h[model], s6)
		}
		if hasAnyTokens(s24) {
			if w.W24h == nil {
				w.W24h = map[string]ModelTokenStats{}
			}
			w.W24h[model] = addModelTokenStats(w.W24h[model], s24)
		}
		out[gid] = w
		return nil
	})
	return seen, err
}

func hasAnyTokens(s ModelTokenStats) bool {
	return s.SuccessRequests > 0 || s.InputTokens > 0 || s.CacheCreationTokens > 0 || s.CacheReadTokens > 0
}

func addModelTokenStats(a, b ModelTokenStats) ModelTokenStats {
	return ModelTokenStats{
		SuccessRequests:     a.SuccessRequests + b.SuccessRequests,
		InputTokens:         a.InputTokens + b.InputTokens,
		CacheCreationTokens: a.CacheCreationTokens + b.CacheCreationTokens,
		CacheReadTokens:     a.CacheReadTokens + b.CacheReadTokens,
	}
}

// DataThrough 聚合数据覆盖到的时间点；没有水位记录时返回 nil（不标注缺失）
func (r *Repository) DataThrough(ctx context.Context) (*time.Time, error) {
	var t sql.NullTime
	err := r.db.QueryRowContext(ctx, `SELECT data_through FROM channel_monitor_v2_watermarks WHERE id = 1`).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !t.Valid {
		return nil, nil
	}
	v := t.Time
	return &v, nil
}

// CoveredBuckets 返回聚合表里确实存在数据的时间桶起点（unix 秒）。
// 与 PassiveSource 选同一档表，用时间轴起点做 date_bin 原点，保证桶完全对齐。
func (r *Repository) CoveredBuckets(ctx context.Context, start, end time.Time, bucket time.Duration) (map[int64]bool, error) {
	out := map[int64]bool{}
	if bucket <= 0 || !end.After(start) {
		return out, nil
	}
	tier := tierFor(bucket)
	q := `SELECT DISTINCT date_bin($1::interval, bucket_start, $2::timestamptz)
		FROM ` + tier.metrics + ` WHERE bucket_start >= $2 AND bucket_start < $3`
	if tier.rollupSeconds > 0 {
		q += fmt.Sprintf(" AND bucket_seconds = %d", tier.rollupSeconds)
	}
	rows, err := r.db.QueryContext(ctx, q,
		fmt.Sprintf("%d seconds", int64(bucket/time.Second)), start.UTC(), end.UTC())
	if err != nil {
		return nil, fmt.Errorf("channelstatus: load coverage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out[t.UTC().Unix()] = true
	}
	return out, rows.Err()
}

// ListGroups 只读上游 groups 表（软删除与停用的分组不展示）
func (r *Repository) ListGroups(ctx context.Context) ([]GroupInfo, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, COALESCE(name, ''), lower(COALESCE(NULLIF(TRIM(platform), ''), 'unknown')), COALESCE(rate_multiplier, 1)
		 FROM groups WHERE deleted_at IS NULL AND status = 'active' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []GroupInfo
	for rows.Next() {
		var g GroupInfo
		if err := rows.Scan(&g.ID, &g.Name, &g.Platform, &g.RateMultiplier); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Load 读取配置；表中无记录时返回默认配置和版本 0
func (r *Repository) Load(ctx context.Context) (Config, int64, error) {
	var (
		ver  int64
		data []byte
	)
	err := r.db.QueryRowContext(ctx, `SELECT version, data FROM plus_channel_status_config WHERE id = 1`).Scan(&ver, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultConfig(), 0, nil
	}
	if err != nil {
		return Config{}, 0, err
	}
	cfg := DefaultConfig()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, 0, err
	}
	cfg.Rules.Normalize()
	return cfg, ver, nil
}

// Save 乐观锁保存；expectVer=0 表示首次插入。版本不一致返回 ErrVersionMismatch
func (r *Repository) Save(ctx context.Context, cfg Config, expectVer int64) (int64, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return 0, err
	}
	var newVer int64
	if expectVer == 0 {
		err = r.db.QueryRowContext(ctx,
			`INSERT INTO plus_channel_status_config (id, version, data, updated_at)
			 VALUES (1, 1, $1, NOW())
			 ON CONFLICT (id) DO NOTHING
			 RETURNING version`, data).Scan(&newVer)
	} else {
		err = r.db.QueryRowContext(ctx,
			`UPDATE plus_channel_status_config
			 SET version = version + 1, data = $1, updated_at = NOW()
			 WHERE id = 1 AND version = $2
			 RETURNING version`, data, expectVer).Scan(&newVer)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrVersionMismatch
	}
	return newVer, err
}
