package runtime

import (
	"sync"
	"time"
)

type bucket struct {
	slot      int64 // 第几个 10 秒
	attempts  int
	failures  int
	lastCause string
}

// state 一个「账号 × 模型」的运行时状态。所有字段由 mu 保护。
type state struct {
	mu         sync.Mutex
	buckets    [bucketCount]bucket
	avoidUntil time.Time   // 暂停分配到什么时候
	tripRate   float64     // 触发暂停时的失败率（统计窗口随后清空，「至少保留」挑先放回谁时用它）
	trips      []time.Time // 时间窗内每次暂停分配的时间
	escalated  time.Time   // 最近一次「建议转入受限」

	// 恢复期：份额上限按档逐级放开
	ramping   bool
	tier      int           // 当前第几档（从 0 起）
	tierSince time.Time     // 进入这一档的时间
	tierOK    int           // 这一档里累计的成功
	tierFail  int           // 这一档里累计的失败
	tierStay  time.Duration // 每一档至少停留多久（退档后翻倍，恢复期结束后重置）
	welcomed  bool          // 新接入放量已经开始过：只开始一次，走完或被故障保护接管以后不再重来
	fresh     bool          // 现在的恢复期是新接入放量（页面上写「新接入放量」，不写「恢复期」）

	lastCause string
	lastSeen  time.Time
}

func slotOf(t time.Time) int64 { return t.UnixNano() / int64(bucketSpan) }

func (s *state) add(now time.Time, failed bool, cause string) {
	slot := slotOf(now)
	b := &s.buckets[slot%bucketCount]
	if b.slot != slot {
		*b = bucket{slot: slot}
	}
	b.attempts++
	if failed {
		b.failures++
		b.lastCause = cause
		s.lastCause = cause
	}
	s.lastSeen = now
}

// counts 最近 n 个桶的尝试和失败
func (s *state) counts(now time.Time, n int) (attempts, failures int) {
	cur := slotOf(now)
	for i := range s.buckets {
		b := &s.buckets[i]
		if age := cur - b.slot; age >= 0 && age < int64(n) {
			attempts += b.attempts
			failures += b.failures
		}
	}
	return
}

func (s *state) clearWindow() { s.buckets = [bucketCount]bucket{} }

// evidence 判断用的证据：先看统计窗口；窗口里的请求不够 EvidenceSamples 次，就一个桶一个桶往前多看，
// 直到够数或者到最长回看为止。大账号窗口里很快攒够，几秒就能反应；小账号靠多看一会儿凑够证据，
// 不会因为 2 分钟里只有三四个请求就永远「证据不足」。
func (s *state) evidence(now time.Time, cfg Config) (attempts, failures int) {
	attempts, failures, _ = s.look(now, cfg)
	return attempts, failures
}

// look 和 evidence 一样，另外返回实际往前看了多少个桶（页面上写「往前看了多久」用）
func (s *state) look(now time.Time, cfg Config) (attempts, failures, buckets int) {
	span := cfg.window()
	attempts, failures = s.counts(now, span)
	if attempts >= cfg.EvidenceSamples {
		return attempts, failures, span
	}
	var at, fl [bucketCount]int // 按「几个桶之前」归拢
	cur := slotOf(now)
	for i := range s.buckets {
		b := &s.buckets[i]
		if age := cur - b.slot; age >= 0 && age < bucketCount {
			at[age], fl[age] = b.attempts, b.failures
		}
	}
	attempts, failures = 0, 0
	for age := 0; age < min(cfg.evidenceSpan(), bucketCount); age++ {
		attempts += at[age]
		failures += fl[age]
		buckets = age + 1
		if age+1 >= span && attempts >= cfg.EvidenceSamples {
			break
		}
	}
	return attempts, failures, max(buckets, span)
}

func (s *state) avoiding(now time.Time) bool { return now.Before(s.avoidUntil) }

// recentTrips 时间窗（win）内的暂停次数（顺带丢掉更早的）
func (s *state) recentTrips(now time.Time, win time.Duration) int {
	keep := s.trips[:0]
	for _, t := range s.trips {
		if now.Sub(t) < win {
			keep = append(keep, t)
		}
	}
	s.trips = keep
	return len(keep)
}

// ---------- 恢复期 ----------

// startRamp 进入恢复期：从最低一档开始，停留时间回到默认
func (s *state) startRamp(cfg Config, since time.Time) {
	s.ramping, s.tier, s.tierSince = true, 0, since
	s.tierOK, s.tierFail = 0, 0
	s.tierStay = cfg.rampStay()
}

// advance 升一档；走完最后一档，恢复期结束（回到基准份额）
func (s *state) advance(cfg Config, now time.Time) {
	s.tier++
	s.tierSince, s.tierOK, s.tierFail = now, 0, 0
	if s.tier >= len(cfg.RampSteps) {
		s.ramping, s.tier, s.tierStay = false, 0, 0
		s.fresh = false
	}
}

// fallback 退回上一档，之后每一档的停留时间翻倍（恢复期结束后恢复默认）
func (s *state) fallback(cfg Config, now time.Time) {
	s.tier = max(s.tier-1, 0)
	s.tierStay = min(max(s.tierStay, cfg.rampStay())*2, maxRampStay)
	s.tierSince, s.tierOK, s.tierFail = now, 0, 0
}

// rampRecord 恢复期里记一次结果：成功够了且停留够了升档；这一档里失败太多退档
func (s *state) rampRecord(cfg Config, now time.Time, failed bool) {
	if !failed {
		s.tierOK++
		s.rampTick(cfg, now)
		return
	}
	s.tierFail++
	if s.tierFail >= rampMinFailures && float64(s.tierFail) >= cfg.RampFailRate*float64(s.tierOK+s.tierFail) {
		s.fallback(cfg, now)
	}
}

// rampTick 看这一档该不该升：成功次数和停留时间都够才升。没有成功的请求就没有证据，停在这一档不动——
// 停得太久升不上去，由页面提示人来处理（view.stalled），不会自己放开。
func (s *state) rampTick(cfg Config, now time.Time) {
	if s.tierOK >= cfg.RampSuccesses && now.Sub(s.tierSince) >= s.tierStay {
		s.advance(cfg, now)
	}
}

// ---------- 这一刻对分配的影响 ----------

// view 只读，不改状态
type view struct {
	span     int // 判断用的证据实际往前看了多少个桶（请求少时比统计窗口长）
	avoiding bool
	until    time.Time // 暂停到什么时候
	attempts int       // 统计窗口里
	failures int
	rate     float64 // 窗口失败率；暂停中是触发时的失败率
	ramping  bool
	tier     int     // 恢复期第几档（从 1 起）
	tiers    int     // 一共几档
	tierCap  float64 // 这一档的份额上限
	stalled  bool    // 恢复期里在这一档停得太久、一直升不上去（只提示，不放开）
	fresh    bool    // 这个恢复期是新接入放量
}

func (s *state) view(cfg Config, now time.Time) view {
	n, f, sp := s.look(now, cfg)
	v := view{span: sp, avoiding: s.avoiding(now), until: s.avoidUntil, attempts: n, failures: f}
	switch {
	case v.avoiding:
		v.rate = s.tripRate
	case n > 0:
		v.rate = float64(f) / float64(n)
	}
	if s.ramping && !v.avoiding && len(cfg.RampSteps) > 0 {
		i := min(s.tier, len(cfg.RampSteps)-1)
		v.ramping, v.tier, v.tiers, v.tierCap = true, i+1, len(cfg.RampSteps), cfg.RampSteps[i]
		v.fresh = s.fresh
		v.stalled = now.Sub(s.tierSince) >= cfg.rampStall()
	}
	return v
}
