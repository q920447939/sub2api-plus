//go:build unit

package dispatch

import "testing"

// 一条线路上生效的是哪条设置：人工设定（不管按模型还是全部模型）优先于自动权重；同一类里按模型的优先
func TestEffectiveRuleManualBeatsAuto(t *testing.T) {
	rules := []Rule{
		{AccountID: 1, GroupID: 10, Model: "m", Weight: 2, Source: SourceAuto},
		{AccountID: 1, GroupID: 10, Model: "", Weight: 0, Source: SourceManual},
		{AccountID: 2, GroupID: 10, Model: "m", Weight: 1.5, Source: SourceAuto},
	}
	cases := []struct {
		name      string
		accountID int64
		groupID   int64
		model     string
		want      string
		weight    float64
	}{
		{"人工的「全部模型」优先于按模型的自动权重", 1, 10, "m", SourceManual, 0},
		{"只有自动权重", 2, 10, "m", SourceAuto, 1.5},
		{"这个账号没设", 3, 10, "m", "", 0},
		{"别的分组不算", 2, 11, "m", "", 0},
	}
	for _, c := range cases {
		r := effectiveRule(rules, c.accountID, c.groupID, c.model)
		got, w := "", 0.0
		if r != nil {
			got, w = r.Source, r.Weight
		}
		if got != c.want || w != c.weight {
			t.Errorf("%s：得到 %q（%v），应该是 %q（%v）", c.name, got, w, c.want, c.weight)
		}
	}
}
