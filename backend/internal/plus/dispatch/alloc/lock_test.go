//go:build unit

package alloc

import (
	"testing"
	"time"
)

// squeeze 测试用的系统层：份额上限压到 10%，折扣打五折
type squeeze struct{}

func (squeeze) Name() string { return "测试系统层" }

func (squeeze) Apply(_ Lane, es []Entry, _ *Notes) {
	for i := range es {
		es[i].Cap, es[i].Factor = 0.1, 0.5
	}
}

func lockCands(ids ...int64) []Candidate {
	out := make([]Candidate, len(ids))
	for i, id := range ids {
		out[i] = Candidate{AccountID: id, Supports: true}
	}
	return out
}

func lockEntry(p Plan, id int64) Entry {
	for _, e := range p.Entries {
		if e.AccountID == id {
			return e
		}
	}
	return Entry{}
}

var lockNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func lockPlan(rules []BaseRule, locks map[int64]time.Time) Plan {
	base := NewBaseTable(rules, func() time.Time { return lockNow }).WithLocks(locks)
	return (&Policy{Base: base, System: []Layer{squeeze{}}}).Plan(Lane{GroupID: 1, Model: "m"}, lockCands(1, 2, 3), true)
}

func TestAccountLockShieldsAccountWithoutRule(t *testing.T) {
	p := lockPlan(nil, map[int64]time.Time{1: lockNow.Add(time.Hour)})
	if e := lockEntry(p, 1); !e.Locked || e.Cap != 1 || e.Factor != 1 {
		t.Fatalf("锁定的账号系统层碰不到：%+v", e)
	}
	if e := lockEntry(p, 2); e.Locked || e.Cap != 0.1 || e.Factor != 0.5 {
		t.Fatalf("没锁的账号照常被系统层压：%+v", e)
	}
}

func TestAccountLockShieldsAccountWithRule(t *testing.T) {
	rules := []BaseRule{{GroupID: 1, AccountID: 1, Weight: 3}}
	p := lockPlan(rules, map[int64]time.Time{1: lockNow.Add(time.Hour)})
	if e := lockEntry(p, 1); !e.Locked || e.Weight != 3 || e.Cap != 1 || e.Factor != 1 {
		t.Fatalf("有人工设置的账号也要被锁住，权重不变：%+v", e)
	}
}

func TestAccountLockExpires(t *testing.T) {
	p := lockPlan(nil, map[int64]time.Time{1: lockNow.Add(-time.Minute)})
	if e := lockEntry(p, 1); e.Locked || e.Cap != 0.1 {
		t.Fatalf("锁定到期后系统层恢复起作用：%+v", e)
	}
}

func TestAccountLockedQuery(t *testing.T) {
	base := NewBaseTable(nil, func() time.Time { return lockNow }).WithLocks(map[int64]time.Time{1: lockNow.Add(time.Hour), 2: lockNow.Add(-time.Hour)})
	if !base.AccountLocked(1) || base.AccountLocked(2) || base.AccountLocked(3) {
		t.Fatal("只有没到期的锁才算")
	}
	var none *BaseTable
	if none.AccountLocked(1) || none.WithLocks(map[int64]time.Time{1: lockNow}) != nil {
		t.Fatal("nil 表不该 panic，也不该有锁")
	}
}
