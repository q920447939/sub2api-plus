//go:build unit

package dispatch

import "testing"

// 人工设成权重 0 的叫法：不分份额的叫「零权重」，连零权重也不接的叫「全停」。
// 「暂停分配」只指故障保护，不能和它混用。
func TestRuleTextZeroWeight(t *testing.T) {
	cases := []struct {
		name string
		s    *RuleState
		want string
	}{
		{"没有设置", nil, "正常"},
		{"权重 0，零权重", &RuleState{Weight: 0}, "零权重"},
		{"权重 0，全停", &RuleState{Weight: 0, Hard: true}, "全停"},
	}
	for _, c := range cases {
		if got := ruleText(c.s); got != c.want {
			t.Errorf("%s：得到「%s」，应该是「%s」", c.name, got, c.want)
		}
	}
	// 两种说法不一样，sameState 才分得出零权重和全停
	if sameState(&RuleState{Weight: 0}, &RuleState{Weight: 0, Hard: true}) {
		t.Errorf("零权重和全停不能当成同一个状态")
	}
}
