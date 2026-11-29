package dispatch

import (
	"context"
	"sort"
	"time"
)

// FailureStore 账号近 24 小时最多的失败原因（调度总览的「待处理事项」用）
type FailureStore interface {
	TopFailures(ctx context.Context, since time.Time) (map[int64]TopFailure, error)
}

var _ FailureStore = (*Repository)(nil)

// 调度状态：一个账号（或线路上的一个账号）只算一个，同时满足几个时取最重的
const (
	StatePaused  = "paused"  // 暂停分配：故障保护暂停了它
	StateReduced = "reduced" // 故障降权：故障保护压低了它的份额上限
	StateFailing = "failing" // 调用失败多：近 24 小时几乎没有成功
	StateZero    = "zero"    // 零权重：多数线路的基准权重为 0
	StateFresh   = "fresh"   // 新接入
	StateNormal  = "normal"  // 常规调度
)

var stateRank = map[string]int{StatePaused: 5, StateReduced: 4, StateFailing: 3, StateZero: 2, StateFresh: 1, StateNormal: 0}

const (
	failingMin   = 20 // 近 24 小时失败至少这么多次
	failingRatio = 10 // 并且成功不到失败的 1/10
)

// isFailing 调用失败多：近 24 小时几乎没有成功。总览、分组页、待处理事项共用这一个口径
func isFailing(ok, fail int64) bool { return fail >= failingMin && ok*failingRatio < fail }

// isLowRate 成功率偏低：还有成功，但失败不少于 30 次、占到五分之一以上（没到「调用失败多」）
func isLowRate(ok, fail int64) bool { return ok > 0 && fail >= 30 && fail*5 >= ok+fail }

// ruleCount 一个账号（或它在一个分组里）的基准规则：一共几条、几条权重为 0
type ruleCount struct{ total, zero int }

// mostlyZero 多数规则的权重为 0 才算「零权重」；个别线路为 0 只在那条线路里标
func (c ruleCount) mostlyZero() bool { return c.total > 0 && c.zero*2 >= c.total }

type groupAcc struct{ group, account int64 }

func ruleCounts(rules []Rule) (map[int64]ruleCount, map[groupAcc]ruleCount) {
	byAcc, byGroup := map[int64]ruleCount{}, map[groupAcc]ruleCount{}
	for _, r := range rules {
		k := groupAcc{r.GroupID, r.AccountID}
		a, g := byAcc[r.AccountID], byGroup[k]
		a.total++
		g.total++
		if r.Weight <= 0 {
			a.zero++
			g.zero++
		}
		byAcc[r.AccountID], byGroup[k] = a, g
	}
	return byAcc, byGroup
}

// guardState 分配结果里这一行是不是被故障保护动过：暂停分配 / 故障降权（和调度记录「故障处置」里的「故障降权」同一个口径）
func guardState(r AllocRow) string {
	switch {
	case r.Weight > 0 && r.Gate == "block":
		return StatePaused
	case r.Gate == "open" && r.Cap < 1 && r.Pct < r.BasePct && !isNewcomerRamp(r): // 新接入放量不是故障降权
		return StateReduced
	}
	return ""
}

// accountStates 每个在岗账号现在的调度状态。暂停分配、故障降权来自分配结果，和线上执行用的是同一份
func accountStates(st *state, al *AllocationView, rc map[int64]ruleCount) map[int64]string {
	from := st.tr.NowBucket() - 23*3600
	out := map[int64]string{}
	set := func(id int64, v string) {
		if cur, has := out[id]; !has || stateRank[v] > stateRank[cur] {
			out[id] = v
		}
	}
	for _, lane := range al.Lanes {
		for _, r := range lane.Rows {
			if v := guardState(r); v != "" {
				set(r.AccountID, v)
			}
		}
	}
	for _, a := range st.serving("") {
		d := st.tr.Sum(TFilter{Account: a.ID, From: from})
		switch {
		case isFailing(d.Requests, d.Failed()):
			set(a.ID, StateFailing)
		case rc[a.ID].mostlyZero():
			set(a.ID, StateZero)
		case a.IsNew(newAccountDays, st.now):
			set(a.ID, StateFresh)
		default:
			set(a.ID, StateNormal)
		}
	}
	return out
}

// guardedByGroup 每个分组里被故障保护暂停或压低的账号
func guardedByGroup(al *AllocationView) map[int64]map[int64]bool {
	out := map[int64]map[int64]bool{}
	for _, lane := range al.Lanes {
		for _, r := range lane.Rows {
			if guardState(r) == "" {
				continue
			}
			if out[lane.GroupID] == nil {
				out[lane.GroupID] = map[int64]bool{}
			}
			out[lane.GroupID][r.AccountID] = true
		}
	}
	return out
}

// OverviewPlatform 一个平台：近 24 小时成败，和各调度状态的账号数
type OverviewPlatform struct {
	Platform string         `json:"platform"`
	Accounts int            `json:"accounts"`
	OK       int64          `json:"ok"`
	Fail     int64          `json:"fail"`
	States   map[string]int `json:"states"`
}

// OverviewGroup 一个分组（只列近 24 小时有流量的）
type OverviewGroup struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	Serving      int    `json:"serving"` // 在岗账号数
	OK           int64  `json:"ok"`
	Fail         int64  `json:"fail"`
	ZeroAccounts int    `json:"zero_accounts"` // 在这个分组里多数线路权重为 0 的账号数
	Guarded      int    `json:"guarded"`       // 在这个分组里被故障保护暂停或压低的账号数
}

// Overview 调度总览：平台 → 分组，加上待处理事项
type Overview struct {
	Apply     bool               `json:"apply"`
	AsOf      time.Time          `json:"as_of"`
	Platforms []OverviewPlatform `json:"platforms"`
	Groups    []OverviewGroup    `json:"groups"`
	Todo      []TodoItem         `json:"todo"`
	Snoozed   int                `json:"snoozed"` // 标了「已知」、暂时不列出的账号数
}

// Overview 近 24 小时的总览
func (s *Service) Overview(ctx context.Context) (*Overview, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	al := s.allocationOf(st)
	byAcc, byGroup := ruleCounts(st.rules)
	states := accountStates(st, al, byAcc)
	from := st.tr.NowBucket() - 23*3600
	out := &Overview{Apply: st.cfg.Apply, AsOf: st.now, Platforms: []OverviewPlatform{}, Groups: []OverviewGroup{}}
	out.Todo, out.Snoozed = s.todo(ctx, st, byAcc, states)

	plats := map[string]*OverviewPlatform{}
	ids := map[string]map[int64]bool{}
	for _, a := range st.serving("") {
		p := plats[a.Platform]
		if p == nil {
			p = &OverviewPlatform{Platform: a.Platform, States: map[string]int{}}
			plats[a.Platform] = p
			ids[a.Platform] = map[int64]bool{}
		}
		p.Accounts++
		p.States[states[a.ID]]++
		ids[a.Platform][a.ID] = true
	}
	for k, p := range plats {
		d := st.tr.Sum(TFilter{Accounts: ids[k], From: from})
		p.OK, p.Fail = d.Requests, d.Failed()
		out.Platforms = append(out.Platforms, *p)
	}
	sort.Slice(out.Platforms, func(i, j int) bool {
		return out.Platforms[i].OK+out.Platforms[i].Fail > out.Platforms[j].OK+out.Platforms[j].Fail
	})

	guarded := guardedByGroup(al)
	for _, gid := range st.cat.GroupIDs {
		g := st.cat.Groups[gid]
		var good, bad int64
		st.tr.Each(TFilter{Group: gid, From: from}, func(r *TRow) {
			if a := st.cat.Accounts[r.Account]; a != nil && a.Serving() {
				good += r.Requests
				bad += r.Failed()
			}
		})
		if good+bad == 0 {
			continue
		}
		row := OverviewGroup{ID: gid, Name: g.Name, Platform: g.Platform, OK: good, Fail: bad, Guarded: len(guarded[gid])}
		for _, id := range g.Accounts {
			if a := st.cat.Accounts[id]; a != nil && a.Serving() {
				row.Serving++
				if byGroup[groupAcc{gid, id}].mostlyZero() {
					row.ZeroAccounts++
				}
			}
		}
		out.Groups = append(out.Groups, row)
	}
	sort.SliceStable(out.Groups, func(i, j int) bool {
		x, y := out.Groups[i], out.Groups[j]
		if x.Platform != y.Platform {
			return x.Platform < y.Platform
		}
		return x.OK+x.Fail > y.OK+y.Fail
	})
	return out, nil
}
