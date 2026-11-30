//go:build unit

package alloc

import "testing"

// 人工设定优先于初始基线（Seed），不管哪个更细。线上的情况：003不降智切换时按模型写了初始基线，
// 后来人在分组上设了「全部模型 = 零权重」，按模型的初始基线把零权重顶掉了，设了等于没设。

func TestManualWholeGroupBeatsSeedModelRule(t *testing.T) {
	rules := []BaseRule{
		{GroupID: 1, AccountID: 1, Model: "m", Weight: 2, Seed: true}, // 初始基线（按模型）
		{GroupID: 1, AccountID: 1, Weight: 0},                         // 人工：全部模型零权重
	}
	r, ok := NewBaseTable(rules, nil).Rule(lane, 1)
	if !ok || r.Seed || r.Weight != 0 {
		t.Fatalf("生效的应该是人工的零权重：%+v %v", r, ok)
	}
	p := plan(t, rules, nil, cands(1, 2))
	if p.Entries[0].Gate != Fallback || !near(p.Share(1), 0) || !near(p.Share(2), 1) {
		t.Fatalf("账号 1 应该是零权重（不分份额、排在最后），份额全给账号 2：%+v", p.Entries)
	}
}

func TestManualHardWholeGroupBeatsSeedModelRule(t *testing.T) {
	rules := []BaseRule{
		{GroupID: 1, AccountID: 1, Model: "m", Weight: 2, Seed: true},
		{GroupID: 1, AccountID: 1, Weight: 0, Hard: true}, // 人工：全部模型全停
	}
	p := plan(t, rules, nil, cands(1, 2))
	if p.Entries[0].Gate != Block {
		t.Fatalf("全停也要盖过按模型的初始基线：%+v", p.Entries)
	}
}

func TestSameKindModelRuleStillWins(t *testing.T) {
	// 同是人工设定：按模型的优先于全部模型
	manual := NewBaseTable([]BaseRule{{GroupID: 1, AccountID: 1, Weight: 0}, {GroupID: 1, AccountID: 1, Model: "m", Weight: 3}}, nil)
	if r, _ := manual.Rule(lane, 1); r.Weight != 3 {
		t.Fatalf("人工按模型的设置应该优先：%+v", r)
	}
	// 同是初始基线：按模型的优先于全部模型；别的模型落到全部模型
	seed := NewBaseTable([]BaseRule{{GroupID: 1, AccountID: 1, Weight: 0.5, Seed: true}, {GroupID: 1, AccountID: 1, Model: "m", Weight: 2, Seed: true}}, nil)
	if r, _ := seed.Rule(lane, 1); r.Weight != 2 {
		t.Fatalf("初始基线按模型的应该优先：%+v", r)
	}
	if r, _ := seed.Rule(Lane{GroupID: 1, Model: "other"}, 1); r.Weight != 0.5 {
		t.Fatalf("没有按模型的初始基线时用全部模型的：%+v", r)
	}
	if !seed.HasGroup(1) || seed.HasGroup(2) {
		t.Fatal("HasGroup 要把初始基线算进去")
	}
}

func TestManualModelRuleBeatsSeedWholeGroup(t *testing.T) {
	// 初始基线写了全部模型 0.5，人在这个模型上设 4：人工的生效
	tbl := NewBaseTable([]BaseRule{{GroupID: 1, AccountID: 1, Weight: 0.5, Seed: true}, {GroupID: 1, AccountID: 1, Model: "m", Weight: 4}}, nil)
	if r, _ := tbl.Rule(lane, 1); r.Weight != 4 || r.Seed {
		t.Fatalf("%+v", r)
	}
}
