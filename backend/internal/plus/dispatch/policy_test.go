//go:build unit

package dispatch

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

type testLayer struct {
	name  string
	fn    func(l alloc.Lane, es []alloc.Entry)
	avoid bool
}

func (f testLayer) Name() string { return f.name }
func (f testLayer) Apply(l alloc.Lane, es []alloc.Entry, n *alloc.Notes) {
	if f.fn != nil {
		f.fn(l, es)
	}
}
func (f testLayer) Avoiding(int64, string) bool { return f.avoid }

// 组合层内部也必须逐层收紧：后一层不能把前一层拦掉的账号放回来
func TestPolicyRegistryClampsBetweenLayers(t *testing.T) {
	block := testLayer{name: "闸门", fn: func(_ alloc.Lane, es []alloc.Entry) { es[0].Gate = alloc.Block }}
	reopen := testLayer{name: "后层", fn: func(_ alloc.Lane, es []alloc.Entry) {
		es[0].Gate = alloc.Open
		es[0].Factor = 1
	}}
	p := NewPolicy(nil, nil, block, reopen)
	plan := (&alloc.Policy{System: []alloc.Layer{p}}).Plan(alloc.Lane{GroupID: 1, Model: "a"},
		[]alloc.Candidate{{AccountID: 10, Supports: true}}, false)
	if plan.Entries[0].Gate != alloc.Block {
		t.Fatalf("后一层不该放宽闸门的拦截：%+v", plan.Entries[0])
	}
}

// Avoiding 只认故障保护：闸门/冷却如果把整条线路都判成暂停，上游会清空候选直接 503
func TestPolicyRegistryAvoidingOnlyGuard(t *testing.T) {
	p := NewPolicy(nil, nil, testLayer{name: "冷却", avoid: true})
	if p.Avoiding(10, "a") {
		t.Fatal("冷却层不应参与 Avoider")
	}
}

func TestPolicyRegistryDescribe(t *testing.T) {
	cold := NewLaneCooldown()
	now := time.Now()
	cold.Put(CooldownEntry{AccountID: 10, Model: "a", Code: ReasonModelUnavailable, Status: 404,
		Until: now.Add(5 * time.Minute), ObservedAt: now})
	p := NewPolicy(nil, cold)
	rs := p.Describe(alloc.Lane{GroupID: 1, Model: "a"}, 10)
	if len(rs) != 1 || rs[0].Code != ReasonModelUnavailable {
		t.Fatalf("应该拿到线路冷却的原因：%+v", rs)
	}
	if rs[0].Until == nil || rs[0].Evidence == nil || rs[0].Evidence.Status != 404 {
		t.Fatalf("原因里应该带到期时间和证据：%+v", rs[0])
	}
	if got := p.Describe(alloc.Lane{GroupID: 1, Model: "b"}, 10); len(got) != 0 {
		t.Fatalf("别的模型不该受影响：%+v", got)
	}
}

func TestDominantReasonRank(t *testing.T) {
	// 人做的事优先：全停 > 锁定 > 余额 > 默认
	rs := []Reason{{Code: ReasonDefaultWeight}, {Code: ReasonBalanceEmpty}, {Code: ReasonManualLock}}
	if d := Dominant(rs); d == nil || d.Code != ReasonManualLock {
		t.Fatalf("锁定应该排在余额和默认权重之前：%+v", d)
	}
	rs = append(rs, Reason{Code: ReasonManualHardPause})
	if d := Dominant(rs); d == nil || d.Code != ReasonManualHardPause {
		t.Fatalf("人工全停优先级最高：%+v", d)
	}
	if d := Dominant(nil); d != nil {
		t.Fatalf("没有原因时应返回 nil：%+v", d)
	}
}
