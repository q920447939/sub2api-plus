//go:build unit

package dispatch

import (
	"testing"
	"time"
)

// 权重刚调整过：近 24 小时的实际份额还含调整前的流量，偏差先不当异常看（接口里数字照给，页面写「刚调整」）。

func TestRecentRule(t *testing.T) {
	now := time.Now()
	rule := func(model, source string, age time.Duration) []Rule {
		r := Rule{AccountID: 11, GroupID: 1, Model: model, Source: source}
		if age > 0 {
			r.CreatedAt = now.Add(-age)
		}
		return []Rule{r}
	}
	cases := []struct {
		name  string
		rules []Rule
		group int64
		want  bool
	}{
		{"人工设定、这个模型自己的、1 小时前", rule("a", SourceManual, time.Hour), 1, true},
		{"人工设定、全部模型的、1 小时前", rule("", SourceManual, time.Hour), 1, true},
		{"人工设定、25 小时前", rule("", SourceManual, 25*time.Hour), 1, false},
		{"初始基线不算", rule("", SourceMigrate, time.Hour), 1, false},
		{"别的模型的设定不算", rule("b", SourceManual, time.Hour), 1, false},
		{"别的分组的设定不算", rule("", SourceManual, time.Hour), 2, false},
		{"没有创建时间不算", rule("", SourceManual, 0), 1, false},
		{"没有设定", nil, 1, false},
	}
	for _, c := range cases {
		if got := recentRule(c.rules, c.group, "a", 11, now); got != c.want {
			t.Errorf("%s：得到 %v，应该是 %v", c.name, got, c.want)
		}
	}
}

// 线路 a：账号 10 实际 60、账号 11 实际 40；账号 11 设成权重 0 后目标是 100 / 0，偏差 −40 / +40
func recentGroupState(now time.Time, r Rule) *state {
	r.AccountID, r.GroupID, r.Weight = 11, 1, 0
	return &state{now: now, cat: testCatalog(), rules: []Rule{r}, tr: testTraffic(now, row(10, "a", 60), row(11, "a", 40))}
}

func TestGroupDetailRecentAdjust(t *testing.T) {
	now := time.Now()
	d, err := (&Service{}).groupDetailOf(recentGroupState(now, Rule{Source: SourceManual, CreatedAt: now.Add(-time.Hour)}), 1)
	if err != nil {
		t.Fatal(err)
	}
	a := laneOf(d, "a")
	if a == nil {
		t.Fatalf("应该有线路 a：%+v", d.Lanes)
	}
	r10, r11 := laneRowOf(a, 10), laneRowOf(a, 11)
	if r10 == nil || r11 == nil || !r10.Recent || !r11.Recent {
		t.Fatalf("线路上有人工设定刚调整，线路上每个账号都标「刚调整」：%+v %+v", r10, r11)
	}
	if r11.Dev < 20 {
		t.Errorf("接口里偏差的数字照给（页面不显示）：%+v", r11)
	}
	if a.Bad || a.MaxDev != 0 {
		t.Errorf("刚调整的线路不能因为份额偏差排到前面：%+v", a)
	}
	for _, id := range []int64{10, 11} {
		if acc := groupAccOf(d, id); acc == nil || !acc.Recent || acc.OffLanes != 0 {
			t.Errorf("账号 %d 摘要里标「刚调整」，不计入偏差大的线路：%+v", id, acc)
		}
	}
}

func TestGroupDetailRecentExpired(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		rule Rule
	}{
		{"调整超过 24 小时", Rule{Source: SourceManual, CreatedAt: now.Add(-30 * time.Hour)}},
		{"初始基线不算刚调整", Rule{Source: SourceMigrate, CreatedAt: now.Add(-time.Hour)}},
	}
	for _, c := range cases {
		d, err := (&Service{}).groupDetailOf(recentGroupState(now, c.rule), 1)
		if err != nil {
			t.Fatal(err)
		}
		a := laneOf(d, "a")
		if a == nil {
			t.Fatalf("%s：应该有线路 a：%+v", c.name, d.Lanes)
		}
		if r11 := laneRowOf(a, 11); r11 == nil || r11.Recent {
			t.Errorf("%s：不该标「刚调整」：%+v", c.name, r11)
		}
		if !a.Bad || a.MaxDev < devWarn {
			t.Errorf("%s：偏差照常判断，线路排前面：%+v", c.name, a)
		}
		if acc := groupAccOf(d, 11); acc == nil || acc.Recent || acc.OffLanes != 1 {
			t.Errorf("%s：账号摘要照常计入偏差大的线路：%+v", c.name, acc)
		}
	}
}
