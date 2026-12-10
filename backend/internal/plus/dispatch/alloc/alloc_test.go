//go:build unit

package alloc

import (
	"math"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func cands(ids ...int64) []Candidate {
	out := make([]Candidate, len(ids))
	for i, id := range ids {
		out[i] = Candidate{AccountID: id, Supports: true}
	}
	return out
}

var lane = Lane{GroupID: 1, Model: "m"}

func plan(t *testing.T, base []BaseRule, system []Layer, cs []Candidate) Plan {
	t.Helper()
	p := &Policy{Base: NewBaseTable(base, nil), System: system}
	return p.Plan(lane, cs, true)
}

func TestNoRulesSplitsEvenly(t *testing.T) {
	p := plan(t, nil, nil, cands(1, 2, 3, 4))
	for _, e := range p.Entries {
		if !near(e.Share, 0.25) {
			t.Fatalf("even split expected: %+v", p.Entries)
		}
	}
}

func TestWeightsAndUnsetAccountsGetOneShare(t *testing.T) {
	// 1 设 3、2 设 0.5，3 没设 → 1：3/4.5、0.5/4.5、1/4.5
	p := plan(t, []BaseRule{{GroupID: 1, AccountID: 1, Weight: 3}, {GroupID: 1, AccountID: 2, Weight: 0.5}}, nil, cands(1, 2, 3))
	if !near(p.Share(1), 3/4.5) || !near(p.Share(2), 0.5/4.5) || !near(p.Share(3), 1/4.5) {
		t.Fatalf("got %+v", p.Entries)
	}
	// 只有一个账号设了：它的权重必须真的起作用（默认值不能跟着它变）
	one := plan(t, []BaseRule{{GroupID: 1, AccountID: 1, Weight: 0.25}}, nil, cands(1, 2))
	if !near(one.Share(1), 0.2) {
		t.Fatalf("a lone rule must take effect: %+v", one.Entries)
	}
}

func TestModelRuleOverridesGroupRule(t *testing.T) {
	rules := []BaseRule{{GroupID: 1, AccountID: 1, Weight: 0}, {GroupID: 1, AccountID: 1, Model: "m", Weight: 1}}
	p := plan(t, rules, nil, cands(1, 2))
	if !near(p.Share(1), 0.5) {
		t.Fatalf("model rule must win: %+v", p.Entries)
	}
	other := (&Policy{Base: NewBaseTable(rules, nil)}).Plan(Lane{GroupID: 1, Model: "x"}, cands(1, 2), false)
	if other.Share(1) != 0 {
		t.Fatalf("group rule applies to other models: %+v", other.Entries)
	}
}

func TestZeroWeightKeptAtTailAndHardPauseDropped(t *testing.T) {
	soft := []BaseRule{{GroupID: 1, AccountID: 1, Weight: 0}}
	p := plan(t, soft, nil, cands(1, 2))
	if p.Mode != Serving || p.Share(1) != 0 || !near(p.Share(2), 1) {
		t.Fatalf("paused account must not receive traffic while others serve: %+v", p.Entries)
	}
	// 零权重的账号不分份额，但留在名单最后：前面的账号都失败、被排除时才轮到它
	a := p.Arrange(func() float64 { return 0.5 })
	if !a.Keep[0] || !a.Keep[1] || a.Rank[1] != 1 || a.Rank[0] <= a.Rank[1] {
		t.Fatalf("zero-weight account must stay in the list, ranked after every serving account: %+v", a)
	}
	// 全停的账号仍然整个去掉
	hardRule := []BaseRule{{GroupID: 1, AccountID: 1, Weight: 0, Hard: true}}
	hp := plan(t, hardRule, nil, cands(1, 2))
	h := hp.Arrange(func() float64 { return 0.5 })
	if h.Keep[0] || !h.Keep[1] {
		t.Fatalf("hard pause must still be dropped from the list: %+v", h)
	}

	alone := plan(t, soft, nil, cands(1))
	if alone.Mode != FallbackOnly || !near(alone.Share(1), 1) {
		t.Fatalf("paused but alone: keep serving as fallback: %+v", alone)
	}
	hard := plan(t, []BaseRule{{GroupID: 1, AccountID: 1, Weight: 0, Hard: true}}, nil, cands(1))
	if hard.Mode != Dead || hard.Arrange(func() float64 { return 0 }).Keep[0] {
		t.Fatalf("hard pause: lane is dead: %+v", hard)
	}
}

func TestUnsupportedNotAllocatedButKept(t *testing.T) {
	cs := []Candidate{{AccountID: 1, Supports: true}, {AccountID: 2, Supports: false}}
	p := plan(t, nil, nil, cs)
	if !near(p.Share(1), 1) || p.Share(2) != 0 {
		t.Fatalf("got %+v", p.Entries)
	}
	a := p.Arrange(func() float64 { return 0.3 })
	if !a.Keep[1] || a.Rank[1] <= a.Rank[0] {
		t.Fatalf("unsupported stays in list, ranked last: %+v", a)
	}
}

// capLayer 给指定账号设上限
type capLayer map[int64]float64

func (capLayer) Name() string { return "test-cap" }
func (c capLayer) Apply(_ Lane, es []Entry, n *Notes) {
	for i := range es {
		if v, ok := c[es[i].AccountID]; ok {
			es[i].Cap = v
			n.Add(i, "cap")
		}
	}
}

func TestCapWaterFilling(t *testing.T) {
	// 新账号 1 上限 5%，其余两个均分剩下的 95%
	p := plan(t, nil, []Layer{capLayer{1: 0.05}}, cands(1, 2, 3))
	if !near(p.Share(1), 0.05) || !near(p.Share(2), 0.475) || !near(p.Share(3), 0.475) {
		t.Fatalf("got %+v", p.Entries)
	}
	// 只剩封顶的账号：放大到 100%，请求不能无处可去
	alone := plan(t, nil, []Layer{capLayer{1: 0.05}}, cands(1))
	if !near(alone.Share(1), 1) {
		t.Fatalf("capped but alone must take everything: %+v", alone.Entries)
	}
	// 级联：1 上限 10%，2 上限 20%，3 权重小也要接走剩下的
	casc := plan(t, []BaseRule{{GroupID: 1, AccountID: 3, Weight: 0.01}}, []Layer{capLayer{1: 0.1, 2: 0.2}}, cands(1, 2, 3))
	if !near(casc.Share(1), 0.1) || !near(casc.Share(2), 0.2) || !near(casc.Share(3), 0.7) {
		t.Fatalf("cascade: %+v", casc.Entries)
	}
}

// greedyLayer 试图越权：抬权重、抬折扣、放开闸门、解锁
type greedyLayer struct{}

func (greedyLayer) Name() string { return "greedy" }
func (greedyLayer) Apply(_ Lane, es []Entry, _ *Notes) {
	for i := range es {
		es[i].Weight, es[i].Factor, es[i].Cap, es[i].Gate, es[i].Locked = 100, 5, 5, Open, false
	}
}

type halfLayer struct{}

func (halfLayer) Name() string { return "half" }
func (halfLayer) Apply(_ Lane, es []Entry, _ *Notes) {
	for i := range es {
		es[i].Factor *= 0.5
		es[i].Gate = Block
	}
}

func TestSystemLayersCannotBeMoreAggressiveThanHuman(t *testing.T) {
	rules := []BaseRule{{GroupID: 1, AccountID: 1, Weight: 0}, {GroupID: 1, AccountID: 2, Weight: 1}}
	p := plan(t, rules, []Layer{greedyLayer{}}, cands(1, 2))
	if p.Share(1) != 0 || !near(p.Share(2), 1) || p.Entries[0].Gate != Fallback || p.Entries[1].Weight != 1 {
		t.Fatalf("system layer escaped the guard: %+v", p.Entries)
	}
}

func TestLockedFreezesQualityNotAvailability(t *testing.T) {
	now := time.Now()
	rules := []BaseRule{{GroupID: 1, AccountID: 1, Weight: 1, LockedUntil: now.Add(time.Hour)}, {GroupID: 1, AccountID: 2, Weight: 1}}
	p := plan(t, rules, []Layer{halfLayer{}}, cands(1, 2))
	// 锁定只冻结质量 / 故障类（Factor、Cap）；闸门（可用性）照样生效
	if p.Entries[0].Factor != 1 || p.Entries[0].Gate != Block {
		t.Fatalf("locked account: 质量冻结、闸门照常: %+v", p.Entries)
	}
	if p.Entries[1].Factor != 0.5 || p.Entries[1].Gate != Block {
		t.Fatalf("unlocked account should take the layer: %+v", p.Entries)
	}
	expired := plan(t, []BaseRule{{GroupID: 1, AccountID: 1, Weight: 1, LockedUntil: now.Add(-time.Minute)}}, []Layer{halfLayer{}}, cands(1))
	if expired.Entries[0].Locked || expired.Mode != Dead {
		t.Fatalf("expired lock must not protect: %+v", expired)
	}
}

func TestTraceRecordsLayers(t *testing.T) {
	p := plan(t, []BaseRule{{GroupID: 1, AccountID: 1, Weight: 2}}, []Layer{capLayer{1: 0.3}}, cands(1, 2))
	tr := p.Entries[0].Trace
	if len(tr) != 2 || tr[0].Layer != "权重" || tr[1].Layer != "test-cap" {
		t.Fatalf("trace: %+v", tr)
	}
	if fast := (&Policy{Base: NewBaseTable(nil, nil)}).Plan(lane, cands(1), false); fast.Entries[0].Trace != nil {
		t.Fatal("hot path must not build traces")
	}
}

func TestArrangeFollowsShares(t *testing.T) {
	p := plan(t, []BaseRule{{GroupID: 1, AccountID: 1, Weight: 7}, {GroupID: 1, AccountID: 2, Weight: 2}, {GroupID: 1, AccountID: 3, Weight: 1}}, nil, cands(1, 2, 3))
	seed := uint64(42)
	rnd := func() float64 { // 简单 LCG，结果可复现
		seed = seed*6364136223846793005 + 1442695040888963407
		return float64(seed>>11) / float64(1<<53)
	}
	first := map[int]int{}
	secondGivenFirst1 := map[int]int{}
	const n = 60000
	for k := 0; k < n; k++ {
		a := p.Arrange(rnd)
		for i, r := range a.Rank {
			if r == 1 {
				first[i]++
			}
		}
		if a.Rank[0] == 1 {
			for i, r := range a.Rank {
				if r == 2 {
					secondGivenFirst1[i]++
				}
			}
		}
	}
	for i, want := range []float64{0.7, 0.2, 0.1} {
		if got := float64(first[i]) / n; math.Abs(got-want) > 0.01 {
			t.Fatalf("first pick of %d: got %.3f want %.3f", i, got, want)
		}
	}
	// 第一名接不了时，下一个在剩下的里面按份额：2:1
	tot := float64(secondGivenFirst1[1] + secondGivenFirst1[2])
	if got := float64(secondGivenFirst1[1]) / tot; math.Abs(got-2.0/3) > 0.02 {
		t.Fatalf("overflow should follow remaining shares: %.3f", got)
	}
}
