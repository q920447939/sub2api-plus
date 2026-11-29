//go:build unit

package dispatch

import (
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// 流量分配页的解释：和执行层是同一个 alloc.Policy，只是打开了解释模式。
// 测试数据见 logic_test.go：分组 1 里账号 10、11；线路 a 两个账号都能接，线路 b 只有 10 能接。

// fakeLayer 一个可控的系统层：给指定账号打折或不接
type fakeLayer struct {
	factor map[int64]float64
	block  map[int64]bool
}

func (fakeLayer) Name() string { return "测试层" }

func (f fakeLayer) Apply(_ alloc.Lane, es []alloc.Entry, n *alloc.Notes) {
	for i := range es {
		id := es[i].AccountID
		if v, ok := f.factor[id]; ok {
			es[i].Factor *= v
			n.Add(i, "打折")
		}
		if f.block[id] {
			es[i].Gate = alloc.Block
			n.Add(i, "不接")
		}
	}
}

func explainLane(t *testing.T, base []Rule, model string, sys ...alloc.Layer) AllocLane {
	t.Helper()
	l := NewLanes(testCatalog(), testTraffic(time.Now(), row(10, "a", 60), row(11, "a", 40), row(10, "b", 100)), base, sys...)
	lane, ok := l.explain(1, laneModel{Model: model, N: 100})
	if !ok {
		t.Fatalf("线路 %s 应该有账号可接", model)
	}
	return lane
}

func allocRow(t *testing.T, l AllocLane, id int64) AllocRow {
	t.Helper()
	for _, r := range l.Rows {
		if r.AccountID == id {
			return r
		}
	}
	t.Fatalf("线路上没有账号 %d：%+v", id, l.Rows)
	return AllocRow{}
}

func hasStep(r AllocRow, layer, sub string) bool {
	for _, s := range r.Steps {
		if s.Layer == layer && strings.Contains(s.Note, sub) {
			return true
		}
	}
	return false
}

func TestExplainBaseOnly(t *testing.T) {
	l := explainLane(t, nil, "a")
	if l.Mode != "serving" || l.Requests != 100 || len(l.Rows) != 2 {
		t.Fatalf("%+v", l)
	}
	for _, id := range []int64{10, 11} {
		r := allocRow(t, l, id)
		if !near(r.Pct, 50) || !near(r.BasePct, 50) || r.Factor != 1 || r.Cap != 1 || r.Gate != "open" || r.Locked {
			t.Fatalf("没设权重的账号应该均分、不打折：%+v", r)
		}
		if !hasStep(r, "人工基准", "普通份额") {
			t.Fatalf("应该写明「没设，按普通份额」：%+v", r.Steps)
		}
	}
}

func TestExplainSystemLayerDiscount(t *testing.T) {
	l := explainLane(t, nil, "a", fakeLayer{factor: map[int64]float64{11: 0.5}})
	r10, r11 := allocRow(t, l, 10), allocRow(t, l, 11)
	if !near(r10.Pct, 66.7) || !near(r11.Pct, 33.3) {
		t.Fatalf("11 打五折后应该是 2:1：%v / %v", r10.Pct, r11.Pct)
	}
	if !near(r11.BasePct, 50) || r11.Factor != 0.5 {
		t.Fatalf("人工基准占比不受系统层影响，折扣单独列：%+v", r11)
	}
	if !hasStep(r11, "测试层", "打折") || hasStep(r10, "测试层", "") {
		t.Fatalf("只有被打折的账号才有系统层的原因：%+v / %+v", r11.Steps, r10.Steps)
	}
	if l.Rows[0].AccountID != 10 {
		t.Fatalf("占比高的排前面：%+v", l.Rows)
	}
}

func TestExplainBlockedAccountGetsNothing(t *testing.T) {
	l := explainLane(t, nil, "a", fakeLayer{block: map[int64]bool{11: true}})
	r10, r11 := allocRow(t, l, 10), allocRow(t, l, 11)
	if r11.Gate != "block" || r11.Pct != 0 || !near(r10.Pct, 100) || l.Mode != "serving" {
		t.Fatalf("%+v / %+v / %s", r10, r11, l.Mode)
	}
}

func TestExplainPauseModes(t *testing.T) {
	zero := 0.0
	soft := setRules(nil, []RuleChange{{AccountID: 10, GroupID: 1, Weight: &zero}})
	l := explainLane(t, soft, "b")
	if l.Mode != "fallback" || allocRow(t, l, 10).Gate != "fallback" {
		t.Fatalf("只有 10 能接线路 b，设成零权重后线路上只剩它，仍由它承接：%+v", l)
	}
	if !hasStep(allocRow(t, l, 10), "人工基准", "零权重") {
		t.Fatalf("应该写明暂停：%+v", allocRow(t, l, 10).Steps)
	}

	hard := setRules(nil, []RuleChange{{AccountID: 10, GroupID: 1, Weight: &zero, Hard: true}})
	l = explainLane(t, hard, "b")
	if l.Mode != "dead" || allocRow(t, l, 10).Gate != "block" {
		t.Fatalf("勾了一起停掉，线路 b 应该没有账号可用：%+v", l)
	}
}

func TestExplainSkipsModelNobodySupports(t *testing.T) {
	l := NewLanes(testCatalog(), testTraffic(time.Now(), row(10, "a", 60)), nil)
	if _, ok := l.explain(1, laneModel{Model: "zzz", N: 1}); ok {
		t.Fatal("没有账号支持的模型不应该出现在分配表里")
	}
}

// 接真实的故障保护层：页面上看到的避开，就是线上分配会做的
func TestExplainWithRealGuard(t *testing.T) {
	g := runtime.New()
	cfg := g.Config()
	cfg.KeepHealthy = 1 // 默认至少留 2 个账号，两个账号的线路永远不会避开
	g.SetConfig(cfg)
	for i := 0; i < 10; i++ {
		g.Record(11, "a", true, "上游 502")
	}

	l := explainLane(t, nil, "a", g)
	r10, r11 := allocRow(t, l, 10), allocRow(t, l, 11)
	if r11.Gate != "block" || r11.Pct != 0 || !near(r10.Pct, 100) {
		t.Fatalf("11 连续失败应该被避开：%+v / %+v", r10, r11)
	}
	if !hasStep(r11, "故障保护", "暂停分配") {
		t.Fatalf("应该写明故障保护为什么避开它：%+v", r11.Steps)
	}
	if len(r10.Steps) != 1 || r10.Steps[0].Layer != "人工基准" {
		t.Fatalf("没出问题的账号只有人工基准这一条：%+v", r10.Steps)
	}
}
