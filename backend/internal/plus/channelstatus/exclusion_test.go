//go:build unit

package channelstatus

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

type fixedSource map[int64]map[int64]Signal

func (f fixedSource) Fetch(context.Context, []int64, time.Time, time.Time, time.Duration) (map[int64]map[int64]Signal, error) {
	out := map[int64]map[int64]Signal{}
	for g, m := range f {
		out[g] = map[int64]Signal{}
		for b, s := range m {
			out[g][b] = s
		}
	}
	return out, nil
}

type fixedCounter map[int64]map[int64]int64

func (f fixedCounter) Count(context.Context, []int64, time.Time, time.Time, time.Duration) (map[int64]map[int64]int64, error) {
	return f, nil
}

func TestExclusionSource_SubtractsFromRequestsAndErrors(t *testing.T) {
	// 特价分组实况：成功 433、错误 1008，其中 946 为余额不足
	src := fixedSource{11: {0: {Requests: 1441, Errors: 1008}, 60: {Requests: 5, Errors: 5}}}
	ex := fixedCounter{11: {0: 946, 60: 5}}
	on := NewExclusionSource(src, ex, func(context.Context) bool { return true })
	got, err := on.Fetch(context.Background(), []int64{11}, time.Time{}, time.Time{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if s := got[11][0]; s.Requests != 495 || s.Errors != 62 {
		t.Fatalf("want 495/62, got %+v", s)
	}
	if _, ok := got[11][60]; ok {
		t.Fatal("全部被排除的桶应视为无数据")
	}
	// 排除后错误率 12.5%，默认规则下不再是 0 分
	if sc := (DefaultScorer{}).Score(got[11][0], DefaultRules()); sc == nil || *sc < 30 {
		t.Fatalf("score too low: %v", sc)
	}

	off := NewExclusionSource(src, ex, func(context.Context) bool { return false })
	got, _ = off.Fetch(context.Background(), []int64{11}, time.Time{}, time.Time{}, time.Minute)
	if got[11][0].Errors != 1008 {
		t.Fatal("关闭时不应扣除")
	}
}

func TestSubtractExcluded_Clamps(t *testing.T) {
	if s := subtractExcluded(Signal{Requests: 10, Errors: 2}, 5); s.Requests != 5 || s.Errors != 0 {
		t.Fatalf("got %+v", s)
	}
	if s := subtractExcluded(Signal{Requests: 3, Errors: 3}, 9); s.Requests != 0 || s.Errors != 0 {
		t.Fatalf("got %+v", s)
	}
}

type fixedDetailedCounter struct {
	data map[int64]map[int64]ExcludedCounts
}

func (f fixedDetailedCounter) Count(context.Context, []int64, time.Time, time.Time, time.Duration) (map[int64]map[int64]int64, error) {
	return nil, nil
}

func (f fixedDetailedCounter) CountDetailed(_ context.Context, _ []int64, _, _ time.Time, _ time.Duration, _ []string) (map[int64]map[int64]ExcludedCounts, error) {
	return f.data, nil
}

func TestExclusionSource_WithIgnoredAvoidsDoubleDeduction(t *testing.T) {
	// 原始请求 100，原始错误 30；其中 PassiveSource 已扣除 IgnoredCategories=content_policy 的 10 次 -> E_after_ignored = 20；
	// 用户侧错误共 15 次（10 次 content_policy 重叠 + 5 次 quota_or_balance）。
	// 正确结果：Requests = 100 - 15 = 85；Errors = 20 - (15 - 10) = 15（而不是 20 - 15 = 5）。
	src := fixedSource{11: {0: {Requests: 100, Errors: 20}}}
	dc := fixedDetailedCounter{data: map[int64]map[int64]ExcludedCounts{
		11: {0: {Total: 15, IgnoredOverlap: 10}},
	}}
	ex := NewExclusionSource(src, dc, func(context.Context) bool { return true }).
		WithIgnored(func(context.Context) []string { return []string{"content_policy"} })
	got, err := ex.Fetch(context.Background(), []int64{11}, time.Time{}, time.Time{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if s := got[11][0]; s.Requests != 85 || s.Errors != 15 {
		t.Fatalf("want 85/15 (zero double-deduction), got %+v", s)
	}
}

func TestSubtractExcludedCounts_ClampsOverlap(t *testing.T) {
	if s := subtractExcludedCounts(Signal{Requests: 20, Errors: 10}, ExcludedCounts{Total: 5, IgnoredOverlap: 99}); s.Requests != 15 || s.Errors != 10 {
		t.Fatalf("overlap > total should clamp to total: %+v", s)
	}
	if s := subtractExcludedCounts(Signal{Requests: 20, Errors: 10}, ExcludedCounts{Total: 5, IgnoredOverlap: -3}); s.Requests != 15 || s.Errors != 5 {
		t.Fatalf("negative overlap should clamp to 0: %+v", s)
	}
}

func TestRules_NullIgnoredCategoriesBecomesEmptyArray(t *testing.T) {
	cfg := DefaultConfig()
	if err := json.Unmarshal([]byte(`{"rules":{"ignored_error_categories":null}}`), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Rules.Normalize()
	b, _ := json.Marshal(cfg.Rules)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["ignored_error_categories"].([]any); !ok {
		t.Fatalf("应输出数组: %s", b)
	}
	if !cfg.Rules.ExcludeUserSideErrors {
		t.Fatal("旧配置缺字段时应默认开启排除")
	}
}
