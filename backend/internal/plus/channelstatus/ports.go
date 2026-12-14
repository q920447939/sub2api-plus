// Package channelstatus — [plus] 端口接口：service 只依赖这些接口，便于替换实现和单测 mock。
package channelstatus

import (
	"context"
	"time"
)

// Signal 某分组在某个时间窗口内的观测信号（Errors 已排除被忽略的错误分类）
type Signal struct {
	Requests    int64
	Errors      int64
	TTFTP50Ms   *int64
	TTFTSamples int64
}

// SignalSource 信号来源（被动统计、探测结果等都实现它，可用责任链组合）。
// 返回 map[groupID]map[桶起点 unix 秒]Signal；没有数据的桶不出现在 map 中。
type SignalSource interface {
	Fetch(ctx context.Context, groupIDs []int64, start, end time.Time, bucket time.Duration) (map[int64]map[int64]Signal, error)
}

// Scorer 评分策略：样本不足返回 nil（表示没有证据，不是 0 分）
type Scorer interface {
	Score(sig Signal, r Rules) *float64
}

// Classifier 分类策略：分数转状态，nil 分数必须返回 StatusUnknown
type Classifier interface {
	Classify(score *float64, r Rules) Status
}

// Verdict 兜底判定结果
type Verdict struct {
	Status Status
	Score  *float64
}

// FallbackJudge 兜底判定（如按需探测）：只对被动样本不足的分组调用。
// lacking 为 分组 → 判定窗口内的真实请求数（不足最小样本，可能为 0）。
// 调用本身也代表"有人在看"，实现方可据此异步触发探测；拿不到新鲜结论的分组不出现在返回值中。
type FallbackJudge interface {
	Judge(ctx context.Context, cfg Config, lacking map[int64]int64) map[int64]Verdict
}

// GroupInfo sub2api 分组的只读信息
type GroupInfo struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	Platform       string  `json:"platform"`
	RateMultiplier float64 `json:"rate_multiplier"` // 基础倍率（不含高峰时段倍率与用户专属倍率）
}

// GroupCatalog 分组目录（只读上游 groups 表，仅返回未删除且启用的分组）
type GroupCatalog interface {
	ListGroups(ctx context.Context) ([]GroupInfo, error)
}

// ConfigStore 配置存储（单行 + 乐观锁）
type ConfigStore interface {
	Load(ctx context.Context) (Config, int64, error)
	Save(ctx context.Context, cfg Config, expectVer int64) (int64, error)
}

// CoverageReader 聚合数据覆盖情况。
//
// DataThrough 是聚合器水位，只用于「数据更新至 X」提示；它不能用来判断历史条某格有没有数据——
// 聚合器只做「最近 10 分钟重叠」和「向历史回填」，中间断档不会向前追赶，水位却照样推进。
// 历史条要用 CoveredBuckets 看表里到底有没有行，才能把「没有请求」和「没有数据」分开。
type CoverageReader interface {
	DataThrough(ctx context.Context) (*time.Time, error)
	CoveredBuckets(ctx context.Context, start, end time.Time, bucket time.Duration) (map[int64]bool, error)
}

// ModelTokenStats 某分组在指定窗口内按模型聚合的缓存 token 与成功请求统计
type ModelTokenStats struct {
	SuccessRequests     int64
	InputTokens         int64
	CacheCreationTokens int64
	CacheReadTokens     int64
}

func (m ModelTokenStats) EffectiveInputTokens() int64 {
	return m.InputTokens + m.CacheReadTokens + m.CacheCreationTokens
}

// GroupCacheWindows 某分组在 1h / 6h / 24h 三个滑动窗口内按模型聚合的 token 统计
type GroupCacheWindows struct {
	W1h  map[string]ModelTokenStats
	W6h  map[string]ModelTokenStats
	W24h map[string]ModelTokenStats
}

// CacheRateReader 读取分组在 1h / 6h / 24h 窗口内按模型聚合的缓存统计
type CacheRateReader interface {
	FetchGroupCacheWindows(ctx context.Context, groupIDs []int64, now time.Time) (map[int64]GroupCacheWindows, error)
}

// ExcludedCounts 用户侧排除错误计数（Total 为命中的用户侧错误总数；IgnoredOverlap 为其中同时命中 IgnoredCategories 的重叠数）
type ExcludedCounts struct {
	Total          int64
	IgnoredOverlap int64
}

// DetailedExcludedCounter 支持按 IgnoredCategories 计算重叠数的排除错误计数器
type DetailedExcludedCounter interface {
	CountDetailed(ctx context.Context, groupIDs []int64, start, end time.Time, bucket time.Duration, ignored []string) (map[int64]map[int64]ExcludedCounts, error)
}
