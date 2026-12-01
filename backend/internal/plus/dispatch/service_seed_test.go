//go:build unit

package dispatch

import (
	"slices"
	"testing"
	"time"
)

// 人工设定优先于初始基线（线上 003不降智：按模型的初始基线把人设的「全部模型 = 零权重」顶掉了）。
// 账号 11 在分组 1 有三条按模型的初始基线，人后来在分组上设了全部模型零权重；账号 10 只有初始基线。
func seedShadowState(now time.Time) *state {
	rules := []Rule{
		{AccountID: 11, GroupID: 1, Model: "a", Weight: 1.5, Source: SourceAuto},
		{AccountID: 11, GroupID: 1, Model: "b", Weight: 1.2, Source: SourceAuto},
		{AccountID: 11, GroupID: 1, Model: "c", Weight: 0.8, Source: SourceAuto},
		{AccountID: 10, GroupID: 1, Model: "a", Weight: 0.5, Source: SourceAuto},
		{AccountID: 11, GroupID: 1, Model: "", Weight: 0, Source: SourceManual, CreatedAt: now.Add(-48 * time.Hour)},
	}
	return &state{now: now, cat: testCatalog(), rules: rules, tr: testTraffic(now, row(10, "a", 60), row(11, "a", 40))}
}

func TestEffectiveRuleManualBeatsSeed(t *testing.T) {
	st := seedShadowState(time.Now())
	if r := effectiveRule(st.rules, 11, 1, "a"); r == nil || r.Source != SourceManual || r.Weight != 0 {
		t.Fatalf("生效的应该是人工的全部模型零权重：%+v", r)
	}
	if r := effectiveRule(st.rules, 11, 1, "a"); r == nil || r.Source != SourceManual {
		t.Fatalf("权重来源应该写人工设定：%+v", r)
	}
	if r := effectiveRule(st.rules, 10, 1, "a"); r == nil || r.Source != SourceAuto || r.Weight != 0.5 {
		t.Fatalf("没有人工设定的账号用自动权重：%+v", r)
	}
	if b := baseRules(st.rules); !b[0].Seed || b[4].Seed {
		t.Fatalf("初始基线要标成 Seed，人工设定不标：%+v", b)
	}
}

func TestGroupDetailManualZeroOverridesSeed(t *testing.T) {
	d, err := (&Service{}).groupDetailOf(seedShadowState(time.Now()), 1)
	if err != nil {
		t.Fatal(err)
	}
	a := laneOf(d, "a")
	if a == nil {
		t.Fatalf("应该有线路 a：%+v", d.Lanes)
	}
	r10, r11 := laneRowOf(a, 10), laneRowOf(a, 11)
	if r11 == nil || r11.Target != 0 || r11.State != StateZero || r11.BaseSource != SourceManual || r11.Weight != 0 {
		t.Fatalf("账号 11 应该是人工设定的零权重、目标份额 0：%+v", r11)
	}
	if r10 == nil || r10.Target != 100 {
		t.Fatalf("份额应该全给账号 10：%+v", r10)
	}
	if acc := groupAccOf(d, 11); acc == nil || !slices.Contains(acc.States, StateZero) || d.Group.ZeroAccounts != 1 {
		t.Fatalf("账号 11 在这个分组算零权重账号：%+v，零权重账号数 %d", acc, d.Group.ZeroAccounts)
	}
}

func TestRuleCountsSkipShadowedSeeds(t *testing.T) {
	_, byGroup := ruleCounts(seedShadowState(time.Now()).rules)
	if c := byGroup[groupAcc{1, 11}]; c.total != 1 || c.zero != 1 || !c.mostlyZero() {
		t.Fatalf("被人工「全部模型」盖住的初始基线不再算数：%+v", c)
	}
	if c := byGroup[groupAcc{1, 10}]; c.total != 1 || c.zero != 0 {
		t.Fatalf("没有人工设定的账号照旧数初始基线：%+v", c)
	}
}

func TestSheetShowsInheritedZeroAndUntouchedIsNoop(t *testing.T) {
	st := seedShadowState(time.Now())
	row, ok := openRow(st, st.lanes(), 11, "a", 1)
	if !ok || row.Mode != "pause" || row.Hard {
		t.Fatalf("按模型打开弹层，要显示沿用来的零权重：%+v %v", row, ok)
	}
	sh, err := (&Service{}).sheetCompute(st, SheetReq{AccountID: 11, Model: "a", Rows: []SheetRow{row}})
	if err != nil {
		t.Fatal(err)
	}
	if sh.Changed || len(sh.next) != len(st.rules) {
		t.Fatalf("没动过的分组不能写成新的人工设定：changed=%v，规则 %d → %d", sh.Changed, len(st.rules), len(sh.next))
	}
	// 改成正常：去掉这个模型自己的设置，它仍沿用全部模型的零权重，份额不变（页面会提示）
	sh, err = (&Service{}).sheetCompute(st, SheetReq{AccountID: 11, Model: "a", Rows: []SheetRow{{GroupID: 1, Mode: "normal"}}})
	if err != nil {
		t.Fatal(err)
	}
	if g := sh.Groups[0]; g.Now.Pct != 0 || g.Next.Pct != 0 {
		t.Fatalf("全部模型的零权重还在，预计份额仍是 0：%+v → %+v", g.Now.Pct, g.Next.Pct)
	}
}
