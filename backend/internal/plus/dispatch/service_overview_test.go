//go:build unit

package dispatch

import (
	"testing"
	"time"
)

func TestFailingThreshold(t *testing.T) {
	cases := []struct {
		name     string
		ok, fail int64
		want     bool
	}{
		{"失败不到 20 次不算", 0, 19, false},
		{"一次成功都没有、失败 20 次", 0, 20, true},
		{"成功占到失败的一成不算", 2, 20, false},
		{"成功不到失败的一成", 1, 20, true},
	}
	for _, c := range cases {
		if got := isFailing(c.ok, c.fail); got != c.want {
			t.Errorf("%s：得到 %v，应该是 %v", c.name, got, c.want)
		}
	}
}

func TestAccountStatesFailingAndNormal(t *testing.T) {
	now := time.Now()
	bad := TRow{TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Errors: 30}}
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 60), bad)}
	states := (&Service{}).allocationOf(st)
	got := accountStates(st, states, nil)
	if got[10] != StateNormal || got[11] != StateFailing {
		t.Fatalf("10 应该是常规调度、11 近 24 小时 30 次全失败应该是调用失败多：%v", got)
	}
}
