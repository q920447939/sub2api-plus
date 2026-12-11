package dispatch

import (
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// 权重的业务模型：
//   流量在「分组里的一个模型」（一条线路）上分，候选 = 这个分组里调度开着、支持这个模型的账号。
//   人设的是基准权重：规则 = { 账号, 分组, 模型（空 = 这个分组里它的全部模型）, weight, hard }，同一个分组里模型上的规则优先。
//   没有规则 = 默认权重 1（一份普通份额，不随别人的设置变；见 alloc.DefaultWeight）；weight = 0 零权重（不分份额，排在名单最后）；hard = 全停。
//
// 线路上每个账号的份额由 alloc.Policy 算（人工基准 + 系统层），和执行层是同一个函数，所以「预计」就是线上会发生的分配，
// 不再从近 24 小时的实际占比去推。粘性会话不受新比例影响，所以实际占比会慢于预计。
//
// 分组视图：账号在一个分组里承接多少 = 各条线路上的份额按线路近 24 小时的请求数加权。

// Lanes 预计用的只读数据（一次请求内复用）
type Lanes struct {
	cat    *Catalog
	tr     *TrafficSet
	base   []Rule              // 现在线上的规则
	system []alloc.Layer       // 人工基准以外的各层（生命周期、故障保护……）
	locks  map[int64]time.Time // 账号级人工锁定（账号 → 锁到什么时候）

	models map[int64][]laneModel
	splits map[laneKey]laneSplit // 只缓存线上规则下的结果
}

type laneModel struct {
	Model string
	N     int64
}

type laneKey struct {
	Group int64
	Model string
}

// NewLanes base = 现在线上生效的规则；system = 叠在人工基准之上的系统层（和执行层一致）
func NewLanes(cat *Catalog, tr *TrafficSet, base []Rule, system ...alloc.Layer) *Lanes {
	return &Lanes{cat: cat, tr: tr, base: base, system: system, models: map[int64][]laneModel{}, splits: map[laneKey]laneSplit{}}
}

// WithLocks 带上账号级人工锁定（账号 → 锁到什么时候），和执行层一致：锁定的账号系统层不起作用
func (l *Lanes) WithLocks(locks map[int64]time.Time) *Lanes {
	l.locks = locks
	return l
}

// Serving 分组里调度开着的账号（按 id）
func (l *Lanes) Serving(groupID int64) []*CatAccount {
	g := l.cat.Groups[groupID]
	if g == nil {
		return nil
	}
	var out []*CatAccount
	for _, id := range g.Accounts {
		if a := l.cat.Accounts[id]; a != nil && a.Serving() {
			out = append(out, a)
		}
	}
	return out
}

func (l *Lanes) candidates(groupID int64, model string) []*CatAccount {
	var out []*CatAccount
	for _, a := range l.Serving(groupID) {
		if a.Supports(model) {
			out = append(out, a)
		}
	}
	return out
}

// GroupModels 分组近 24 小时有流量的模型（按请求数从多到少）
func (l *Lanes) GroupModels(groupID int64) []laneModel {
	if ms, ok := l.models[groupID]; ok {
		return ms
	}
	per := map[string]int64{}
	l.tr.Each(TFilter{Group: groupID, From: l.tr.NowBucket() - 23*3600}, func(r *TRow) {
		if a := l.cat.Accounts[r.Account]; a != nil && a.Serving() {
			per[r.Model] += r.Total()
		}
	})
	ms := make([]laneModel, 0, len(per))
	for m, n := range per {
		if n > 0 {
			ms = append(ms, laneModel{m, n})
		}
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].N > ms[j].N || (ms[i].N == ms[j].N && ms[i].Model < ms[j].Model) })
	l.models[groupID] = ms
	return ms
}

// RuleChange 改一条规则；Weight = nil 表示去掉（恢复正常）
type RuleChange struct {
	AccountID int64
	GroupID   int64
	Model     string
	Weight    *float64
	Hard      bool
}

func setRules(rules []Rule, set []RuleChange) []Rule {
	hit := func(r Rule) bool {
		for _, c := range set {
			if c.AccountID == r.AccountID && c.GroupID == r.GroupID && c.Model == r.Model {
				return true
			}
		}
		return false
	}
	out := make([]Rule, 0, len(rules)+len(set))
	for _, r := range rules {
		if !hit(r) {
			out = append(out, r)
		}
	}
	for _, c := range set {
		if c.Weight != nil {
			out = append(out, Rule{AccountID: c.AccountID, GroupID: c.GroupID, Model: c.Model, Weight: *c.Weight, Hard: c.Hard, Source: SourceManual})
		}
	}
	return out
}

// baseRules 规则 → 分配策略的人工基准（初始基线标成 Seed：人工设定不管按模型还是全部模型，都优先于它）
func baseRules(rules []Rule) []alloc.BaseRule {
	out := make([]alloc.BaseRule, 0, len(rules))
	for _, r := range rules {
		b := alloc.BaseRule{GroupID: r.GroupID, AccountID: r.AccountID, Model: r.Model, Weight: r.Weight, Hard: r.Hard, Seed: r.Auto()}
		if r.LockedUntil != nil {
			b.LockedUntil = *r.LockedUntil
		}
		out = append(out, b)
	}
	return out
}

// LaneRow 一个账号在线路上的预计占比
type LaneRow struct {
	ID  int64   `json:"account_id"`
	Pct float64 `json:"pct"`
}

type laneSplit struct {
	rows []LaneRow
	kept bool // 只剩被暂停的，没勾一起停掉的保留
	dead bool // 这条线路没有账号可用
}

func (l *Lanes) isBase(rules []Rule) bool {
	return len(rules) == len(l.base) && (len(rules) == 0 || &rules[0] == &l.base[0])
}

// split 一条线路在给定规则下各账号预计占多少
func (l *Lanes) split(groupID int64, model string, rules []Rule) laneSplit {
	k := laneKey{groupID, model}
	cacheable := l.isBase(rules)
	if cacheable {
		if s, ok := l.splits[k]; ok {
			return s
		}
	}
	cand := l.candidates(groupID, model)
	cs := make([]alloc.Candidate, len(cand))
	for i, a := range cand {
		cs[i] = alloc.Candidate{AccountID: a.ID, Supports: true}
	}
	policy := &alloc.Policy{Base: alloc.NewBaseTable(baseRules(rules), nil).WithLocks(l.locks), System: l.system}
	plan := policy.Plan(alloc.Lane{GroupID: groupID, Model: model}, cs, false)
	out := laneSplit{rows: make([]LaneRow, 0, len(plan.Entries)), kept: plan.Mode == alloc.FallbackOnly, dead: plan.Mode == alloc.Dead}
	for _, e := range plan.Entries {
		out.rows = append(out.rows, LaneRow{e.AccountID, e.Share * 100})
	}
	if cacheable {
		l.splits[k] = out
	}
	return out
}

// GroupView 账号在一个分组里的情况（占比按这个分组的全部流量算，同组各账号加起来是 100%）
type GroupView struct {
	GroupID int64     `json:"group_id"`
	Total   int64     `json:"total"`  // 它能接的线路近 24 小时的请求数
	Pct     float64   `json:"pct"`    // 它承接多少
	Locked  float64   `json:"locked"` // 其中只有它能接的（挪不走）
	Reach   float64   `json:"reach"`  // 它最多能接多少（有的模型它不提供）
	Alone   []string  `json:"alone"`  // 只有它在跑的模型
	Dead    []string  `json:"dead"`   // 这样设以后没有账号可用的模型
	Kept    []string  `json:"kept"`   // 暂停了但只有它能跑、照常保留的模型
	Rows    []LaneRow `json:"rows"`   // 同组各账号
}

// GroupView model 为空 = 这个分组里的全部模型
func (l *Lanes) GroupView(accountID int64, model string, groupID int64, rules []Rule) GroupView {
	per := map[int64]float64{}
	for _, a := range l.Serving(groupID) {
		per[a.ID] = 0
	}
	v := GroupView{GroupID: groupID, Alone: []string{}, Dead: []string{}, Kept: []string{}}
	var sum, locked, reach float64
	for _, m := range l.GroupModels(groupID) {
		if model != "" && m.Model != model {
			continue
		}
		sp := l.split(groupID, m.Model, rules)
		n := float64(m.N)
		for _, r := range sp.rows {
			if r.ID == accountID {
				reach += n
				v.Total += m.N
				if len(sp.rows) == 1 {
					locked += n
					v.Alone = append(v.Alone, m.Model)
				}
				if sp.dead {
					v.Dead = append(v.Dead, m.Model)
				}
				if sp.kept {
					v.Kept = append(v.Kept, m.Model)
				}
			}
			per[r.ID] += r.Pct * n / 100
		}
		sum += n
	}
	p := func(x float64) float64 {
		if sum <= 0 {
			return 0
		}
		return x * 100 / sum
	}
	v.Pct, v.Locked, v.Reach = p(per[accountID]), p(locked), p(reach)
	ids := make([]int64, 0, len(per))
	for id := range per {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		v.Rows = append(v.Rows, LaneRow{id, p(per[id])})
	}
	return v
}

// solveWeight 在一个分组里把账号（的某个模型）设成承接 target%：只改它自己的权重，同组别的账号的设置不动。
// 它的份额随权重单调增加（没设的账号固定是一份普通权重，不会反向），所以二分就能解。
// target 会被夹在 [只有它能接的部分, 它最多能接的部分] 之间。
func (l *Lanes) solveWeight(rules []Rule, accountID int64, model string, groupID int64, target float64) []Rule {
	hard := false
	if r := exactRule(rules, accountID, groupID, model); r != nil {
		hard = r.Hard
	}
	at := func(w float64) ([]Rule, float64) {
		next := setRules(rules, []RuleChange{{AccountID: accountID, GroupID: groupID, Model: model, Weight: &w, Hard: hard}})
		return next, l.GroupView(accountID, model, groupID, next).Pct
	}
	hi := 1.0
	for _, r := range rules {
		if r.GroupID == groupID && r.Weight > hi {
			hi = r.Weight
		}
	}
	for i := 0; i < 40; i++ {
		if _, p := at(hi); p >= target-0.05 {
			break
		}
		hi *= 2
	}
	lo := hi * 1e-6
	for i := 0; i < 50 && hi-lo > hi*1e-6; i++ {
		mid := math.Sqrt(lo * hi) // 权重跨几个数量级，按对数二分
		if _, p := at(mid); p < target {
			lo = mid
		} else {
			hi = mid
		}
	}
	next, _ := at(roundSig(hi, 4))
	return next
}

// roundSig 保留 n 位有效数字（存库的权重好看一点，不影响结果）
func roundSig(v float64, n int) float64 {
	if v <= 0 {
		return 0
	}
	p := math.Pow(10, float64(n)-math.Ceil(math.Log10(v)))
	return math.Round(v*p) / p
}

// fmtWeight 权重的展示：最多两位小数，去掉末尾的 0
func fmtWeight(w float64) string {
	return strconv.FormatFloat(math.Round(w*100)/100, 'f', -1, 64)
}
