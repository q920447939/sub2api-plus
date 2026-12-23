package dispatch

import (
	"context"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// 分配表：每条线路（分组 × 模型）上每个账号「为什么是这个比例」。
// 和执行层用同一个 alloc.Policy（人工基准 + 系统层），只是打开了解释模式，所以看到的就是线上会发生的分配。

// AllocRow 一个账号在一条线路上的分配结果
type AllocRow struct {
	AccountID  int64        `json:"account_id"`
	Weight     float64      `json:"weight"`   // 人工基准权重（没设 = 1）
	BasePct    float64      `json:"base_pct"` // 只看人工基准时的占比
	Factor     float64      `json:"factor"`   // 系统折扣，1 = 不打折
	Cap        float64      `json:"cap"`      // 系统给的份额上限（0–1），1 = 不限
	Gate       string       `json:"gate"`     // open / fallback / block
	Locked     bool         `json:"locked"`
	Pct        float64      `json:"pct"` // 最终占比
	Steps      []alloc.Step `json:"steps"`
	BaseSource string       `json:"base_source"`          // manual | auto | 空（没设，按默认权重）
	Auto       *AutoDetail  `json:"auto,omitempty"`       // 自动权重是怎么算出来的
	ExpiresAt  *time.Time   `json:"expires_at,omitempty"` // 人工设定什么时候到期
}

// AllocLane 一条线路（分组 × 模型）
type AllocLane struct {
	GroupID  int64      `json:"group_id"`
	Model    string     `json:"model"`
	Requests int64      `json:"requests"`         // 近 24 小时
	Mode     string     `json:"mode"`             // serving / fallback / dead
	Reason   string     `json:"reason,omitempty"` // dead 时的原因码（no_candidate / model_unavailable / ...）
	Rows     []AllocRow `json:"rows"`
}

// AllocationView 分配表
type AllocationView struct {
	Apply bool        `json:"apply"` // 「权重设置生效」关着时，线上不按这张表分
	Lanes []AllocLane `json:"lanes"`
	Names NameMap     `json:"names"`
}

// Allocation 近 24 小时有流量的每条线路的分配表
func (s *Service) Allocation(ctx context.Context) (*AllocationView, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	return s.allocationOf(st), nil
}

// allocationOf 用已经加载好的状态算分配表（调度总览、分组页也要用，不用再加载一遍）
func (s *Service) allocationOf(st *state) *AllocationView {
	sys := s.systemLayers()
	l := NewLanes(st.cat, st.tr, st.rules, sys...).WithLocks(st.locks)
	v := &AllocationView{Apply: st.cfg.Apply, Lanes: []AllocLane{}, Names: st.names()}
	for _, gid := range st.cat.GroupIDs {
		for _, m := range l.GroupModels(gid) {
			if lane, found := l.explain(gid, m); found {
				v.Lanes = append(v.Lanes, lane)
			}
		}
	}
	return v
}

// explain 算一条线路并带上每个账号的解释；没有账号能接这个模型时 found = false
func (l *Lanes) explain(groupID int64, m laneModel) (lane AllocLane, found bool) {
	cand := l.candidates(groupID, m.Model)
	if len(cand) == 0 {
		return AllocLane{}, false
	}
	cs := make([]alloc.Candidate, len(cand))
	for i, a := range cand {
		cs[i] = alloc.Candidate{AccountID: a.ID, Supports: true}
	}
	al := alloc.Lane{GroupID: groupID, Model: m.Model}
	base := alloc.NewBaseTable(baseRules(l.base), nil).WithLocks(l.locks)
	plan := (&alloc.Policy{Base: base, System: l.system}).Plan(al, cs, true)
	only := (&alloc.Policy{Base: base}).Plan(al, cs, false)

	lane = AllocLane{GroupID: groupID, Model: m.Model, Requests: m.N, Mode: modeName(plan.Mode), Rows: make([]AllocRow, 0, len(plan.Entries))}
	for _, e := range plan.Entries {
		steps := e.Trace
		if steps == nil {
			steps = []alloc.Step{}
		}
		lane.Rows = append(lane.Rows, AllocRow{AccountID: e.AccountID, Weight: e.Weight, BasePct: round1(only.Share(e.AccountID) * 100),
			Factor: e.Factor, Cap: e.Cap, Gate: e.Gate.String(), Locked: e.Locked, Pct: round1(e.Share * 100), Steps: steps})
		row := &lane.Rows[len(lane.Rows)-1]
		if r := effectiveRule(l.base, e.AccountID, groupID, m.Model); r != nil {
			row.BaseSource, row.ExpiresAt = r.Source, r.ExpiresAt
			if r.Auto() {
				row.BaseSource, row.Auto = SourceAuto, r.Detail
			}
		}
	}
	sort.SliceStable(lane.Rows, func(i, j int) bool {
		if lane.Rows[i].Pct != lane.Rows[j].Pct {
			return lane.Rows[i].Pct > lane.Rows[j].Pct
		}
		return lane.Rows[i].AccountID < lane.Rows[j].AccountID
	})
	return lane, true
}

func modeName(m alloc.Mode) string {
	switch m {
	case alloc.FallbackOnly:
		return "fallback"
	case alloc.Dead:
		return "dead"
	}
	return "serving"
}

// systemLayers 页面算分配用的系统层。统一走注册表（和执行层 hook.New 同一个对象），
// 不再各自维护一份列表。
func (s *Service) systemLayers() []alloc.Layer {
	if s.Policy != nil {
		return []alloc.Layer{s.Policy}
	}
	if s.Guard != nil { // 单测里只构造了 Guard
		return []alloc.Layer{s.Guard}
	}
	return nil
}
