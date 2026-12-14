// Package channelstatus — [plus] 渠道状态：平台 Tab → 分组行，被动统计为主，可选兜底探测。
// 本文件只放纯领域类型，不依赖任何基础设施。
package channelstatus

import "time"

// Status 用户端看到的状态
type Status string

const (
	StatusUp      Status = "up"      // 正常
	StatusWarn    Status = "warn"    // 降级
	StatusDown    Status = "down"    // 异常
	StatusUnknown Status = "unknown" // 暂无数据（没有新鲜证据，绝不显示绿色）
)

// Granularity 历史条粒度
type Granularity string

const (
	GranHour Granularity = "hour"
	GranDay  Granularity = "day"
	GranWeek Granularity = "week"
)

// GranSpec 粒度对应的单格时长与格数
type GranSpec struct {
	Bucket time.Duration
	Count  int
}

var granSpecs = map[Granularity]GranSpec{
	GranHour: {Bucket: time.Hour, Count: 48},
	GranDay:  {Bucket: 24 * time.Hour, Count: 30},
	GranWeek: {Bucket: 7 * 24 * time.Hour, Count: 12},
}

func ParseGranularity(s string) (Granularity, bool) {
	g := Granularity(s)
	_, ok := granSpecs[g]
	return g, ok
}

func (g Granularity) Spec() GranSpec { return granSpecs[g] }

// BucketKind 历史条一格的数据状态，区别于健康状态：
// 无请求、样本不足、数据缺失都不该被当成「异常」或同一个灰色。
type BucketKind string

const (
	BucketJudged    BucketKind = "judged"     // 有足够样本，已评分
	BucketLowSample BucketKind = "low_sample" // 有请求但样本不足，未评分
	BucketNoTraffic BucketKind = "no_traffic" // 该时段没有任何请求
	BucketMissing   BucketKind = "missing"    // 聚合数据未覆盖该时段
)

// Bucket 历史条中的一格
type Bucket struct {
	Start    time.Time  `json:"t"`
	Score    *float64   `json:"score"`
	Status   Status     `json:"status"`
	Kind     BucketKind `json:"kind"`
	Requests int64      `json:"requests"`
}

// GroupView 用户端一行（一个分组）
type GroupView struct {
	GroupID  int64  `json:"group_id"`
	Name     string `json:"name"`
	Subtitle string `json:"subtitle"`
	// RateMultiplier 分组基础倍率；高峰时段倍率与用户专属倍率不体现
	RateMultiplier float64  `json:"rate_multiplier"`
	Status         Status   `json:"status"`
	Score          *float64 `json:"score"`
	// WindowMinutes 当前判定实际使用的时间窗口（样本不足时自动放宽）；0 表示结果来自兜底探测
	WindowMinutes int `json:"window_minutes"`
	// Requests 判定窗口内的真实请求数（探测结果为 0）
	Requests  int64    `json:"requests"`
	TTFTP50Ms *int64   `json:"ttft_p50_ms"`
	CacheRate *float64 `json:"cache_rate"`
	History   []Bucket `json:"history"`
}

// PlatformView 用户端一个平台 Tab
type PlatformView struct {
	Platform string      `json:"platform"`
	Name     string      `json:"name"`
	Groups   []GroupView `json:"groups"`
}

// Snapshot 用户端接口的完整响应
type Snapshot struct {
	Granularity    Granularity    `json:"granularity"`
	RefreshSeconds int            `json:"refresh_seconds"`
	// DataThrough 聚合数据覆盖到的时间点；之后的时段时间条标记为「数据缺失」
	DataThrough *time.Time      `json:"data_through"`
	Platforms   []PlatformView  `json:"platforms"`
}
