//go:build unit

package dispatch

import (
	"context"
	"testing"
	"time"
)

// 待处理事项里「成功率偏低」和「故障降权」的说法要和平台卡片、分组页一致：
// 已经被故障保护压低份额的账号写「故障降权」，其余照旧。

// lowRateState 账号 10 有 60 次成功；账号 11 近 24 小时 70 次成功、35 次失败（成功率偏低，但还没到调用失败多）
func lowRateState(now time.Time) *state {
	bad := TRow{TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 70, Errors: 35}}
	return &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 60), bad)}
}

func TestTodoLowRateKind(t *testing.T) {
	cases := []struct {
		name   string
		states map[int64]string
		want   string
	}{
		{"没被故障保护压低", map[int64]string{11: StateNormal}, "成功率偏低"},
		{"已被故障保护压低", map[int64]string{11: StateReduced}, "故障降权"},
		{"没有状态信息", nil, "成功率偏低"},
	}
	for _, c := range cases {
		items, _ := (&Service{}).todo(context.Background(), lowRateState(time.Now()), nil, c.states)
		if len(items) != 1 || items[0].AccountID != 11 {
			t.Fatalf("%s：只有账号 11 应该列在待处理事项里：%+v", c.name, items)
		}
		if items[0].Kind != c.want || items[0].Level != "warn" {
			t.Errorf("%s：标签应该是「%s」、级别 warn，实际：%+v", c.name, c.want, items[0])
		}
	}
}
