//go:build integration

package channelstatus

import (
	"context"
	"testing"
	"time"
)

// CoveredBuckets 要按历史条实际读取的那一档表去查，且桶原点必须和时间轴对齐，
// 否则「有请求」和「没数据」会混在一起。这里用真实 Postgres 验证档位选择与 date_bin 对齐。
func TestCoveredBuckets_TierSelectionAndAlignment(t *testing.T) {
	db := openTempDB(t)
	ctx := context.Background()
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// 1 分钟档：0、1、3 点各一行，2 点整段没有
	for _, h := range []int{0, 1, 3} {
		mustExec(t, db, `INSERT INTO channel_monitor_v2_metrics_1m (bucket_start, platform, group_id, model, success_requests)
			VALUES ($1, 'anthropic', 1, 'claude-test', 1)`, start.Add(time.Duration(h)*time.Hour))
	}
	// 小时 rollup：第 0、2 天有数据，第 1 天断档
	for _, d := range []int{0, 2} {
		mustExec(t, db, `INSERT INTO channel_monitor_v2_metrics_rollup (bucket_start, bucket_seconds, platform, group_id, model, success_requests)
			VALUES ($1, 3600, 'anthropic', 1, 'claude-test', 1)`, start.AddDate(0, 0, d))
	}
	// 1 天档的行：查小时档时不能被算进来
	mustExec(t, db, `INSERT INTO channel_monitor_v2_metrics_rollup (bucket_start, bucket_seconds, platform, group_id, model, success_requests)
		VALUES ($1, 86400, 'anthropic', 1, 'claude-test', 1)`, start.AddDate(0, 0, 5))

	repo := NewRepository(db)
	end := start.AddDate(0, 0, 10)

	has := func(m map[int64]bool, at time.Time) bool { return m[at.UTC().Unix()] }

	// 15 分钟桶走 1 分钟档
	got, err := repo.CoveredBuckets(ctx, start, end, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []int{0, 1, 3} {
		if !has(got, start.Add(time.Duration(h)*time.Hour)) {
			t.Errorf("1 分钟档第 %d 小时应被识别为有数据", h)
		}
	}
	if has(got, start.Add(2*time.Hour)) {
		t.Error("1 分钟档第 2 小时没有数据，不应出现")
	}

	// 小时桶走小时 rollup，且只认 bucket_seconds=3600
	got, err = repo.CoveredBuckets(ctx, start, end, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !has(got, start) || !has(got, start.AddDate(0, 0, 2)) {
		t.Errorf("小时档第 0、2 天应有数据: %v", got)
	}
	if has(got, start.AddDate(0, 0, 1)) {
		t.Error("小时档第 1 天断档，不应出现")
	}
	if has(got, start.AddDate(0, 0, 5)) {
		t.Error("bucket_seconds=86400 的行不应被小时档查询算进来")
	}

	// 天桶走小时 rollup，再按站点时区起点对齐成天
	got, err = repo.CoveredBuckets(ctx, start, end, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !has(got, start) || !has(got, start.AddDate(0, 0, 2)) {
		t.Errorf("天档第 0、2 天应有数据: %v", got)
	}
	if len(got) != 2 {
		t.Errorf("天档应只有 2 个桶, got %v", got)
	}
}
