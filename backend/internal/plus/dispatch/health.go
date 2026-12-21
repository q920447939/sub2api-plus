package dispatch

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
)

// Health 健康分：和渠道状态同一套算法（失败率 + 首字耗时中位数，加权；缓存不参与），按任意范围算
type Health struct {
	Rules channelstatus.Rules
}

var (
	scorer     channelstatus.DefaultScorer
	classifier channelstatus.ThresholdClassifier
)

// Status 正常 / 降级 / 异常 / 暂无数据
type Status = channelstatus.Status

func (h Health) signal(a Agg) channelstatus.Signal {
	s := channelstatus.Signal{Requests: a.Total(), Errors: a.Failed()} // 上游报错和限流都算没接住
	if a.P50N > 0 {
		v := int64(a.TTFTP50)
		s.TTFTP50Ms, s.TTFTSamples = &v, a.P50N
	}
	return s
}

func (h Health) signalWithTTFT(a Agg, ttftMs *float64, accountScoped bool) channelstatus.Signal {
	reqs, errs := a.Total(), a.Failed()
	if accountScoped {
		errs = a.accountFailed()
		reqs = a.Requests + errs
	}
	s := channelstatus.Signal{Requests: reqs, Errors: errs}
	if ttftMs != nil && a.P50N > 0 {
		v := int64(math.Round(*ttftMs))
		s.TTFTP50Ms, s.TTFTSamples = &v, a.P50N
	} else if ttftMs == nil && a.P50N > 0 && a.TTFTP50 > 0 {
		v := int64(math.Round(a.TTFTP50))
		s.TTFTP50Ms, s.TTFTSamples = &v, a.P50N
	}
	return s
}

func (h Health) scoreSignal(sig channelstatus.Signal, minSample int64) *int {
	r := h.Rules
	r.MinSample = minSample
	v := scorer.Score(sig, r)
	if v == nil {
		return nil
	}
	n := int(*v + 0.5)
	return &n
}

// Score 样本不够返回 nil
func (h Health) Score(a Agg, minSample int64) *int {
	return h.scoreSignal(h.signal(a), minSample)
}

// ScoreAccount 账号级健康分（多跳 AttemptFails 口径，兼容旧 Agg 夹具）
func (h Health) ScoreAccount(a Agg, minSample int64) *int {
	return h.scoreSignal(h.signalWithTTFT(a, nil, true), minSample)
}

// StatusOf 分数 → 状态
func (h Health) StatusOf(score *int) Status {
	if score == nil {
		return channelstatus.StatusUnknown
	}
	f := float64(*score)
	return classifier.Classify(&f, h.Rules)
}

// Slot 状态条的一格
type Slot struct {
	T       int64    `json:"t"`
	N       int64    `json:"n"`
	Failed  int64    `json:"failed,omitempty"`
	Score   *int     `json:"score"`
	Status  Status   `json:"status"`
	ErrPct  *float64 `json:"err_pct,omitempty"`
	TTFT    *float64 `json:"ttft,omitempty"` // 秒
	Reasons []string `json:"reasons,omitempty"`
	Adjusts int      `json:"adjusts,omitempty"`
}

// Gran 状态条的粒度
type Gran string

const (
	GranHour Gran = "hour" // 每小时一格
	GranDay  Gran = "day"  // 每天一格
)

// slotStarts 最近 n 格的起点（旧 → 新）
func slotStarts(now time.Time, g Gran, n int) []int64 {
	out := make([]int64, n)
	if g == GranDay {
		y, m, d := now.In(time.Local).Date()
		today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
		for i := 0; i < n; i++ {
			out[i] = today.AddDate(0, 0, i-n+1).Unix()
		}
		return out
	}
	cur := now.Truncate(time.Hour)
	for i := 0; i < n; i++ {
		out[i] = cur.Add(time.Duration(i-n+1) * time.Hour).Unix()
	}
	return out
}

// Timeline 状态条（旧 → 新）
func (h Health) Timeline(t *TrafficSet, f TFilter, g Gran, n int) []Slot {
	accountScoped := f.Account > 0 || len(f.Accounts) > 0
	starts := slotStarts(t.NowAt, g, n)
	f.From = starts[0]
	sums := make([]Agg, n)
	ttftSamples := make([][]weightedSample, n)
	t.Each(f, func(r *TRow) {
		i := slotIndex(starts, r.Bucket)
		if i >= 0 {
			sums[i] = sums[i].Add(r.Agg)
			if r.P50N > 0 && r.TTFTP50 > 0 {
				ttftSamples[i] = append(ttftSamples[i], weightedSample{val: r.TTFTP50, weight: r.P50N})
			}
		}
	})
	min := h.Rules.HistoryMinSample
	if g == GranDay {
		min = h.Rules.MinSample // 一天的量大，用「当前状态」的门槛
	}
	out := make([]Slot, n)
	for i, a := range sums {
		medMs := weightedMedianMs(ttftSamples[i])
		sc := h.scoreSignal(h.signalWithTTFT(a, medMs, accountScoped), min)
		total, failed := a.Total(), a.Failed()
		if accountScoped {
			failed = a.accountFailed()
			total = a.Requests + failed
		}
		s := Slot{T: starts[i], N: total, Failed: failed, Score: sc, Status: h.StatusOf(sc)}
		if failed > 0 {
			s.Reasons = slotReasons(a, failed, accountScoped)
		}
		if total > 0 {
			e := round1(float64(failed) * 100 / float64(total))
			s.ErrPct = &e
		}
		if medMs != nil {
			v := round1(*medMs / 1000.0)
			s.TTFT = &v
		}
		out[i] = s
	}
	return out
}

func slotReasons(a Agg, failed int64, accountScoped bool) []string {
	limited := a.ClientLimited
	if accountScoped {
		limited = a.AttemptLimited
		if limited == 0 && a.AttemptFails() == 0 && a.Limited > 0 {
			limited = a.Limited
		}
	}
	known := a.AuthFail + limited + a.Upstream5xx + a.TimeoutFail + a.NoAccountFail
	var other int64
	if failed > known {
		other = failed - known
	}
	type item struct {
		label string
		count int64
		order int
	}
	candidates := []item{
		{label: "鉴权/余额", count: a.AuthFail, order: 0},
		{label: "429 限流", count: limited, order: 1},
		{label: "上游 5xx", count: a.Upstream5xx, order: 2},
		{label: "超时/断流", count: a.TimeoutFail, order: 3},
		{label: "无可用账号", count: a.NoAccountFail, order: 4},
		{label: "上游报错", count: other, order: 5},
	}
	var items []item
	for _, c := range candidates {
		if c.count > 0 {
			items = append(items, c)
		}
	}
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].count != items[j].count {
			return items[i].count > items[j].count
		}
		return items[i].order < items[j].order
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = fmt.Sprintf("%s %d", it.label, it.count)
	}
	return out
}

func slotIndex(starts []int64, b int64) int {
	// starts 递增；返回最后一个 <= b 的下标
	lo, hi := 0, len(starts)-1
	if len(starts) == 0 || b < starts[0] {
		return -1
	}
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if starts[mid] <= b {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// Current 现在的状态：先看近 1 小时（含当前不满一小时的桶），请求不够就往前拉长，最多 24 小时
type Current struct {
	Hours  int    `json:"hours"`
	Score  *int   `json:"score"`
	Status Status `json:"status"`
	Agg    Agg    `json:"-"`
}

var currentWindows = []int{1, 2, 4, 6, 12, 24}

func (h Health) Current(t *TrafficSet, f TFilter) Current {
	accountScoped := f.Account > 0 || len(f.Accounts) > 0
	nb := t.NowBucket()
	f.From = nb - 24*3600
	byBucket := map[int64]Agg{}
	ttftByBucket := map[int64][]weightedSample{}
	t.Each(f, func(r *TRow) {
		byBucket[r.Bucket] = byBucket[r.Bucket].Add(r.Agg)
		if r.P50N > 0 && r.TTFTP50 > 0 {
			ttftByBucket[r.Bucket] = append(ttftByBucket[r.Bucket], weightedSample{val: r.TTFTP50, weight: r.P50N})
		}
	})
	var a Agg
	var samples []weightedSample
	hours := 0
	for _, w := range currentWindows {
		a = Agg{}
		samples = nil
		cutoff := nb - int64(w)*3600
		for b, x := range byBucket {
			if b > cutoff {
				a = a.Add(x)
				samples = append(samples, ttftByBucket[b]...)
			}
		}
		hours = w
		sampleN := a.Total()
		if accountScoped {
			sampleN = a.Requests + a.accountFailed()
		}
		if sampleN >= h.Rules.MinSample {
			break
		}
	}
	medMs := weightedMedianMs(samples)
	if medMs != nil {
		a.TTFTP50 = *medMs
	}
	sc := h.scoreSignal(h.signalWithTTFT(a, medMs, accountScoped), h.Rules.MinSample)
	return Current{Hours: hours, Score: sc, Status: h.StatusOf(sc), Agg: a}
}

func metricVal(key string, a Agg) (float64, bool) {
	for _, m := range metrics {
		if m.Key == key {
			return m.Value(a)
		}
	}
	return 0, false
}

func statusRank(s Status) int {
	switch s {
	case channelstatus.StatusDown:
		return 3
	case channelstatus.StatusWarn:
		return 2
	case channelstatus.StatusUp:
		return 1
	}
	return 0
}
