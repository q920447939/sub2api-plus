// Package runtime — [plus] 故障保护：按真实流量在内存里压低出问题的「账号 × 模型」的分配上限，几乎全挂时暂停分配。
//
// 它是分配表（alloc）的一层，和人工基准、余额 / Key 闸门在同一处生效，不另开过滤环节。人工基准永远是终点，系统只往下压，不会超过它：
//
//	对比：账号最近的失败率（先看统计窗口，默认 2 分钟；窗口里请求不够 20 次就往前多看一会儿凑够证据，最长 10 分钟），和同一条线路上其他账号的中位数比。高出不到「死区」（默认 10 个百分点）不动；
//	      高出更多，就把它的份额上限压到 基准份额 × (1 − 高出的部分)，最低保留 min(基准份额, 1%)
//	恢复：失败率达到暂停线、或者暂停结束以后进入恢复期，份额上限按 1% → 5% → 20% → 50% → 基准份额逐档放开。
//	      每档至少停留 2 分钟并累计成功 5 次；这一档里失败太多就退回上一档，停留时间翻倍；
//	      没有成功的请求就没有证据，不升档；一档停得太久升不上去，只提示人来处理，不自己放开
//	暂停：窗口内失败 ≥ N 次且失败率 ≥ R（几乎全挂）→ 暂停分配，30 秒起每次翻倍，最长 5 分钟
//	反复：时间窗内第 3 次暂停 → 发「建议转入受限」事件（次数和时间窗都可配）
//
// 首字超时等失败照常计入失败率，不单独触发暂停。
// 安全：一条线路至少保留 KeepHealthy 个账号不暂停；线路上所有账号都有问题时不调整（谁都不比别人差）。
// 恢复不用系统检测，全靠真实请求的结果（不做主动探测）。
//
// 结果从哪来：service 包在「抢账号槽位」处登记一次尝试，在「记录上游失败」处标记失败，释放槽位时结算（见 Attempt）。
// 哪些失败算账号的问题见 Attribution。
// 状态在内存里算，热路径不碰数据库和 Redis；由调用方定时导出落库（Export / Import），重启后接着用。不依赖 service 包。
package runtime

import (
	"reflect"
	"slices"
	"time"
)

// Config 故障保护的参数（存在调度台配置里，管理端可改）
type Config struct {
	Enabled            bool      `json:"enabled"`
	MinShare           float64   `json:"min_share"`            // 份额下限：最低保留 min(基准份额, 这个值)
	DeadZone           float64   `json:"dead_zone"`            // 死区：失败率比同线路其他账号高出不到这么多，不调整
	WindowSeconds      int       `json:"window_seconds"`       // 统计窗口
	MinSamples         int       `json:"min_samples"`          // 攒到的证据少于这么多次尝试不判断（样本太少）
	EvidenceSamples    int       `json:"evidence_samples"`     // 判断用的证据：窗口里请求不够这么多次，就往前多看一会儿凑够
	EvidenceMaxSeconds int       `json:"evidence_max_seconds"` // 往前最多看多久（不超过 10 分钟）
	AvoidFailures      int       `json:"avoid_failures"`       // 暂停分配：窗口内失败次数下限
	AvoidRate          float64   `json:"avoid_rate"`           // 暂停分配：窗口内失败率下限（也是「压到最低、进入恢复期」的失败率线）
	AvoidBaseSeconds   int       `json:"avoid_base_seconds"`   // 第一次暂停多久，之后每次翻倍
	AvoidMaxSeconds    int       `json:"avoid_max_seconds"`    // 最长暂停多久
	EscalateCount      int       `json:"escalate_count"`       // 时间窗内第几次暂停时建议转入受限
	EscalateMinutes    int       `json:"escalate_minutes"`     // 数「反复暂停」的时间窗（分钟）
	RampSteps          []float64 `json:"ramp_steps"`           // 恢复期各档的份额上限（0–1，升序），走完这几档回到基准份额
	RampSuccesses      int       `json:"ramp_successes"`       // 每档要累计多少次成功才能升档
	RampStaySeconds    int       `json:"ramp_stay_seconds"`    // 每档至少停留多久
	RampStallMinutes   int       `json:"ramp_stall_minutes"`   // 恢复期在同一档停这么久还升不上去，就提示人来处理（不会因此升档）
	RampFailRate       float64   `json:"ramp_fail_rate"`       // 一档里失败率达到这个值（且失败至少 2 次）就退回上一档
	KeepHealthy        int       `json:"keep_healthy"`         // 一条线路至少保留几个账号不暂停分配
	ProbePerHour       float64   `json:"probe_per_hour"`       // 放量 / 恢复期的保底：小流量线路上每小时至少分到这么多次真实请求，不会卡在最低一档
	ProvenHours        int       `json:"proven_hours"`         // 账号在一个模型上这么多小时内没有成功过，就当成没验证过：先少量放量（新账号、新加的模型、停了很久又开的）
	// Attribution 哪些失败算账号的问题（状态码规则）
	Attribution Attribution `json:"attribution"`
}

// DefaultConfig 默认值（需求总纲第 13 节，按 2026-11-27 的讨论调整）
func DefaultConfig() Config {
	return Config{Enabled: true, MinShare: 0.01, DeadZone: 0.1, WindowSeconds: 120, MinSamples: 5, EvidenceSamples: 20, EvidenceMaxSeconds: 600, AvoidFailures: 10, AvoidRate: 0.8,
		AvoidBaseSeconds: 30, AvoidMaxSeconds: 300, EscalateCount: 3, EscalateMinutes: 60,
		RampSteps: []float64{0.01, 0.05, 0.2, 0.5}, RampSuccesses: 5, RampStaySeconds: 120, RampStallMinutes: 120, RampFailRate: 0.3, KeepHealthy: 2,
		ProbePerHour: 2, ProvenHours: 24}
}

// 统计用的内部粒度和上限：窗口按 10 秒一格切开存（最长 10 分钟），不是业务参数，不开放配置
const (
	bucketSpan         = 10 * time.Second
	bucketCount        = 60
	maxEscalateMinutes = 24 * 60   // 「反复暂停」时间窗的上限（一天）
	maxRampStay        = time.Hour // 退档后停留时间翻倍的上限
	rampMinFailures    = 2         // 一档里至少失败几次才考虑退档（一次失败说明不了问题）
)

// Normalize 把不合理的值换回默认值（零值配置 = 默认配置，Enabled 除外；死区等不能设成 0，想关掉就调到很小）
func (c *Config) Normalize() {
	d := DefaultConfig()
	if c.MinShare <= 0 || c.MinShare > 1 {
		c.MinShare = d.MinShare
	}
	if c.DeadZone <= 0 || c.DeadZone >= 1 {
		c.DeadZone = d.DeadZone
	}
	if c.WindowSeconds < int(bucketSpan/time.Second) || c.WindowSeconds > bucketCount*int(bucketSpan/time.Second) {
		c.WindowSeconds = d.WindowSeconds
	}
	if c.MinSamples <= 0 {
		c.MinSamples = d.MinSamples
	}
	if c.EvidenceSamples <= 0 {
		c.EvidenceSamples = d.EvidenceSamples
	}
	c.EvidenceSamples = max(c.EvidenceSamples, c.MinSamples)
	if c.EvidenceMaxSeconds < c.WindowSeconds || c.EvidenceMaxSeconds > bucketCount*int(bucketSpan/time.Second) {
		c.EvidenceMaxSeconds = max(d.EvidenceMaxSeconds, c.WindowSeconds)
	}
	if c.AvoidFailures <= 0 {
		c.AvoidFailures = d.AvoidFailures
	}
	if c.AvoidRate <= 0 || c.AvoidRate > 1 {
		c.AvoidRate = d.AvoidRate
	}
	if c.AvoidBaseSeconds <= 0 {
		c.AvoidBaseSeconds = d.AvoidBaseSeconds
	}
	if c.AvoidMaxSeconds < c.AvoidBaseSeconds {
		c.AvoidMaxSeconds = max(d.AvoidMaxSeconds, c.AvoidBaseSeconds)
	}
	if c.EscalateCount <= 0 {
		c.EscalateCount = d.EscalateCount
	}
	if c.EscalateMinutes <= 0 {
		c.EscalateMinutes = d.EscalateMinutes
	}
	if c.EscalateMinutes > maxEscalateMinutes {
		c.EscalateMinutes = maxEscalateMinutes
	}
	c.RampSteps = cleanSteps(c.RampSteps, d.RampSteps)
	if c.RampSuccesses <= 0 {
		c.RampSuccesses = d.RampSuccesses
	}
	if c.RampStaySeconds <= 0 {
		c.RampStaySeconds = d.RampStaySeconds
	}
	if c.RampStallMinutes <= 0 {
		c.RampStallMinutes = d.RampStallMinutes
	}
	if c.RampFailRate <= 0 || c.RampFailRate > 1 {
		c.RampFailRate = d.RampFailRate
	}
	if c.KeepHealthy < 0 {
		c.KeepHealthy = d.KeepHealthy
	}
	if c.ProbePerHour <= 0 || c.ProbePerHour > 60 {
		c.ProbePerHour = d.ProbePerHour
	}
	if c.ProvenHours <= 0 || c.ProvenHours > 24*7 {
		c.ProvenHours = d.ProvenHours
	}
	c.Attribution.normalize()
}

// cleanSteps 只留 0–1 之间的档位，升序去重；一个都没有就用默认档位
func cleanSteps(in, def []float64) []float64 {
	out := make([]float64, 0, len(in))
	for _, v := range in {
		if v > 0 && v < 1 {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return def
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Equal 两份配置是否一样。名单和档位里 nil 和空数组算一样；以后加标量字段不用改这里。
func (c Config) Equal(o Config) bool {
	if !slices.Equal(c.Attribution.IgnoreStatuses, o.Attribution.IgnoreStatuses) ||
		!slices.Equal(c.Attribution.CountStatuses, o.Attribution.CountStatuses) ||
		!slices.Equal(c.RampSteps, o.RampSteps) {
		return false
	}
	c.Attribution, o.Attribution = Attribution{}, Attribution{}
	c.RampSteps, o.RampSteps = nil, nil
	return reflect.DeepEqual(c, o)
}

func (c Config) window() int { return c.WindowSeconds / int(bucketSpan/time.Second) }

// evidenceSpan 证据最多往前看多少个桶
func (c Config) evidenceSpan() int { return c.EvidenceMaxSeconds / int(bucketSpan/time.Second) }

// escalateWindow 数「反复暂停」的时间窗
func (c Config) escalateWindow() time.Duration { return time.Duration(c.EscalateMinutes) * time.Minute }

func (c Config) rampStay() time.Duration { return time.Duration(c.RampStaySeconds) * time.Second }

func (c Config) rampStall() time.Duration { return time.Duration(c.RampStallMinutes) * time.Minute }

func (c Config) avoidFor(n int) time.Duration {
	d := time.Duration(c.AvoidBaseSeconds) * time.Second
	maxD := time.Duration(c.AvoidMaxSeconds) * time.Second
	for i := 1; i < n && d < maxD; i++ {
		d *= 2
	}
	return min(d, maxD)
}
