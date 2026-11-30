package dispatch

import (
	"context"
	"fmt"
	"log"
	"sort"
	"time"
)

// TodoItem 待处理事项：一个账号一条，一句结论加一个去处
type TodoItem struct {
	Platform  string   `json:"platform"`
	Level     string   `json:"level"` // bad | warn
	Kind      string   `json:"kind"`  // 标签：具体失败原因 / 成功率偏低 / 反复暂停 / 零权重
	AccountID int64    `json:"account_id"`
	Name      string   `json:"name"`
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
	out := []TodoItem{}
	snoozed := 0
	for _, a := range st.serving("") {
		d := st.tr.Sum(TFilter{Account: a.ID, From: from})
		good, bad := d.Requests, d.Failed()
		it := TodoItem{Platform: a.Platform, AccountID: a.ID, Name: a.Name, Groups: st.cat.GroupNames(a.Groups), OK: good, Fail: bad}
		why := top[a.ID].Reason
		zero := rc[a.ID].mostlyZero()
		bill := bills[a.ID]
		// 上游余额：已用完或 6 小时内用完的最急，排在最前；一天内用完的排在「调用失败多」之后
		urgent := bill.Low && (bill.Empty || (bill.HoursLeft != nil && *bill.HoursLeft < 6))
		switch {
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
		default:
			continue
		}
		if _, known := st.snooze[a.ID]; known {
			snoozed++
			continue
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level == "bad"
		}
		return out[i].Fail > out[j].Fail
	})
	return out, snoozed
}
