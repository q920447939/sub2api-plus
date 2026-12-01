//go:build unit

package runtime

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// 新接入放量：「账号 × 模型」最近（ProvenHours）没有成功过，第一次出现在线路上就从恢复期的最低一档开始，攒够成功次数自动升档。
// 新账号、新加进映射的模型、停了很久又打开的账号都一样。只压它自己的份额上限，别的账号照常分。

// proven 除了 unproven 以外的账号都在 "m" 上验证过
func proven(g *Guard, unproven int64, ids ...int64) {
	m := map[int64][]string{}
	for _, id := range ids {
		if id != unproven {
			m[id] = []string{"M"}
		}
	}
	g.SetProven(m)
}

func TestNewcomerStartsAtLowestTier(t *testing.T) {
	g, _, evs := newGuard(t)
	proven(g, 1, 1, 2, 3)
	p := planOf(g, 1, 2, 3)
	if e := entry(p, 1); !near(e.Cap, 0.01) || !near(p.Share(1), 0.01) {
		t.Fatalf("没验证过的账号应该从最低一档（1%%）起步：%+v", e)
	}
	if !near(p.Share(2), 0.495) || !near(p.Share(3), 0.495) {
		t.Fatalf("让出来的份额分给其他账号：%+v", p.Entries)
	}
	if len(*evs) != 0 {
		t.Fatalf("放量不是故障，不该有故障事件：%+v", *evs)
	}
}

// 放量途中有了成功记录（下一次刷新名单时它就算验证过了），不能提前结束放量：每一档照样要攒够成功次数
func TestNewcomerRampsUpWithSuccessesEvenAfterProven(t *testing.T) {
	g, now, _ := newGuard(t)
	proven(g, 1, 1, 2, 3)
	planOf(g, 1, 2, 3) // 第一次出现在线路上，开始放量
	g.SetProven(map[int64][]string{1: {"m"}, 2: {"m"}, 3: {"m"}})
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 0.01) {
		t.Fatalf("有了第一次成功不该提前放开：%+v", e)
	}
	// 基准份额是 1/3：5% 和 20% 档压得住，50% 档已经高于基准份额不再压，走完四档回到基准
	for _, want := range []float64{0.05, 0.2, 1, 1} {
		*now = now.Add(3 * time.Minute)
		record(g, 1, 5, 0)
		if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, want) {
			t.Fatalf("攒够 5 次成功、停留够了就升一档：上限应是 %v，得到 %+v", want, e)
		}
	}
}

func TestProvenIsUntouched(t *testing.T) {
	g, _, _ := newGuard(t)
	proven(g, 0, 1, 2, 3)
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("验证过的账号不该被压：%+v", e)
	}
}

// 名单还没加载（刚启动）时谁都不算没验证过，不能一启动就把所有账号压到最低
func TestNoProvenListMeansNobodyIsNew(t *testing.T) {
	g, _, _ := newGuard(t)
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("名单没加载时不该压：%+v", e)
	}
}

// 按模型判断：账号在 A 模型上验证过，新加的 B 模型照样要放量
func TestNewModelOfKnownAccountRamps(t *testing.T) {
	g, _, _ := newGuard(t)
	g.SetProven(map[int64][]string{1: {"other"}, 2: {"m"}, 3: {"m"}})
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 0.01) {
		t.Fatalf("新加进映射的模型要从最低一档放量：%+v", e)
	}
}

func TestNewcomerAloneIsNotCapped(t *testing.T) {
	g, _, _ := newGuard(t)
	g.SetProven(map[int64][]string{})
	if p := planOf(g, 1); !near(p.Share(1), 1) {
		t.Fatalf("线路上只有它一个账号时请求不能无处可去：%+v", p.Entries)
	}
}

// 放量走完、有了成功记录以后闲一阵子，状态被清理也不会重新放量（它在名单里了）
func TestNewcomerRampIsNotRestartedAfterIdle(t *testing.T) {
	g, now, _ := newGuard(t)
	proven(g, 1, 1, 2, 3)
	planOf(g, 1, 2, 3)
	for i := 0; i < 4; i++ {
		*now = now.Add(3 * time.Minute)
		record(g, 1, 5, 0)
	}
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("四档走完应该回到基准份额：%+v", e)
	}
	proven(g, 0, 1, 2, 3)
	planOf(g, 1, 2, 3)
	*now = now.Add(3 * time.Hour)
	g.sweep()
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("闲置被清理以后不该从最低一档重新放量：%+v", e)
	}
}

// 验证过、后来很久没流量（掉出名单）的账号再回来：重新放量验证
func TestLongIdleAccountIsVerifiedAgain(t *testing.T) {
	g, now, _ := newGuard(t)
	proven(g, 1, 1, 2, 3)
	planOf(g, 1, 2, 3)
	for i := 0; i < 4; i++ {
		*now = now.Add(3 * time.Minute)
		record(g, 1, 5, 0)
	}
	proven(g, 0, 1, 2, 3)
	planOf(g, 1, 2, 3) // 有了成功记录：清掉放量标记
	proven(g, 1, 1, 2, 3)
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 0.01) {
		t.Fatalf("掉出名单再回来要重新放量：%+v", e)
	}
}

// 小流量线路：最低一档也要保证每小时有 ProbePerHour 次真实请求，不然一天都攒不够 5 次成功
func TestProbeFloorOnQuietLane(t *testing.T) {
	g, _, _ := newGuard(t)
	proven(g, 1, 1, 2, 3)
	g.SetLaneRates(map[alloc.Lane]float64{{GroupID: 1, Model: "m"}: 20}) // 每小时 20 次：2 次 = 10%
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 0.1) {
		t.Fatalf("每小时 20 次的线路，最低一档应抬到 10%%：%+v", e)
	}
	g.SetLaneRates(map[alloc.Lane]float64{{GroupID: 1, Model: "m"}: 2}) // 保底不超过它的基准份额
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("保底份额超过基准份额时就不再压：%+v", e)
	}
}

// 落库和恢复：暂停到几点、恢复期第几档、攒了几次成功都原样回来
func TestExportImportRoundTrip(t *testing.T) {
	g, now, _ := newGuard(t)
	proven(g, 1, 1, 2, 3)
	planOf(g, 1, 2, 3)
	*now = now.Add(3 * time.Minute)
	record(g, 1, 5, 0) // 升到第 2 档（5%）
	record(g, 1, 2, 0)
	record(g, 2, 0, 20) // 2 号暂停分配
	saved := g.Export()
	if len(saved) != 2 {
		t.Fatalf("应该存 2 个（放量中的 1 号、暂停中的 2 号），正常的 3 号不存：%+v", saved)
	}

	h, now2, _ := newGuard(t)
	*now2 = *now
	if n := h.Import(saved); n != 2 {
		t.Fatalf("装回 2 个：%d", n)
	}
	proven(h, 1, 1, 2, 3)
	p := planOf(h, 1, 2, 3)
	if e := entry(p, 1); !near(e.Cap, 0.05) {
		t.Fatalf("重启后 1 号应接着在第 2 档：%+v", e)
	}
	if e := entry(p, 2); e.Gate != alloc.Block {
		t.Fatalf("重启后 2 号应接着暂停分配：%+v", e)
	}
	if !h.Avoiding(2, "M") {
		t.Fatal("粘性会话也要知道 2 号在暂停")
	}
	h.ResetAccount(2)
	if h.Avoiding(2, "M") {
		t.Fatal("换了地址或 Key：状态清掉")
	}
}

// 放量开始了、还没真收到请求：状态要记下开始的时间，后台清理不能把它删掉重来
func TestNewcomerWithoutRequestsSurvivesSweep(t *testing.T) {
	g, now, _ := newGuard(t)
	proven(g, 1, 1, 2, 3)
	planOf(g, 1, 2, 3)
	if x := g.Export(); len(x) != 1 || x[0].LastSeen.IsZero() {
		t.Fatalf("开始放量时记下时间：%+v", x)
	}
	*now = now.Add(3 * time.Minute)
	g.sweep()
	record(g, 1, 5, 0)
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 0.05) {
		t.Fatalf("清理以后照样接着放量（攒够 5 次成功升到第 2 档）：%+v", e)
	}
}
