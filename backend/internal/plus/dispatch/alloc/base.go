package alloc

import (
	"fmt"
	"time"
)

// BaseRule 人设的基准：账号在某个分组（某个模型）上的权重
type BaseRule struct {
	GroupID     int64
	AccountID   int64
	Model       string    // 空 = 这个分组里它的全部模型；同一个分组里模型上的设置优先
	Weight      float64   // 0 = 零权重（不分份额，排在名单最后）
	Hard        bool      // 权重 0 时全停：连零权重也不接（只剩它时请求会失败）
	LockedUntil time.Time // 锁定到什么时候：期间质量 / 故障类的系统层不起作用，余额 / Key 照样生效；零值 = 没锁
	// Seed 切换时系统按近 7 天占比生成的初始基线，不是人设的。同一条线路上人工设定优先于它，不管哪个更细：
	// 人在分组上设了「全部模型」，按模型写的初始基线就不再起作用
	Seed bool
}

// Paused 是否暂停
func (r BaseRule) Paused() bool { return r.Weight <= 0 }

type laneRules map[int64]BaseRule    // account → rule
type groupRules map[string]laneRules // model（"" = 全部模型）→ …

// BaseTable 基准层：不可变，整张换
type BaseTable struct {
	groups map[int64]groupRules // 人工设定
	seeds  map[int64]groupRules // 初始基线（BaseRule.Seed）
	locks  map[int64]time.Time  // 账号级人工锁定：账号 → 锁到什么时候（对它所有线路都生效）
	now    func() time.Time
}

// NewBaseTable 建表。now 为 nil 时用 time.Now（判断锁定是否到期）。
func NewBaseTable(rules []BaseRule, now func() time.Time) *BaseTable {
	if now == nil {
		now = time.Now
	}
	t := &BaseTable{groups: map[int64]groupRules{}, seeds: map[int64]groupRules{}, now: now}
	for _, r := range rules {
		if r.GroupID <= 0 || r.AccountID <= 0 || r.Weight < 0 {
			continue
		}
		dst := t.groups
		if r.Seed {
			dst = t.seeds
		}
		g := dst[r.GroupID]
		if g == nil {
			g = groupRules{}
			dst[r.GroupID] = g
		}
		l := g[r.Model]
		if l == nil {
			l = laneRules{}
			g[r.Model] = l
		}
		l[r.AccountID] = r
	}
	return t
}

// Name 层名
func (t *BaseTable) Name() string { return "权重" }

// Rule 账号在这条线路上生效的设置。先看人工设定、再看初始基线（人工设定不管按模型还是全部模型，都优先于初始基线）；
// 同一类里按模型的设置优先于「全部模型」。model 为空时只看「全部模型」。
func (t *BaseTable) Rule(l Lane, accountID int64) (BaseRule, bool) {
	if t == nil {
		return BaseRule{}, false
	}
	if r, ok := find(t.groups[l.GroupID], l.Model, accountID); ok {
		return r, true
	}
	return find(t.seeds[l.GroupID], l.Model, accountID)
}

// find 一类设置里账号在这条线路上的：模型上的优先于「全部模型」
func find(g groupRules, model string, accountID int64) (BaseRule, bool) {
	if g == nil {
		return BaseRule{}, false
	}
	if model != "" {
		if r, ok := g[model][accountID]; ok {
			return r, true
		}
	}
	r, ok := g[""][accountID]
	return r, ok
}

// HasGroup 这个分组有没有任何设置（人工设定或初始基线）
func (t *BaseTable) HasGroup(groupID int64) bool {
	return t != nil && (len(t.groups[groupID]) > 0 || len(t.seeds[groupID]) > 0)
}

// WithLocks 带上账号级人工锁定（账号 → 锁到什么时候）的新表，原表不变。锁定期间系统层对这个账号的所有线路都不起作用。
func (t *BaseTable) WithLocks(locks map[int64]time.Time) *BaseTable {
	if t == nil {
		return nil
	}
	c := *t
	c.locks = locks
	return &c
}

// AccountLocked 账号现在是不是被人工锁定
func (t *BaseTable) AccountLocked(accountID int64) bool {
	if t == nil {
		return false
	}
	u, has := t.locks[accountID]
	return has && t.now().Before(u)
}

// Apply 设 Weight / Gate / Locked。
//
// 权重以 1 为「一份普通的份额」：没设的账号就是 1，人设 2 就是普通账号的两倍。默认值是常数而不是同线路的平均值——
// 取平均值时，线路上只有一个账号设了权重，没设的账号就跟着它变，怎么设都是均分；常数让一个账号的权重不牵动别人。
// 新加进分组的账号拿到一份普通的份额（切换时写的初始权重按「实际占比 × 分组账号数」换算，平均正好是 1）。
func (t *BaseTable) Apply(l Lane, es []Entry, n *Notes) {
	now := t.now()
	for i := range es {
		e := &es[i]
		r, ok := t.Rule(l, e.AccountID)
		if !ok {
			e.Weight = DefaultWeight
			n.Add(i, "还没有自动权重，按普通份额（权重 1）")
			if u, has := t.locks[e.AccountID]; has && now.Before(u) {
				e.Locked = true
				n.Add(i, "已锁定到 "+u.Local().Format("01-02 15:04")+"，系统不调整")
			}
			continue
		}
		e.Weight = r.Weight
		lockedTo := r.LockedUntil
		if u, has := t.locks[e.AccountID]; has && u.After(lockedTo) {
			lockedTo = u
		}
		e.Locked = !lockedTo.IsZero() && now.Before(lockedTo)
		switch {
		case r.Paused() && r.Hard:
			e.Gate = Block
			n.Add(i, "全停（一起停掉）")
		case r.Paused():
			e.Gate = Fallback
			n.Add(i, "零权重：不分份额，排在名单最后")
		case r.Seed:
			n.Add(i, fmt.Sprintf("自动权重 %s（按真实流量的等待时间、失败和成本算，平均是 1）", trimFloat(r.Weight)))
		default:
			n.Add(i, fmt.Sprintf("人工设定权重 %s", trimFloat(r.Weight)))
		}
		if e.Locked {
			n.Add(i, "已锁定到 "+lockedTo.Local().Format("01-02 15:04")+"，系统不调整")
		}
	}
}

// DefaultWeight 没设权重的账号：一份普通的份额
const DefaultWeight = 1.0

func trimFloat(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	for len(s) > 1 && s[len(s)-1] == '0' {
		s = s[:len(s)-1]
	}
	if s[len(s)-1] == '.' {
		s = s[:len(s)-1]
	}
	return s
}

var _ Layer = (*BaseTable)(nil)
