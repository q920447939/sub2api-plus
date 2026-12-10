package runtime

import (
	"sort"
	"time"
)

// Status 一个「账号 × 模型」现在的情况（页面用）
type Status struct {
	SpanSeconds int        `json:"span_seconds"` // 次数和失败数是往前看了多少秒得到的（请求少时比统计窗口长）
	AccountID   int64      `json:"account_id"`
	Model       string     `json:"model"`
	Attempts    int        `json:"attempts"` // 统计窗口内
	Failures    int        `json:"failures"`
	AvoidUntil  *time.Time `json:"avoid_until,omitempty"` // 暂停分配到什么时候
	Ramping     bool       `json:"ramping"`               // 在恢复期
	Tier        int        `json:"tier,omitempty"`        // 恢复期第几档（从 1 起）
	Tiers       int        `json:"tiers,omitempty"`       // 一共几档
	TierCap     float64    `json:"tier_cap,omitempty"`    // 这一档的份额上限（0–1）
	Stalled     bool       `json:"stalled,omitempty"`     // 恢复期里在这一档停得太久、一直升不上去（只提示，不放开）
	AvoidsHour  int        `json:"avoids_hour"`           // 时间窗内暂停分配的次数
	EscalatedAt *time.Time `json:"escalated_at,omitempty"`
	LastCause   string     `json:"last_cause,omitempty"`
	LastSeen    time.Time  `json:"last_seen"`
	Fresh       bool       `json:"fresh,omitempty"` // 这个恢复期是新接入放量
}

// mkStatus 读一个「账号 × 模型」的当前状态。调用方必须已经持有 s.mu——
// recentTrips 会顺手丢掉过期的暂停记录，是写操作。
func mkStatus(kk key, s *state, cfg Config, now time.Time) Status {
	vw := s.view(cfg, now)
	st := Status{AccountID: kk.account, Model: kk.model, Attempts: vw.attempts, Failures: vw.failures, Ramping: vw.ramping,
		Tier: vw.tier, Tiers: vw.tiers, TierCap: vw.tierCap, Stalled: vw.stalled, SpanSeconds: vw.span * int(bucketSpan/time.Second), AvoidsHour: s.recentTrips(now, cfg.escalateWindow()),
		LastCause: s.lastCause, LastSeen: s.lastSeen, Fresh: vw.fresh}
	if vw.avoiding {
		t := s.avoidUntil
		st.AvoidUntil = &t
	}
	if !s.escalated.IsZero() && now.Sub(s.escalated) < cfg.escalateWindow() {
		t := s.escalated
		st.EscalatedAt = &t
	}
	return st
}

// Now 故障保护自己的时钟（测试里可以替换；Explain 判断「暂停到什么时候」要和它保持一致）
func (g *Guard) Now() time.Time { return g.now() }

// Status 取一个「账号 × 模型」的当前状态；没有状态记录时返回 false。
// Explain 用它解释「为什么这条线路上的账号被压了份额 / 暂停了」。
func (g *Guard) Status(accountID int64, model string) (Status, bool) {
	v, ok := g.states.Load(key{account: accountID, model: normModel(model)})
	if !ok {
		return Status{}, false
	}
	s, ok := v.(*state)
	if !ok {
		return Status{}, false
	}
	cfg := g.Config()
	now := g.now()
	s.mu.Lock()
	st := mkStatus(key{account: accountID, model: normModel(model)}, s, cfg, now)
	s.mu.Unlock()
	return st, true
}

// Snapshot 有动静的（暂停中、恢复期、时间窗内暂停过）排前面，然后是其余有流量的
func (g *Guard) Snapshot() []Status {
	cfg := g.Config()
	now := g.now()
	var out []Status
	g.states.Range(func(k, v any) bool {
		kk, okK := k.(key)
		s, okS := v.(*state)
		if !okK || !okS {
			return true
		}
		s.mu.Lock()
		st := mkStatus(kk, s, cfg, now)
		s.mu.Unlock()
		out = append(out, st)
		return true
	})
	weight := func(s Status) int {
		switch {
		case s.AvoidUntil != nil:
			return 0
		case s.Ramping:
			return 1
		case s.AvoidsHour > 0:
			return 2
		}
		return 3
	}
	sort.Slice(out, func(i, j int) bool {
		if wi, wj := weight(out[i]), weight(out[j]); wi != wj {
			return wi < wj
		}
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		return out[i].Model < out[j].Model
	})
	return out
}
