package dispatch

import (
	"sort"
	"strings"
)

// SqueezedRow 故障保护把份额压低了的一个账号 × 线路（比同线路其他账号失败率高，或者在恢复期里）。
// 暂停分配的不在这里（见 runtime.Status），这里只列还在接、但接得比人工基准少的。
type SqueezedRow struct {
	AccountID int64   `json:"account_id"`
	GroupID   int64   `json:"group_id"`
	Model     string  `json:"model"`
	BasePct   float64 `json:"base_pct"` // 只看人工基准时的占比
	Pct       float64 `json:"pct"`      // 现在的占比
	Cap       float64 `json:"cap"`      // 故障保护给的份额上限（0–1）
	Why       string  `json:"why"`
}

// squeezed 从分配表里挑出被故障保护压低的账号 × 线路，压得多的排前面。故障保护没开时没有。
// 和调度总览、分组页、执行层用的是同一份分配结果，所以这里看到的就是线上正在发生的。
func (s *Service) squeezed(st *state) []SqueezedRow {
	out := []SqueezedRow{}
	if s.Guard == nil || !s.Guard.Config().Enabled {
		return out
	}
	layer := s.Guard.Name()
	for _, lane := range s.allocationOf(st).Lanes {
		for _, r := range lane.Rows {
			if r.Gate != "open" || r.Cap >= 1 || r.Pct >= r.BasePct || isNewcomerRamp(r) { // 新接入放量不是故障，不列在「份额被压低」里
				continue
			}
			var why []string
			for _, step := range r.Steps {
				if step.Layer == layer {
					why = append(why, step.Note)
				}
			}
			out = append(out, SqueezedRow{AccountID: r.AccountID, GroupID: lane.GroupID, Model: lane.Model, BasePct: r.BasePct,
				Pct: r.Pct, Cap: r.Cap, Why: strings.Join(why, "；")})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := out[i].BasePct-out[i].Pct, out[j].BasePct-out[j].Pct
		if di != dj {
			return di > dj
		}
		if out[i].AccountID != out[j].AccountID {
			return out[i].AccountID < out[j].AccountID
		}
		if out[i].GroupID != out[j].GroupID {
			return out[i].GroupID < out[j].GroupID
		}
		return out[i].Model < out[j].Model
	})
	return out
}
