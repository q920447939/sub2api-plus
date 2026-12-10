//go:build unit

package runtime

import (
	"math"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func newGuard(t *testing.T) (*Guard, *time.Time, *[]Event) {
	t.Helper()
	g := New()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return now }
	var evs []Event
	g.OnEvent = func(e Event) { evs = append(evs, e) }
	return g, &now, &evs
}

// record 给账号 acc 的模型 m 先记 ok 次成功，再记 bad 次失败
func record(g *Guard, acc int64, ok, bad int) {
	for i := 0; i < ok; i++ {
		g.Record(acc, "m", false, "")
	}
	for i := 0; i < bad; i++ {
		g.Record(acc, "m", true, "上游 503")
	}
}

var lane = alloc.Lane{GroupID: 1, Model: "M"} // 大小写不敏感

func candsOf(ids ...int64) []alloc.Candidate {
	cs := make([]alloc.Candidate, len(ids))
	for i, id := range ids {
		cs[i] = alloc.Candidate{AccountID: id, Supports: true}
	}
	return cs
}

// planOf 没有人工设置：每个账号权重都是 1
func planOf(g *Guard, ids ...int64) alloc.Plan {
	return (&alloc.Policy{System: []alloc.Layer{g}}).Plan(lane, candsOf(ids...), true)
}

// planWith 带人工基准
func planWith(g *Guard, rules []alloc.BaseRule, ids ...int64) alloc.Plan {
	return (&alloc.Policy{Base: alloc.NewBaseTable(rules, nil), System: []alloc.Layer{g}}).Plan(lane, candsOf(ids...), true)
}

func entry(p alloc.Plan, id int64) alloc.Entry {
	for _, e := range p.Entries {
		if e.AccountID == id {
			return e
		}
	}
	return alloc.Entry{}
}

func statusOf(g *Guard, id int64) Status {
	for _, s := range g.Snapshot() {
		if s.AccountID == id {
			return s
		}
	}
	return Status{}
}

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		u    Upstream
		want bool
	}{
		{Upstream{Status: 503}, true},
		{Upstream{Status: 0, Kind: "request_error"}, true},
		{Upstream{Status: 504, Kind: "first_output_timeout"}, true},
		{Upstream{Status: 200, Kind: "stream_error"}, true},
		{Upstream{Status: 200, Kind: "stream_failed"}, true}, // 线上记的类型名是 stream_failed
		{Upstream{Status: 429}, true},
		{Upstream{Status: 400}, false},
		{Upstream{Status: 404}, false},
		{Upstream{Status: 503, Scope: "request"}, false},
		{Upstream{Status: 500, Scope: "provider"}, false},
		{Upstream{Status: 400, Kind: "signature_error"}, false},
	} {
		if _, got := Classify(c.u); got != c.want {
			t.Errorf("%+v: got %v", c.u, got)
		}
	}
	if r, _ := Classify(Upstream{Status: 504, Kind: "first_output_timeout"}); r != CauseStuck {
		t.Errorf("首字超时的原因应是 %q，得到 %q", CauseStuck, r)
	}
}

func TestAvoidTakesAccountByModel(t *testing.T) {
	g, _, _ := newGuard(t)
	record(g, 1, 0, 10)
	other := (&alloc.Policy{System: []alloc.Layer{g}}).Plan(alloc.Lane{GroupID: 1, Model: "other"}, candsOf(1, 2), false)
	if e := other.Entries[0]; e.Gate != alloc.Open || !near(e.Cap, 1) {
		t.Fatalf("another model must not be affected: %+v", other.Entries)
	}
}

func TestLockedAccountUntouched(t *testing.T) {
	g, _, _ := newGuard(t)
	record(g, 1, 0, 10)
	rules := []alloc.BaseRule{{GroupID: 1, AccountID: 1, Weight: 1, LockedUntil: time.Now().Add(time.Hour)}}
	p := planWith(g, rules, 1, 2, 3)
	if e := entry(p, 1); e.Gate != alloc.Open || !near(e.Cap, 1) {
		t.Fatalf("locked account must be untouched: %+v", e)
	}
}

func TestDisabledDoesNothing(t *testing.T) {
	g, _, evs := newGuard(t)
	c := DefaultConfig()
	c.Enabled = false
	g.SetConfig(c)
	record(g, 1, 0, 10)
	if e := entry(planOf(g, 1, 2, 3), 1); e.Gate != alloc.Open || !near(e.Cap, 1) || len(*evs) != 0 {
		t.Fatalf("disabled: %+v %+v", e, *evs)
	}
}

func TestAttemptSettlement(t *testing.T) {
	g, _, _ := newGuard(t)
	// 失败：期间记了一条 503
	a := g.Begin("r1", 1, "m")
	g.Fail("r1", 1, Upstream{Status: 503})
	a.End(false)
	a.End(false) // 重复调用只算一次
	// 请求本身的问题：不算失败 → 成功
	b := g.Begin("r2", 1, "m")
	g.Fail("r2", 1, Upstream{Status: 400})
	b.End(false)
	// 客户端取消：不计
	g.Begin("r3", 1, "m").End(true)
	// 结算之后才来的失败：对不上，不计
	g.Fail("r1", 1, Upstream{Status: 502})
	// 别的账号上的失败：不算到这个账号头上
	c := g.Begin("r4", 1, "m")
	g.Fail("r4", 2, Upstream{Status: 503})
	c.End(false)

	st := g.Snapshot()
	if len(st) != 1 || st[0].Attempts != 3 || st[0].Failures != 1 || st[0].LastCause != "上游 503" {
		t.Fatalf("got %+v", st)
	}
}

// OnRecord 在每次结算后回调（成功 / 失败都回调，带原因），闸门用它看余额不足 / Key 失效
func TestOnRecordCallback(t *testing.T) {
	g, _, _ := newGuard(t)
	var got []struct {
		acc    int64
		failed bool
		cause  string
	}
	g.OnRecord = func(accountID int64, model string, failed bool, cause string) {
		got = append(got, struct {
			acc    int64
			failed bool
			cause  string
		}{accountID, failed, cause})
	}
	a := g.Begin("r1", 10, "m")
	g.Fail("r1", 10, Upstream{Status: 402, Message: "insufficient balance"})
	a.End(false)
	b := g.Begin("r2", 10, "m")
	b.End(false)
	if len(got) != 2 || !got[0].failed || got[0].acc != 10 || got[0].cause != CauseNoBalance || got[1].failed {
		t.Fatalf("回调不正确：%+v", got)
	}
}
