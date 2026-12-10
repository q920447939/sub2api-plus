package dispatch

// [plus] 自动分配：按真实流量算每条线路（分组 × 模型）上各账号的权重，取代切换时按近 7 天占比写的初始基线。
//
// 定义（2026-11-30 和运营确认）：
//
//	客户等待秒数 = 首字耗时 + 线路平均回答长度 ÷ 输出速度 + 失败折算（换号救回 3 秒、回答中途断开 20 秒、客户看到报错 60 秒）
//	有效倍率     = 上游倍率 × 缓存系数；缓存系数 = (1 − 0.9 × 缓存命中) ÷ (1 − 0.9 × 线路平均缓存命中)
//	              上游倍率依次取：实测（上游余额读数算出来的）> 上游声明（计费探测）> 账号倍率（不是 1 时）> 同线路已知的中位数
//	得分         = (线路平均等待 ÷ 自己的等待)^a × (线路平均有效倍率 ÷ 自己的有效倍率)^b
//	              均衡 a = b = 1；质量优先 a = 2；成本优先 b = 2
//	权重         = 得分 ÷ 线路平均得分（平均正好是 1，没有证据的账号就是 1）
//
// 证据：最近 24 小时的流量小时桶，越近越重（半衰期 6 小时）。样本少的账号各项指标往线路平均靠（相当于先给它 20 次「平均」的请求），
// 几次请求就把一个账号判死或捧上天。每次重算，一个账号的权重最多变 MaxStep 倍，变化不到 5% 不动，免得来回抖。
// 账号在同一个模型上的表现不分分组，合在一起算（样本更多）；凭证换过的账号只用换了以后的流量。

import (
	"math"
	"sort"
	"time"
)

// 策略
const (
	StrategyBalanced = "balanced"
	StrategyQuality  = "quality"
	StrategyCost     = "cost"
)

// AutoConfig 自动分配
type AutoConfig struct {
	Enabled         bool             `json:"enabled"`              // 关掉时自动权重全部清空，没有人工设定的账号按普通份额（权重 1）分
	Strategy        string           `json:"strategy"`             // balanced | quality | cost（全局默认）
	Strategies      map[int64]string `json:"strategies,omitempty"` // 分组 ID → 策略：只覆盖这些分组，其余用 Strategy
	IntervalMinutes int              `json:"interval_minutes"`     // 多久重算一次
	MaxStep         float64          `json:"max_step"`             // 每次重算，一个账号的权重最多变几倍
}

// StrategyFor 一条线路用哪个策略：分组单独设了就用它，否则用全局默认。
// 线路就是「分组 × 模型」，所以按分组覆盖即可。
func (c AutoConfig) StrategyFor(groupID int64) string {
	switch s := c.Strategies[groupID]; s {
	case StrategyBalanced, StrategyQuality, StrategyCost:
		return s
	}
	return c.Strategy
}

// DefaultAutoConfig 默认：均衡，10 分钟一次，每次最多变 1.5 倍
func DefaultAutoConfig() AutoConfig {
	return AutoConfig{Enabled: true, Strategy: StrategyBalanced, IntervalMinutes: 10, MaxStep: 1.5}
}

// Normalize 补默认值
func (c *AutoConfig) Normalize() {
	d := DefaultAutoConfig()
	switch c.Strategy {
	case StrategyBalanced, StrategyQuality, StrategyCost:
	default:
		c.Strategy = d.Strategy
	}
	if c.IntervalMinutes < 1 || c.IntervalMinutes > 120 {
		c.IntervalMinutes = d.IntervalMinutes
	}
	if c.MaxStep < 1.05 || c.MaxStep > 10 {
		c.MaxStep = d.MaxStep
	}
	// 分组覆写：只保留认识的策略；分组 ID 无效的丢掉（保存配置时可能是手工改的 JSON）
	for gid, s := range c.Strategies {
		switch s {
		case StrategyBalanced, StrategyQuality, StrategyCost:
			if gid <= 0 {
				delete(c.Strategies, gid)
			}
		default:
			delete(c.Strategies, gid)
		}
	}
	if len(c.Strategies) == 0 {
		c.Strategies = nil
	}
}

// 算法常数（不是业务参数，不开放配置）
const (
	autoWindow    = 24 * time.Hour
	autoHalfLife  = 6.0  // 小时
	autoPrior     = 20.0 // 样本少时往线路平均靠：相当于先给它这么多次「平均」的请求
	autoMinWeight = 0.05
	autoMaxWeight = 20.0
	autoDeadBand  = 0.05
	penaltyRescue = 3.0  // 换号救回：客户多等的秒数
	penaltyMid    = 20.0 // 回答中途断开
	penaltyFinal  = 60.0 // 客户看到报错
	// nominalWait 线路上没有首字和生成时间的数据（非流式请求、生图等；线路平均首字 + 生成不到 1 秒）时，按一次请求 10 秒算等待的底数：
	// 不然等待时间只剩失败折算（零点几秒），两个很小的数一除，一点噪声就被放大成很大的权重差
	nominalWait   = 10.0
	cacheReadCost = 0.1 // 缓存读取按原价的一成计
)

// 上游倍率的来源
const (
	RateMeasured = "measured" // 上游余额读数算出来的实际倍率
	RateDeclared = "declared" // 上游计费探测声明的倍率
	RateAccount  = "account"  // 账号上手填的账号倍率
	RateMedian   = "median"   // 不知道：按同线路已知倍率的中位数
	RateUnknown  = "unknown"  // 同线路谁都不知道：不按成本区分
)

// AutoDetail 一个账号在一条线路上的权重是怎么算出来的（页面解释用）
type AutoDetail struct {
	Strategy   string  `json:"strategy"`
	Samples    float64 `json:"samples"`     // 近 24 小时的请求（按时间衰减后的次数）
	TTFTSec    float64 `json:"ttft_sec"`    // 首字耗时（秒，已往线路平均靠过）
	GenSec     float64 `json:"gen_sec"`     // 线路平均长度的回答要生成多久
	FailSec    float64 `json:"fail_sec"`    // 失败折算成的等待
	WaitSec    float64 `json:"wait_sec"`    // 客户等待秒数
	LaneWait   float64 `json:"lane_wait"`   // 线路平均等待
	Rate       float64 `json:"rate"`        // 上游倍率
	RateSource string  `json:"rate_source"` // measured | declared | account | median | unknown
	CacheHit   float64 `json:"cache_hit"`   // 缓存命中率 0–1
	EffRate    float64 `json:"eff_rate"`    // 有效倍率
	LaneRate   float64 `json:"lane_rate"`   // 线路平均有效倍率
	Score      float64 `json:"score"`
	Target     float64 `json:"target"` // 这次算出来的权重（还没做「每次最多变多少」的平滑）
	Smoothed   bool    `json:"smoothed,omitempty"`
	BaseSec    float64 `json:"base_sec,omitempty"` // 线路没有首字和生成时间的数据时，按这么多秒算底数
}

// evKey 证据按「账号 × 模型」合（不分分组）
type evKey struct {
	Account int64
	Model   string
}

// evStats 衰减后的证据
type evStats struct {
	attempts, ok, rescued, mid, final float64
	ttftW, ttftSum                    float64 // 首字中位数按样本数加权
	out, genMs                        float64
	cacheRead, cacheTotal             float64
}

// collectEvidence 最近 24 小时的小时桶按「账号 × 模型」合起来，越近越重。changed：凭证换过的账号只用换了以后的桶。
func collectEvidence(tr *TrafficSet, now time.Time, changed map[int64]time.Time) map[evKey]*evStats {
	out := map[evKey]*evStats{}
	if tr == nil {
		return out
	}
	from := now.Add(-autoWindow).Truncate(time.Hour).Unix()
	tr.Each(TFilter{From: from}, func(r *TRow) {
		if at, ok := changed[r.Account]; ok && r.Bucket <= at.Unix() {
			return
		}
		age := now.Sub(time.Unix(r.Bucket, 0).Add(30 * time.Minute)).Hours()
		w := math.Pow(0.5, math.Max(age, 0)/autoHalfLife)
		k := evKey{r.Account, r.Model}
		s := out[k]
		if s == nil {
			s = &evStats{}
			out[k] = s
		}
		a := r.Agg
		fails := float64(a.Errors + a.Limited)
		s.attempts += w * float64(a.Total())
		s.ok += w * float64(a.Requests)
		s.rescued += w * float64(a.Rescued)
		s.mid += w * float64(a.Midstream)
		s.final += w * math.Max(fails-float64(a.Rescued+a.Midstream), 0)
		if a.P50N > 0 {
			s.ttftW += w * float64(a.P50N)
			s.ttftSum += w * float64(a.P50N) * a.TTFTP50
		}
		s.out += w * float64(a.OutTokens)
		s.genMs += w * float64(a.GenMs)
		s.cacheRead += w * float64(a.CacheRead)
		s.cacheTotal += w * float64(a.CacheTotal)
	})
	return out
}

// autoRate 一个账号的上游倍率和来源（没有时 source 为空）
type autoRate struct {
	v      float64
	source string
}

// autoLane 要算的一条线路
type autoLane struct {
	GroupID  int64
	Model    string
	Accounts []int64 // 调度开着、支持这个模型的账号
}

// computeAuto 算一条线路上各账号的权重。prev：上一次的权重（平滑用，没有就直接用这次的）。
func computeAuto(l autoLane, ev map[evKey]*evStats, rates map[int64]autoRate, prev map[int64]float64, cfg AutoConfig) []AutoWeight {
	n := len(l.Accounts)
	if n == 0 {
		return nil
	}
	// 线路合计（所有候选的证据加在一起）
	var lane evStats
	for _, id := range l.Accounts {
		if s := ev[evKey{id, l.Model}]; s != nil {
			lane.attempts += s.attempts
			lane.ok += s.ok
			lane.rescued += s.rescued
			lane.mid += s.mid
			lane.final += s.final
			lane.ttftW += s.ttftW
			lane.ttftSum += s.ttftSum
			lane.out += s.out
			lane.genMs += s.genMs
			lane.cacheRead += s.cacheRead
			lane.cacheTotal += s.cacheTotal
		}
	}
	laneTTFT := ratio(lane.ttftSum, lane.ttftW, 0) / 1000  // 秒
	laneTPS := ratio(lane.out, lane.genMs/1000, 0)         // token / 秒
	laneOut := ratio(lane.out, lane.ok, 0)                 // 平均回答长度（近似：只算了流式、不少于 50 token 的输出）
	laneGen := ratio(laneOut, laneTPS, 0)                  // 平均回答要生成多久
	laneResc := ratio(lane.rescued, lane.attempts, 0)      // 每次尝试的失败概率
	laneMid := ratio(lane.mid, lane.attempts, 0)           //
	laneFinal := ratio(lane.final, lane.attempts, 0)       //
	laneCache := ratio(lane.cacheRead, lane.cacheTotal, 0) //
	shrink := func(sum, n, prior float64) float64 { return (sum + autoPrior*prior) / (n + autoPrior) }

	// 上游倍率：不知道的按同线路已知的中位数；谁都不知道就不按成本区分
	var known []float64
	for _, id := range l.Accounts {
		if r, ok := rates[id]; ok && r.source != "" && r.v > 0 {
			known = append(known, r.v)
		}
	}
	median := 0.0
	if len(known) > 0 {
		sort.Float64s(known)
		median = known[len(known)/2]
		if len(known)%2 == 0 {
			median = (known[len(known)/2-1] + known[len(known)/2]) / 2
		}
	}

	strat := cfg.StrategyFor(l.GroupID)
	ds := make([]AutoDetail, n)
	for i, id := range l.Accounts {
		s := ev[evKey{id, l.Model}]
		if s == nil {
			s = &evStats{}
		}
		d := AutoDetail{Strategy: strat, Samples: round1(s.attempts)}
		d.TTFTSec = shrink(s.ttftSum/1000, s.ttftW, laneTTFT)
		// 生成时间：按线路平均长度 ÷ 自己的速度；速度的样本数按「生成了几个平均长度的回答」算
		if laneOut > 0 && laneGen > 0 {
			reqs := ratio(s.out, laneOut, 0)
			gen := laneGen
			if s.out > 0 && s.genMs > 0 {
				gen = laneOut / (s.out / (s.genMs / 1000))
			}
			d.GenSec = (reqs*gen + autoPrior*laneGen) / (reqs + autoPrior)
		}
		resc := shrink(s.rescued, s.attempts, laneResc)
		mid := shrink(s.mid, s.attempts, laneMid)
		final := shrink(s.final, s.attempts, laneFinal)
		d.FailSec = resc*penaltyRescue + mid*penaltyMid + final*penaltyFinal
		if laneTTFT+laneGen < 1 { // 真实的流式请求首字 + 生成总会超过 1 秒；不到 1 秒说明这条线路基本没有计时数据
			d.BaseSec = nominalWait
		}
		d.WaitSec = d.BaseSec + d.TTFTSec + d.GenSec + d.FailSec

		// 缓存命中按 token 算：先给它 autoPrior 次「线路平均大小、平均命中」的请求
		priorTok := autoPrior * ratio(lane.cacheTotal, lane.attempts, 0)
		d.CacheHit = ratio(s.cacheRead+priorTok*laneCache, s.cacheTotal+priorTok, laneCache)
		d.CacheHit = math.Min(math.Max(d.CacheHit, 0), 1)
		switch r, ok := rates[id]; {
		case ok && r.source != "" && r.v > 0:
			d.Rate, d.RateSource = r.v, r.source
		case median > 0:
			d.Rate, d.RateSource = median, RateMedian
		default:
			d.Rate, d.RateSource = 1, RateUnknown
		}
		cf := 1.0
		if den := 1 - (1-cacheReadCost)*laneCache; den > 0 {
			cf = (1 - (1-cacheReadCost)*d.CacheHit) / den
		}
		d.EffRate = d.Rate * cf
		ds[i] = d
	}

	// 线路平均（候选之间的简单平均：没有证据的账号已经靠到线路平均上了）
	var wSum, cSum float64
	for _, d := range ds {
		wSum += d.WaitSec
		cSum += d.EffRate
	}
	laneWait, laneEff := wSum/float64(n), cSum/float64(n)
	qa, cb := 1.0, 1.0
	switch strat {
	case StrategyQuality:
		qa = 2
	case StrategyCost:
		cb = 2
	}
	var scoreSum float64
	for i := range ds {
		q, c := 1.0, 1.0
		if laneWait > 0 && ds[i].WaitSec > 0 {
			q = laneWait / ds[i].WaitSec
		}
		if laneEff > 0 && ds[i].EffRate > 0 {
			c = laneEff / ds[i].EffRate
		}
		ds[i].LaneWait, ds[i].LaneRate = round2(laneWait), round4(laneEff)
		ds[i].Score = math.Pow(q, qa) * math.Pow(c, cb)
		scoreSum += ds[i].Score
	}
	out := make([]AutoWeight, n)
	for i, id := range l.Accounts {
		d := &ds[i]
		target := 1.0
		if scoreSum > 0 {
			target = d.Score / (scoreSum / float64(n))
		}
		target = math.Min(math.Max(target, autoMinWeight), autoMaxWeight)
		d.Target = round4(target)
		w := target
		if p, ok := prev[id]; ok && p > 0 {
			p = math.Max(p, autoMinWeight) // 从初始基线搬来的极小权重（0.001 这种）从下限起步，不用十几轮才爬上来
			w = p * math.Min(math.Max(target/p, 1/cfg.MaxStep), cfg.MaxStep)
			if math.Abs(w-p)/p < autoDeadBand {
				w = p
			}
			d.Smoothed = math.Abs(w-target) > 1e-9
		}
		d.Score = round4(d.Score)
		d.TTFTSec, d.GenSec, d.FailSec, d.WaitSec = round2(d.TTFTSec), round2(d.GenSec), round2(d.FailSec), round2(d.WaitSec)
		d.CacheHit, d.EffRate, d.Rate = round4(d.CacheHit), round4(d.EffRate), round4(d.Rate)
		out[i] = AutoWeight{GroupID: l.GroupID, Model: l.Model, AccountID: id, Weight: round4(w), Detail: *d}
	}
	return out
}

func ratio(a, b, def float64) float64 {
	if b <= 0 {
		return def
	}
	return a / b
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
