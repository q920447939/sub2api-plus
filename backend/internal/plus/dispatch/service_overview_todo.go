package dispatch

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

// TodoItem 待处理事项：一个账号一条，一句结论加一个去处
type TodoItem struct {
	Platform  string   `json:"platform"`
	Level     string   `json:"level"` // bad | warn
	Kind      string   `json:"kind"`  // 标签：具体失败原因 / 成功率偏低 / 反复暂停 / 零权重
	AccountID int64    `json:"account_id"`
	Name      string   `json:"name"`
	GroupID   int64    `json:"group_id,omitempty"` // 线路类待办才有（没有具体账号）
	Model     string   `json:"model,omitempty"`
	Groups    []string `json:"groups"`
	OK        int64    `json:"ok"`
	Fail      int64    `json:"fail"`
	Detail    string   `json:"detail"`
}

// guardFacts 故障保护 24 小时内对这个账号做过什么（没有就是空串）
func guardFacts(avoids, escalates int) string {
	if avoids == 0 {
		return ""
	}
	s := fmt.Sprintf("；故障保护 24 小时内暂停分配 %d 次", avoids)
	if escalates > 0 {
		s += fmt.Sprintf("、反复暂停 %d 次", escalates)
	}
	return s
}

// todo 待处理事项（近 24 小时）。失败原因来自上游原话，暂停和反复暂停来自故障保护的履历；
// 标了「已知」的账号不列，只返回有几个
func (s *Service) todo(ctx context.Context, st *state, rc map[int64]ruleCount, states map[int64]string) ([]TodoItem, int) {
	since := st.now.Add(-24 * time.Hour)
	top := map[int64]TopFailure{}
	if s.Failures != nil {
		if m, err := s.Failures.TopFailures(ctx, since); err != nil {
			log.Printf("[plus.dispatch] top failures: %v", err)
		} else {
			top = m
		}
	}
	avoids, escalates := map[int64]int{}, map[int64]int{}
	if s.Timeline != nil {
		if ev, err := s.Timeline.ListTimeline(ctx, TimelineFilter{Since: since, Limit: 500}); err != nil {
			log.Printf("[plus.dispatch] list timeline: %v", err)
		} else {
			for _, e := range ev {
				switch e.Kind {
				case "avoid":
					avoids[e.AccountID]++
				case "escalate":
					escalates[e.AccountID]++
				}
			}
		}
	}
	bills := s.billingSummaries(ctx)
	from := st.tr.NowBucket() - 23*3600
	gateCfg := GateConfig{}
	var gateStates map[int64]GateState
	if s.GateLayer != nil {
		gateCfg = s.GateLayer.Config()
		gateStates = s.GateLayer.States()
	}
	out := []TodoItem{}
	snoozed := 0
	for _, a := range st.serving("") {
		d := st.tr.Sum(TFilter{Account: a.ID, From: from})
		good, bad := d.Requests, d.accountFailed()
		it := TodoItem{Platform: a.Platform, AccountID: a.ID, Name: a.Name, Groups: st.cat.GroupNames(a.Groups), OK: good, Fail: bad}
		why := top[a.ID].Reason
		zero := rc[a.ID].mostlyZero()
		bill := bills[a.ID]
		// 上游余额：已用完或 6 小时内用完的最急，排在最前；一天内用完的排在「调用失败多」之后
		urgent := bill.Low && (bill.Empty || (bill.HoursLeft != nil && *bill.HoursLeft < 6))
		gs, gated := gateStates[a.ID]
		gated = gated && gs.Blocked(st.now, gateCfg)
		detFault, detStale := s.detectFacts(st, a)
		switch {
		case gated:
			it.Level = "bad"
			switch gs.Kind {
			case GateKindKey:
				it.Kind = "Key 失效"
			default:
				it.Kind = "余额用完"
			}
			it.Detail = gateTodoText(gs, st.now)
		case urgent:
			it.Level, it.Kind, it.Detail = "bad", "上游余额不足", lowBalanceText(bill)
		case isFailing(good, bad):
			it.Level, it.Kind = "bad", "调用失败多"
			it.Detail = fmt.Sprintf("近 24 小时 %d 次成功、%d 次失败", good, bad)
			if why != "" {
				it.Kind = why
				it.Detail += "，主要原因：" + why
			}
			it.Detail += guardFacts(avoids[a.ID], escalates[a.ID])
			if zero {
				it.Detail += "；同时是零权重"
			}
		case bill.Low:
			it.Level, it.Kind, it.Detail = "warn", "上游余额不足", lowBalanceText(bill)
		case zero && good == 0 && a.IsNew(newAccountDays, st.now):
			it.Level, it.Kind = "warn", "零权重"
			it.Detail = "新接入账号，多数线路的基准权重为 0，没有分到流量；要不要放量需要人决定"
		case isLowRate(good, bad):
			it.Level, it.Kind = "warn", "成功率偏低"
			if states[a.ID] == StateReduced {
				// 故障保护已经压低了它的份额，和平台卡片、分组页、上游账号页统一叫「故障降权」
				it.Kind = "故障降权"
			}
			it.Detail = fmt.Sprintf("近 24 小时 %d 次成功、%d 次失败（失败率 %.0f%%）", good, bad, float64(bad)*100/float64(good+bad))
			if why != "" {
				it.Detail += "，主要原因：" + why
			}
		case escalates[a.ID] > 0:
			it.Level, it.Kind = "warn", "反复暂停"
			it.Detail = fmt.Sprintf("故障保护 24 小时内暂停分配 %d 次、反复暂停 %d 次，建议转入受限；目前只记录，由人决定", avoids[a.ID], escalates[a.ID])
		case detFault != "":
			it.Level, it.Kind, it.Detail = "bad", "检测测不了", detFault
		case detStale != "":
			it.Level, it.Kind, it.Detail = "warn", "没有在检测", detStale
		default:
			continue
		}
		if _, known := st.snooze[a.ID]; known {
			snoozed++
			continue
		}
		out = append(out, it)
	}
	// 线路上没有能接的账号：请求会被直接拒绝，和账号无关，单独列
	dead := 0
	for _, lane := range s.allocationOf(st).Lanes {
		if lane.Mode != "dead" || dead >= 10 {
			continue
		}
		dead++
		g := st.cat.Groups[lane.GroupID]
		platform := ""
		if g != nil {
			platform = g.Platform
		}
		gName := st.groupName(lane.GroupID)
		groups := []string{}
		if gName != "" {
			groups = []string{gName}
		}
		out = append(out, TodoItem{
			Platform: platform,
			Level:    "bad",
			Kind:     "线路没有账号可接",
			GroupID:  lane.GroupID,
			Model:    lane.Model,
			Name:     gName + " · " + lane.Model,
			Groups:   groups,
			Detail:   "这条线路上没有能接的账号，请求会被直接拒绝；去分组页看看是模型没人支持还是都被闸门 / 冷却拦住了",
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level == "bad"
		}
		return out[i].Fail > out[j].Fail
	})
	return out, snoozed
}

// gateTodoText 闸门待办的一句话：什么证据、什么时候、该做什么
func gateTodoText(gs GateState, now time.Time) string {
	what := "明确读到余额用完"
	if gs.Kind == GateKindKey {
		what = "上游一直拒绝这个 Key 的鉴权"
	}
	out := what
	if !gs.ObservedAt.IsZero() {
		out += "（" + gs.ObservedAt.Format("01-02 15:04") + "）"
	}
	out += "，已停止给它分配"
	if gs.AckUntil != nil && gs.AckUntil.After(now) {
		out += fmt.Sprintf("，人工确认过，到 %s 前继续观察", gs.AckUntil.Format("01-02 15:04"))
	} else if gs.Kind == GateKindKey {
		out += "；换 Key 或确认账号已恢复后点「立即读取」"
	} else {
		out += "；充值后点「确认已充值」立即恢复"
	}
	return out
}

// detectFacts 检测相关的两个结论：连续测不了（bad）、计划到期没跑（warn）。一个账号最多各一句。
func (s *Service) detectFacts(st *state, a *CatAccount) (fault, stale string) {
	if st.det == nil {
		return "", ""
	}
	now := st.now
	faultN := st.cfg.FaultRuns
	if faultN <= 0 {
		faultN = 3
	}
	for _, p := range st.det.Plans {
		if !p.Enabled || p.Platform != a.Platform {
			continue
		}
		if len(p.AccountIDs) > 0 && !containsID(p.AccountIDs, a.ID) {
			continue
		}
		it := st.det.Item(p.ItemID)
		if it == nil || !it.Enabled {
			continue
		}
		for _, m := range p.Models {
			if !a.Supports(m) {
				continue
			}
			rs := st.det.RunsFor(p.ItemID, a, m)
			if len(rs) == 0 {
				// 从没测过：计划到点没跑也算「没有在检测」
				if stale == "" && !p.NextRunAt.IsZero() && now.Sub(p.NextRunAt) > time.Duration(2*p.IntervalMinutes)*time.Minute {
					stale = fmt.Sprintf("「%s」计划每 %d 分钟测一次，%s 这条线路一次都没跑过，最近一次到点时间是 %s",
						it.Name, p.IntervalMinutes, m, p.NextRunAt.Format("01-02 15:04"))
				}
				continue
			}
			if fault == "" && len(rs) >= faultN && now.Sub(rs[0].QueuedAt) < 24*time.Hour {
				n := 0
				for i := 0; i < faultN && i < len(rs); i++ {
					if rs[i].Outcome == OutcomeError {
						n++
					}
				}
				if n == faultN {
					reason := rs[0].Error
					if reason == "" {
						reason = rs[0].Summary
					}
					fault = fmt.Sprintf("「%s」连续 %d 次请求出错，最后一次在 %s：%s；先检查账号直连和 Key，再手动重测",
						it.Name, faultN, rs[0].QueuedAt.Format("01-02 15:04"), truncateText(reason, 80))
				}
			}
			if stale == "" {
				lastAt := rs[0].QueuedAt
				if missed := lastAt.Add(time.Duration(2*p.IntervalMinutes) * time.Minute); now.After(missed) {
					stale = fmt.Sprintf("「%s」计划每 %d 分钟测一次，%s 这条线路最近一次是 %s（%s 前），检测队列可能卡住或计划被停用",
						it.Name, p.IntervalMinutes, m, lastAt.Format("01-02 15:04"), clockText(now.Sub(lastAt)))
				}
			}
		}
	}
	return fault, stale
}

// clockText 人看的时长：2 小时 5 分 / 45 分钟 / 3 天
func clockText(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d 小时 %d 分", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
}

// truncateText 按字符截断（不切坏中文）
func truncateText(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
