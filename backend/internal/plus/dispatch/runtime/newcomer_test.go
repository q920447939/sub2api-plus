//go:build unit

package runtime

import (
	"testing"
	"time"
)

// 新接入放量：名单里的新账号第一次出现在线路上，就从恢复期的最低一档开始，攒够成功次数自动升档。
// 只压它自己的份额上限，别的账号照常分；不在名单里了（超过 3 天、或者人工设了权重）就不再压。

func TestNewcomerStartsAtLowestTier(t *testing.T) {
	g, _, evs := newGuard(t)
	g.SetNewcomers([]int64{1})
	p := planOf(g, 1, 2, 3)
	if e := entry(p, 1); !near(e.Cap, 0.01) || !near(p.Share(1), 0.01) {
		t.Fatalf("新账号应该从最低一档（1%%）起步：%+v", e)
	}
	if !near(p.Share(2), 0.495) || !near(p.Share(3), 0.495) {
		t.Fatalf("让出来的份额分给其他账号：%+v", p.Entries)
	}
	if len(*evs) != 0 {
		t.Fatalf("放量不是故障，不该有故障事件：%+v", *evs)
	}
}

func TestNewcomerRampsUpWithSuccesses(t *testing.T) {
	g, now, _ := newGuard(t)
	g.SetNewcomers([]int64{1})
	planOf(g, 1, 2, 3) // 第一次出现在线路上，开始放量
	// 基准份额是 1/3：5% 和 20% 档压得住，50% 档已经高于基准份额不再压，走完四档回到基准
	for _, want := range []float64{0.05, 0.2, 1, 1} {
		*now = now.Add(3 * time.Minute)
		record(g, 1, 5, 0)
		if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, want) {
			t.Fatalf("攒够 5 次成功、停留够了就升一档：上限应是 %v，得到 %+v", want, e)
		}
	}
}

func TestNewcomerNotInListIsUntouched(t *testing.T) {
	g, _, _ := newGuard(t)
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("不在新接入名单里的账号不该被压：%+v", e)
	}
}

func TestNewcomerStopsWhenNoLongerNew(t *testing.T) {
	g, _, _ := newGuard(t)
	g.SetNewcomers([]int64{1})
	planOf(g, 1, 2, 3)
	g.SetNewcomers(nil) // 超过 3 天，或者人工设了权重
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("不再算新接入以后不该再按放量压它：%+v", e)
	}
}

func TestNewcomerAloneIsNotCapped(t *testing.T) {
	g, _, _ := newGuard(t)
	g.SetNewcomers([]int64{1})
	if p := planOf(g, 1); !near(p.Share(1), 1) {
		t.Fatalf("线路上只有它一个账号时请求不能无处可去：%+v", p.Entries)
	}
}

// 放量走完以后账号闲一阵子，状态被定期清理时不能删掉：删了再来请求就又从最低一档重新放量
func TestNewcomerRampIsNotRestartedAfterIdle(t *testing.T) {
	g, now, _ := newGuard(t)
	g.SetNewcomers([]int64{1})
	planOf(g, 1, 2, 3)
	for i := 0; i < 4; i++ {
		*now = now.Add(3 * time.Minute)
		record(g, 1, 5, 0)
	}
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("四档走完应该回到基准份额：%+v", e)
	}
	*now = now.Add(3 * time.Hour)
	g.sweep()
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("闲置被清理以后不该从最低一档重新放量：%+v", e)
	}
}
