//go:build unit

package runtime

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// 份额上限：账号的失败率和同线路其他账号比，高出「死区」才压；
// 压到 基准份额 ×（1 − 高出的部分），最低保留 min(基准份额, 1%)。

func TestCapNeedsSamples(t *testing.T) {
	g, _, evs := newGuard(t)
	record(g, 1, 0, 3) // 才 3 次，不到 5 次：不判断
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) || len(*evs) != 0 {
		t.Fatalf("样本不够不该压：%+v %+v", e, *evs)
	}
}

func TestCapFollowsFailureRateAboveOthers(t *testing.T) {
	g, _, _ := newGuard(t)
	record(g, 1, 0, 3)
	record(g, 1, 4, 1) // 8 次里失败 4 次（50%），同线路其他账号没问题 → 上限 = 1/3 × (1 − 0.5)
	p := planOf(g, 1, 2, 3)
	if e := entry(p, 1); !near(e.Cap, 1.0/6) {
		t.Fatalf("份额上限应是基准份额的一半：%+v", e)
	}
	if !near(p.Share(1), 1.0/6) || !near(p.Share(2), 5.0/12) {
		t.Fatalf("让出来的份额分给其他账号：%+v", p.Entries)
	}
}

func TestDeadZoneIgnoresOccasionalFailure(t *testing.T) {
	g, _, _ := newGuard(t)
	record(g, 1, 11, 1) // 12 次里偶发 1 次失败（8.3%），不到死区 10 个百分点
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("偶发失败不该动：%+v", e)
	}
}

func TestNoCapWhenEveryoneIsEquallyBad(t *testing.T) {
	g, _, _ := newGuard(t)
	for id := int64(1); id <= 3; id++ {
		record(g, id, 4, 4) // 三个账号失败率都是 50%：谁也不比别人差
	}
	p := planOf(g, 1, 2, 3)
	for id := int64(1); id <= 3; id++ {
		if e := entry(p, id); !near(e.Cap, 1) || e.Gate != alloc.Open {
			t.Fatalf("整体抖动不该压任何账号：%+v", p.Entries)
		}
	}
}

func TestFloorIsOnePercent(t *testing.T) {
	g, _, _ := newGuard(t)
	record(g, 1, 0, 5) // 5 次全失败：压到最低
	p := planOf(g, 1, 2, 3)
	if e := entry(p, 1); e.Gate != alloc.Open || !near(e.Cap, 0.01) || !near(p.Share(1), 0.01) {
		t.Fatalf("下限是 1%%：%+v", e)
	}
	if !near(p.Share(2), 0.495) || !near(p.Share(3), 0.495) {
		t.Fatalf("其余的分给别的账号：%+v", p.Entries)
	}
}

func TestSmallShareIsNotPushedDown(t *testing.T) {
	g, _, _ := newGuard(t)
	// 账号 1 的基准份额本来就不到 1%：下限取 min(基准份额, 1%)，不再往下扣，它还能有流量被观察到
	rules := []alloc.BaseRule{{GroupID: 1, AccountID: 1, Weight: 0.01}}
	record(g, 1, 0, 5)
	p := planWith(g, rules, 1, 2, 3)
	if e := entry(p, 1); !near(e.Cap, 1) || !near(p.Share(1), 0.01/2.01) {
		t.Fatalf("小份额不该被压：%+v", e)
	}
}

func TestKeepsTwoAccountsAndNeverEmptiesLane(t *testing.T) {
	g, _, _ := newGuard(t)
	record(g, 1, 0, 10)
	record(g, 2, 2, 10) // 2 的失败率比 1 低
	// 3 个账号里 2 个到了暂停线：正常的只剩 1 个，要保留 2 个 → 把失败率低的 2 放回来（只压到最低，不暂停）
	p := planOf(g, 1, 2, 3)
	if entry(p, 1).Gate != alloc.Block || entry(p, 2).Gate != alloc.Open || !near(entry(p, 2).Cap, 0.01) || !near(p.Share(3), 0.99) {
		t.Fatalf("保留两个账号：%+v", p.Entries)
	}
	// 两个账号的线路：都有问题，谁也不比谁差，不调整
	p = planOf(g, 1, 2)
	if entry(p, 1).Gate != alloc.Open || entry(p, 2).Gate != alloc.Open || !near(entry(p, 1).Cap, 1) || p.Mode != alloc.Serving {
		t.Fatalf("两个账号的线路不暂停：%+v", p.Entries)
	}
	// 只有一个账号：不动
	p = planOf(g, 1)
	if entry(p, 1).Gate != alloc.Open || !near(p.Share(1), 1) {
		t.Fatalf("只有一个账号时不暂停：%+v", p.Entries)
	}
}
