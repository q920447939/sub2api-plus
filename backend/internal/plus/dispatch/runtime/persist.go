package runtime

import (
	"sort"
	"time"
)

// Saved 一个「账号 × 模型」要落库的状态。时间都是绝对时间（暂停到几点、这一档从几点开始），重启后照样有效。
// 统计窗口（最近几分钟的尝试）不存：它只用来判断要不要触发，重启后重新攒，几分钟就够。
type Saved struct {
	AccountID  int64       `json:"-"`
	Model      string      `json:"-"`
	AvoidUntil time.Time   `json:"avoid_until,omitzero"`
	TripRate   float64     `json:"trip_rate,omitempty"`
	Trips      []time.Time `json:"trips,omitempty"`
	Escalated  time.Time   `json:"escalated,omitzero"`
	Ramping    bool        `json:"ramping,omitempty"`
	Tier       int         `json:"tier,omitempty"`
	TierSince  time.Time   `json:"tier_since,omitzero"`
	TierOK     int         `json:"tier_ok,omitempty"`
	TierFail   int         `json:"tier_fail,omitempty"`
	TierStay   int64       `json:"tier_stay_seconds,omitempty"`
	Welcomed   bool        `json:"welcomed,omitempty"`
	Fresh      bool        `json:"fresh,omitempty"`
	LastCause  string      `json:"last_cause,omitempty"`
	LastSeen   time.Time   `json:"last_seen,omitzero"`
}

// worth 值不值得存：暂停中、恢复期 / 放量中、时间窗里暂停过、放量开始过还没验证完。其余的是「正常」，不存（库里有就删）。
func (s *state) worth(now time.Time, win time.Duration) bool {
	if s.avoiding(now) || s.ramping || s.welcomed {
		return true
	}
	for _, t := range s.trips {
		if now.Sub(t) < win {
			return true
		}
	}
	return false
}

// Export 现在值得落库的状态（按账号、模型排序）
func (g *Guard) Export() []Saved {
	cfg := g.Config()
	now := g.now()
	var out []Saved
	g.states.Range(func(k, v any) bool {
		kk, _ := k.(key)
		s, ok := v.(*state)
		if !ok {
			return true
		}
		s.mu.Lock()
		if s.worth(now, cfg.escalateWindow()) {
			out = append(out, Saved{AccountID: kk.account, Model: kk.model, AvoidUntil: s.avoidUntil, TripRate: s.tripRate,
				Trips: append([]time.Time(nil), s.trips...), Escalated: s.escalated, Ramping: s.ramping, Tier: s.tier,
				TierSince: s.tierSince, TierOK: s.tierOK, TierFail: s.tierFail, TierStay: int64(s.tierStay / time.Second),
				Welcomed: s.welcomed, Fresh: s.fresh, LastCause: s.lastCause, LastSeen: s.lastSeen})
		}
		s.mu.Unlock()
		return true
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// Import 启动时把库里的状态装回来（已有同一个「账号 × 模型」的状态时不覆盖：内存里的更新）。
// 已经过期很久的（staleAfter 没出现过）直接丢掉。
func (g *Guard) Import(list []Saved) int {
	now := g.now()
	n := 0
	for _, x := range list {
		m := normModel(x.Model)
		if x.AccountID <= 0 || m == "" || (!x.LastSeen.IsZero() && now.Sub(x.LastSeen) > staleAfter) {
			continue
		}
		s := &state{avoidUntil: x.AvoidUntil, tripRate: x.TripRate, trips: x.Trips, escalated: x.Escalated, ramping: x.Ramping,
			tier: x.Tier, tierSince: x.TierSince, tierOK: x.TierOK, tierFail: x.TierFail, tierStay: time.Duration(x.TierStay) * time.Second,
			welcomed: x.Welcomed, fresh: x.Fresh, lastCause: x.LastCause, lastSeen: x.LastSeen}
		if s.lastSeen.IsZero() {
			s.lastSeen = now
		}
		if _, loaded := g.states.LoadOrStore(key{x.AccountID, m}, s); !loaded {
			n++
		}
	}
	return n
}

// ResetAccount 清掉一个账号的全部状态（换了地址或 Key：当成换了一个上游，重新验证）
func (g *Guard) ResetAccount(accountID int64) {
	g.states.Range(func(k, _ any) bool {
		if kk, _ := k.(key); kk.account == accountID {
			g.states.Delete(k)
		}
		return true
	})
}

// ForgetKeep 目录驱动的状态清理：只保留 keep 说还存在的（账号×模型）状态，返回删除数。
// 目录的判断（模型映射、通配符、透传、账号是否还在）由调用方提供，这里不重复实现——
// 否则两套规则迟早不一致，状态会被定时清掉。
func (g *Guard) ForgetKeep(keep func(accountID int64, model string) bool) int {
	n := 0
	g.states.Range(func(k, _ any) bool {
		kk, _ := k.(key)
		if keep(kk.account, kk.model) {
			return true
		}
		g.states.Delete(k)
		n++
		return true
	})
	return n
}
