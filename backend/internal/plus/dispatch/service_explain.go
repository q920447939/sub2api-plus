package dispatch

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// 统一解释：一条线路上每个账号为什么是现在这个结果。
// 和热路径用同一个 alloc.Policy（人工基准 + 系统层），系统层就是执行层那份注册表。

// ExplainRow 解释表的一行
type ExplainRow struct {
	AccountID   int64        `json:"account_id"`
	AccountName string       `json:"account_name"`
	GroupID     int64        `json:"group_id"`
	Model       string       `json:"model"`
	Included    bool         `json:"included"` // 还会被选中（Fallback 也算：没有别的账号时由它接）
	Gate        string       `json:"gate"`     // open / fallback / block
	Pct         float64      `json:"pct"`
	BasePct     float64      `json:"base_pct"` // 只看人工基准时的占比
	Reason      *Reason      `json:"reason,omitempty"`
	Chain       []Reason     `json:"chain"`
	Steps       []alloc.Step `json:"steps"`
}

// ExplainView 解释结果
type ExplainView struct {
	AsOf     time.Time    `json:"as_of"`
	Apply    bool         `json:"apply"`
	GroupID  int64        `json:"group_id,omitempty"`
	Model    string       `json:"model,omitempty"`
	Mode     string       `json:"mode,omitempty"` // serving / fallback / dead
	LaneDead bool         `json:"lane_dead"`      // 这条线路没有任何账号能接
	Rows     []ExplainRow `json:"rows"`
	Names    NameMap      `json:"names"`
}

// Explain 解释一个账号或一条线路。传 group_id 时按线路；只传 account_id 时看它的所有分组和模型。
func (s *Service) Explain(ctx context.Context, accountID, groupID int64, model string) (*ExplainView, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	model = strings.TrimSpace(model)
	v := &ExplainView{AsOf: st.now, Apply: st.cfg.Apply, GroupID: groupID, Model: model, Rows: []ExplainRow{}, Names: st.names()}
	switch {
	case groupID > 0 && model != "":
		s.explainLane(st, v, groupID, model, accountID)
	case groupID > 0:
		l := st.lanes()
		for _, m := range l.GroupModels(groupID) {
			s.explainLane(st, v, groupID, m.Model, accountID)
		}
	case accountID > 0:
		a := st.cat.Accounts[accountID]
		if a == nil {
			return nil, ErrNotFound
		}
		var models []string
		if model != "" {
			models = []string{model}
		} else {
			seen := map[string]bool{}
			for _, m := range st.accountModels(a) {
				if !seen[m.Model] {
					seen[m.Model] = true
					models = append(models, m.Model)
				}
			}
			for _, m := range a.Models { // 新账号没有流量，映射里写的模型也要能解释
				if !seen[m] {
					seen[m] = true
					models = append(models, m)
				}
			}
		}
		sort.Strings(models)
		for _, gid := range a.Groups {
			for _, m := range models {
				s.explainLane(st, v, gid, m, accountID)
			}
		}
	default:
		return nil, fmt.Errorf("%w：需要 account_id 或 group_id", ErrInvalid)
	}
	if accountID > 0 {
		rows := v.Rows[:0]
		for _, r := range v.Rows {
			if r.AccountID == accountID {
				rows = append(rows, r)
			}
		}
		v.Rows = rows
	}
	if v.Rows == nil {
		v.Rows = []ExplainRow{}
	}
	if len(v.Rows) > 0 && groupID > 0 && model != "" && v.Mode == "" {
		v.Mode = "serving"
	}
	return v, nil
}

// explainLane 把一条线路上参与调度（或指定的目标）账号解释出来
func (s *Service) explainLane(st *state, v *ExplainView, groupID int64, model string, targetAccountID int64) {
	g := st.cat.Groups[groupID]
	if g == nil {
		return
	}
	lane := alloc.Lane{GroupID: groupID, Model: model}
	base := alloc.NewBaseTable(baseRules(st.rules), nil).WithLocks(st.locks)
	var cands []alloc.Candidate
	var rows []ExplainRow
	for _, id := range g.Accounts {
		a := st.cat.Accounts[id]
		if a == nil {
			continue
		}
		switch {
		case !a.Serving():
			if targetAccountID == 0 || id != targetAccountID {
				continue
			}
			chain := []Reason{{Code: ReasonNotServing, Detail: notServingText(a)}}
			rows = append(rows, ExplainRow{AccountID: id, AccountName: a.Name, GroupID: groupID, Model: model, Gate: "block",
				Reason: Dominant(chain), Chain: chain, Steps: []alloc.Step{}})
		case !a.Supports(model):
			if targetAccountID == 0 || id != targetAccountID {
				continue
			}
			chain := []Reason{{Code: ReasonNotSupporting, Detail: "账号没有这个模型"}}
			rows = append(rows, ExplainRow{AccountID: id, AccountName: a.Name, GroupID: groupID, Model: model, Gate: "block",
				Reason: Dominant(chain), Chain: chain, Steps: []alloc.Step{}})
		default:
			cands = append(cands, alloc.Candidate{AccountID: id, Supports: true})
		}
	}
	if len(cands) == 0 {
		v.Mode, v.LaneDead = "dead", true
		v.Rows = append(v.Rows, sortExplain(rows)...)
		return
	}
	sys := s.systemLayers()
	plan := (&alloc.Policy{Base: base, System: sys}).Plan(lane, cands, true)
	only := (&alloc.Policy{Base: base}).Plan(lane, cands, false)
	v.Mode = modeName(plan.Mode)
	if plan.Mode == alloc.Dead {
		v.LaneDead = true
	}
	for _, e := range plan.Entries {
		chain := s.explainChain(st, lane, e.AccountID, e.Locked)
		if chain == nil {
			chain = []Reason{}
		}
		steps := e.Trace
		if steps == nil {
			steps = []alloc.Step{}
		}
		rows = append(rows, ExplainRow{AccountID: e.AccountID, AccountName: st.accountName(e.AccountID), GroupID: groupID, Model: model,
			Included: e.Gate != alloc.Block, Gate: e.Gate.String(), Pct: round1(e.Share * 100),
			BasePct: round1(only.Share(e.AccountID) * 100), Reason: Dominant(chain), Chain: chain, Steps: steps})
	}
	v.Rows = append(v.Rows, sortExplain(rows)...)
}

// explainChain 账号自身的原因（闸门/冷却/故障保护）+ 人工设定/自动权重的来源
func (s *Service) explainChain(st *state, lane alloc.Lane, accountID int64, locked bool) []Reason {
	var chain []Reason
	if s.Policy != nil {
		chain = append(chain, s.Policy.Describe(lane, accountID)...)
	}
	if locked {
		chain = append(chain, Reason{Code: ReasonManualLock, Detail: "人工锁定：系统不再调整它的份额"})
	}
	r := effectiveRule(st.rules, accountID, lane.GroupID, lane.Model)
	switch {
	case r == nil:
		chain = append(chain, Reason{Code: ReasonDefaultWeight, Detail: "没有人工设定，按默认权重"})
	case r.Auto():
		chain = append(chain, Reason{Code: ReasonAutoWeight, Detail: "系统按真实流量算的自动权重"})
	case r.Weight <= 0 && r.Hard:
		chain = append(chain, Reason{Code: ReasonManualHardPause, Detail: "人工全停：不承接这个分组的请求"})
	case r.Weight <= 0:
		chain = append(chain, Reason{Code: ReasonManualZero, Detail: "人工零权重：只在没有别的账号可用时承接"})
	}
	return chain
}

func sortExplain(rows []ExplainRow) []ExplainRow {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Gate != rows[j].Gate {
			return gateOrder(rows[i].Gate) < gateOrder(rows[j].Gate)
		}
		if rows[i].Pct != rows[j].Pct {
			return rows[i].Pct > rows[j].Pct
		}
		return rows[i].AccountID < rows[j].AccountID
	})
	return rows
}

func gateOrder(g string) int {
	switch g {
	case "open":
		return 0
	case "fallback":
		return 1
	}
	return 2
}

func notServingText(a *CatAccount) string {
	switch {
	case a.Status != "active":
		return "账号已停用"
	case !a.Schedulable:
		return "调度已关闭"
	}
	return "账号不可用"
}
