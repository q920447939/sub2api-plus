//go:build unit

package runtime

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// 暂停分配、反复暂停提示，以及恢复期的档位（1% → 5% → 20% → 50% → 基准份额）。

func lastEvent(evs *[]Event) Event {
	if len(*evs) == 0 {
		return Event{}
	}
	return (*evs)[len(*evs)-1]
}

func TestPauseBackoffAndEscalate(t *testing.T) {
	g, now, evs := newGuard(t)
	record(g, 1, 2, 10) // 12 次里失败 10 次（83%）→ 暂停分配 30 秒
	p := planOf(g, 1, 2, 3, 4)
	if e := entry(p, 1); e.Gate != alloc.Block || e.Share != 0 {
		t.Fatalf("应该暂停分配：%+v", p.Entries)
	}
	if ev := lastEvent(evs); ev.Kind != EventAvoid || ev.Count != 1 || !ev.Until.Equal(now.Add(30*time.Second)) {
		t.Fatalf("暂停事件：%+v", *evs)
	}
	// 暂停结束，统计窗口已清空：重新攒够 10 次失败才会再暂停，第二次 60 秒
	*now = now.Add(31 * time.Second)
	record(g, 1, 0, 10)
	if ev := lastEvent(evs); ev.Kind != EventAvoid || ev.Count != 2 || ev.Until.Sub(*now) != 60*time.Second {
		t.Fatalf("第二次暂停时长翻倍：%+v", *evs)
	}
	// 第三次：120 秒，并提示建议转入受限
	*now = now.Add(61 * time.Second)
	record(g, 1, 0, 10)
	if ev := lastEvent(evs); ev.Kind != EventEscalate || ev.Count != 3 || ev.Until.Sub(*now) != 120*time.Second {
		t.Fatalf("第三次提示转入受限：%+v", *evs)
	}
}

func TestReduceEventForSmallTraffic(t *testing.T) {
	g, _, evs := newGuard(t)
	record(g, 1, 0, 5) // 5 次全失败：失败率到了暂停线，但次数不到 10 次 → 只压到最低，不暂停
	if len(*evs) != 1 || (*evs)[0].Kind != EventReduce || (*evs)[0].Attempts != 5 || (*evs)[0].Failures != 5 {
		t.Fatalf("应该只发一条压到最低的事件：%+v", *evs)
	}
	if e := entry(planOf(g, 1, 2, 3), 1); e.Gate != alloc.Open || !near(e.Cap, 0.01) {
		t.Fatalf("压到最低但不暂停：%+v", e)
	}
	record(g, 1, 0, 4) // 共 9 次：还不到 10 次，不重复发事件
	if len(*evs) != 1 {
		t.Fatalf("不该重复发事件：%+v", *evs)
	}
	record(g, 1, 0, 1) // 第 10 次：暂停分配
	if ev := lastEvent(evs); ev.Kind != EventAvoid {
		t.Fatalf("攒够 10 次失败应该暂停：%+v", *evs)
	}
}

func TestRampNeedsSuccessesAndStay(t *testing.T) {
	g, now, _ := newGuard(t)
	record(g, 1, 2, 10) // 暂停分配 30 秒
	*now = now.Add(31 * time.Second)
	if st := statusOf(g, 1); st.AvoidUntil != nil || !st.Ramping || st.Tier != 1 || st.Tiers != 4 || !near(st.TierCap, 0.01) {
		t.Fatalf("暂停结束后应从第 1 档（1%%）起步：%+v", st)
	}
	if e := entry(planOf(g, 1, 2, 3, 4), 1); e.Gate != alloc.Open || !near(e.Cap, 0.01) {
		t.Fatalf("第 1 档的份额上限是 1%%：%+v", e)
	}
	// 成功够 5 次，但停留不到 2 分钟：不升档
	record(g, 1, 5, 0)
	if st := statusOf(g, 1); st.Tier != 1 {
		t.Fatalf("停留不够不该升档：%+v", st)
	}
	// 停留够 2 分钟，再成功一次：升到第 2 档（5%）
	*now = now.Add(2 * time.Minute)
	record(g, 1, 1, 0)
	if st := statusOf(g, 1); st.Tier != 2 || !near(st.TierCap, 0.05) {
		t.Fatalf("应升到第 2 档：%+v", st)
	}
	if e := entry(planOf(g, 1, 2, 3, 4), 1); !near(e.Cap, 0.05) {
		t.Fatalf("第 2 档的份额上限是 5%%：%+v", e)
	}
}

func TestRampFallbackDoublesStay(t *testing.T) {
	g, now, _ := newGuard(t)
	record(g, 1, 2, 10)
	*now = now.Add(31 * time.Second)
	record(g, 1, 5, 0)
	*now = now.Add(2 * time.Minute)
	record(g, 1, 1, 0) // 升到第 2 档
	record(g, 1, 0, 2) // 这一档里失败 2 次、失败率超过 30%：退回第 1 档，之后每档至少停 4 分钟
	if st := statusOf(g, 1); st.Tier != 1 {
		t.Fatalf("应退回第 1 档：%+v", st)
	}
	*now = now.Add(121 * time.Second)
	record(g, 1, 5, 0)
	if st := statusOf(g, 1); st.Tier != 1 {
		t.Fatalf("停留翻倍后，121 秒还不够：%+v", st)
	}
	*now = now.Add(120 * time.Second)
	record(g, 1, 1, 0)
	if st := statusOf(g, 1); st.Tier != 2 {
		t.Fatalf("停够 4 分钟应升档：%+v", st)
	}
}

func TestRampWithoutSuccessesStaysAndGetsFlagged(t *testing.T) {
	g, now, _ := newGuard(t)
	record(g, 1, 2, 10)
	*now = now.Add(31 * time.Second)
	g.sweep()
	if st := statusOf(g, 1); st.Tier != 1 || st.Stalled {
		t.Fatalf("才过 31 秒，不该升档，也不该提示：%+v", st)
	}
	// 没有请求也没有失败，没有成功的证据：多久都停在这一档，不会自己放开
	*now = now.Add(119 * time.Minute)
	g.sweep()
	if st := statusOf(g, 1); st.Tier != 1 || !st.Ramping || st.Stalled {
		t.Fatalf("没有成功的请求不该升档；停了不到 2 小时也还不用提示：%+v", st)
	}
	*now = now.Add(2 * time.Minute)
	g.sweep()
	if st := statusOf(g, 1); st.Tier != 1 || !st.Stalled {
		t.Fatalf("停满 2 小时还升不上去，应该提示人来处理：%+v", st)
	}
	if e := entry(planOf(g, 1, 2, 3, 4), 1); !near(e.Cap, 0.01) {
		t.Fatalf("提示不等于放开，份额上限还是 1%%：%+v", e)
	}
}

func TestRampSweepAdvancesOnceSuccessesAreIn(t *testing.T) {
	g, now, _ := newGuard(t)
	record(g, 1, 2, 10)
	*now = now.Add(31 * time.Second)
	record(g, 1, 5, 0) // 成功够了，但停留不到 2 分钟
	if st := statusOf(g, 1); st.Tier != 1 {
		t.Fatalf("停留不够不该升档：%+v", st)
	}
	*now = now.Add(2 * time.Minute)
	g.sweep() // 之后没有新请求：成功的证据已经够了，停留也到了，由定时推进升档
	if st := statusOf(g, 1); st.Tier != 2 || !near(st.TierCap, 0.05) {
		t.Fatalf("成功够了、停留够了，没有新请求也该升档：%+v", st)
	}
}
