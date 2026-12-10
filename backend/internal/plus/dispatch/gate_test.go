//go:build unit

package dispatch

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

func TestGateConfigNormalize(t *testing.T) {
	var c GateConfig // 旧配置：整个字段都没有
	c.Normalize()
	if !c.Enabled || c.Mode != GateModeFallback || c.StaleSeconds != 21600 || c.AckHours != 6 || c.HotPathFailures != 2 || c.KeyAuthFailures != 2 {
		t.Fatalf("零值应当补成默认配置：%+v", c)
	}
	c = GateConfig{Enabled: true, Mode: "啥", StaleSeconds: 1, AckHours: 999, HotPathFailures: 0, HotPathWindowSeconds: 5, KeyAuthFailures: 99}
	c.Normalize()
	if c.Mode != GateModeFallback || c.StaleSeconds != 21600 || c.AckHours != 168 || c.HotPathFailures != 2 || c.HotPathWindowSeconds != 300 || c.KeyAuthFailures != 20 {
		t.Fatalf("越界值应当被钳制：%+v", c)
	}
	if !(GateConfig{Enabled: true, Mode: GateModeBlock}).Equal(GateConfig{Enabled: true, Mode: GateModeBlock}) {
		t.Fatal("同样的配置应当相等")
	}
}

func TestGateBlockedTruthTable(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	cfg := DefaultGateConfig()
	ack := now.Add(time.Hour)
	oldAck := now.Add(-time.Hour)

	cases := []struct {
		name string
		st   *GateState
		cfg  GateConfig
		want bool
	}{
		{"没有证据", nil, cfg, false},
		{"最近读到用完", &GateState{State: GateStateEmpty, ObservedAt: now.Add(-time.Minute)}, cfg, true},
		{"证据过期", &GateState{State: GateStateEmpty, ObservedAt: now.Add(-7 * time.Hour)}, cfg, false},
		{"之后读到正常", &GateState{State: GateStateOK, ObservedAt: now.Add(-time.Minute)}, cfg, false},
		{"人工确认有效期内", &GateState{State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), AckUntil: &ack}, cfg, false},
		{"人工确认已过期", &GateState{State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), AckUntil: &oldAck}, cfg, true},
		{"闸门关了", &GateState{State: GateStateEmpty, ObservedAt: now}, GateConfig{Enabled: false}, false},
	}
	for _, c := range cases {
		if got := c.st.Blocked(now, c.cfg); got != c.want {
			t.Fatalf("%s：想要 %v，得到 %v", c.name, c.want, got)
		}
	}
}

// 新的耗尽证据会推翻更早的人工确认（确认不能永久掩盖新问题）
func TestGateNewEmptyBeatsAck(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	g := NewAccountGate()
	g.now = func() time.Time { return now }
	until := now.Add(6 * time.Hour)
	acked := now.Add(-time.Minute)
	g.put(GateState{AccountID: 10, Kind: GateKindBalance, State: GateStateEmpty, ObservedAt: now, AckedAt: &acked, AckUntil: &until})
	g.setEmpty(10, GateKindBalance, nil, now.Add(time.Minute), GateSourceHot, 402)
	st, _ := g.State(10)
	if st.AckUntil != nil || st.AckedAt != nil {
		t.Fatalf("更新的耗尽证据应当删掉人工确认：%+v", st)
	}
	if !st.Blocked(now.Add(time.Minute), g.Config()) {
		t.Fatal("新的耗尽证据应当重新拦它")
	}
}

// 热路径：窗口内被上游以余额不足拒绝够次数 → 排到最后；之后有真实成功 → 恢复
func TestGateHotPathEvidence(t *testing.T) {
	g := NewAccountGate()
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	now := base
	g.now = func() time.Time { return now }

	g.Observe(10, true, "余额不足")
	if _, ok := g.State(10); ok {
		t.Fatal("一次失败还不够（默认两次）")
	}
	now = now.Add(10 * time.Second)
	g.Observe(10, true, "余额不足")
	st, ok := g.State(10)
	if !ok || st.State != GateStateEmpty || st.Kind != GateKindBalance || st.Source != GateSourceHot {
		t.Fatalf("两次失败应当记成余额用完：%+v", st)
	}
	if !st.Blocked(now, g.Config()) {
		t.Fatal("应当被拦")
	}

	g.Observe(10, false, "")
	st, _ = g.State(10)
	if st.State != GateStateOK || st.Blocked(now, g.Config()) {
		t.Fatalf("一次真实成功应当恢复：%+v", st)
	}
}

// Key 失效用单独的阈值
func TestGateKeyEvidence(t *testing.T) {
	g := NewAccountGate()
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	now := base
	g.now = func() time.Time { return now }
	g.Observe(10, true, "鉴权失败")
	now = now.Add(time.Minute)
	g.Observe(10, true, "鉴权失败")
	st, _ := g.State(10)
	if st.Kind != GateKindKey || st.Code() != ReasonKeyInvalid {
		t.Fatalf("应当记成 Key 失效：%+v", st)
	}
}

func TestGateApplyFallbackAndBlock(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	g := NewAccountGate()
	g.now = func() time.Time { return now }
	g.setEmpty(10, GateKindBalance, nil, now, GateSourcePoll, 0)

	plan := (&alloc.Policy{System: []alloc.Layer{g}}).Plan(alloc.Lane{GroupID: 1, Model: "a"},
		[]alloc.Candidate{{AccountID: 10, Supports: true}, {AccountID: 11, Supports: true}}, false)
	if plan.Entries[0].Gate != alloc.Fallback || plan.Entries[1].Gate != alloc.Open {
		t.Fatalf("默认只排到最后，不拦掉：%+v", plan.Entries)
	}
	if plan.Mode != alloc.Serving {
		t.Fatalf("线路仍应有正常账号：%v", plan.Mode)
	}

	// block 模式：可用性缺失就不接，不再「留一个去试必败的上游」
	g.SetConfig(GateConfig{Enabled: true, Mode: GateModeBlock, StaleSeconds: 21600, AckHours: 6,
		HotPathFailures: 2, HotPathWindowSeconds: 300, KeyAuthFailures: 2})
	g.setEmpty(11, GateKindBalance, nil, now, GateSourcePoll, 0)
	plan = (&alloc.Policy{System: []alloc.Layer{g}}).Plan(alloc.Lane{GroupID: 1, Model: "a"},
		[]alloc.Candidate{{AccountID: 10, Supports: true}, {AccountID: 11, Supports: true}}, false)
	for _, e := range plan.Entries {
		if e.Gate != alloc.Block {
			t.Fatalf("block 模式全被拦时谁都不接：%+v", plan.Entries)
		}
	}
	if plan.Mode != alloc.Dead {
		t.Fatalf("全线路余额 / Key 不可用，线路应标记为没有可用账号：%v", plan.Mode)
	}
}

// 人工锁定不豁免可用性：余额 / Key 失效是硬门槛，锁定了也要停分配
func TestGateAppliesToLocked(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	g := NewAccountGate()
	g.now = func() time.Time { return now }
	g.setEmpty(10, GateKindBalance, nil, now, GateSourcePoll, 0)

	// 锁定是基准层（人工设定）给的：系统层不能改它
	plan := (&alloc.Policy{
		Base:   testLayer{name: "人工锁定", fn: func(_ alloc.Lane, es []alloc.Entry) { es[0].Locked = true }},
		System: []alloc.Layer{g},
	}).Plan(alloc.Lane{GroupID: 1, Model: "a"},
		[]alloc.Candidate{{AccountID: 10, Supports: true}, {AccountID: 11, Supports: true}}, false)
	if plan.Entries[0].Gate != alloc.Fallback {
		t.Fatalf("锁定的账号余额用完也要停分配（默认只排到最后）：%+v", plan.Entries[0])
	}
	if !plan.Entries[0].Locked {
		t.Fatalf("锁定标记本身不能被系统层改掉：%+v", plan.Entries[0])
	}
}

func TestGateReason(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	g := NewAccountGate()
	g.now = func() time.Time { return now }
	g.setEmpty(10, GateKindBalance, fptr(0), now.Add(-time.Minute), GateSourcePoll, 0)
	r := g.Reason(alloc.Lane{GroupID: 1, Model: "a"}, 10)
	if r == nil || r.Code != ReasonBalanceEmpty || r.Evidence == nil || r.Evidence.Source != GateSourcePoll {
		t.Fatalf("应当给出余额用完的原因和证据：%+v", r)
	}
	// 人工确认有效期内不算拦
	until := now.Add(time.Hour)
	g.Ack(10, until, "ops@test")
	if r := g.Reason(alloc.Lane{GroupID: 1, Model: "a"}, 10); r != nil {
		t.Fatalf("人工确认有效期内不该再有原因：%+v", r)
	}
}
