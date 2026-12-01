//go:build unit

package dispatch

import (
	"math"
	"testing"
	"time"
)

// 自动权重：按客户等待时间和有效倍率打分，平均是 1

func evOf(attempts, ttftMs, tps, failsFinal float64) *evStats {
	ok := attempts - failsFinal
	return &evStats{attempts: attempts, ok: ok, final: failsFinal, ttftW: ok, ttftSum: ok * ttftMs,
		out: ok * 500, genMs: ok * 500 / tps * 1000, cacheRead: 0, cacheTotal: ok * 1000}
}

func weights(ws []AutoWeight) map[int64]float64 {
	m := map[int64]float64{}
	for _, w := range ws {
		m[w.AccountID] = w.Weight
	}
	return m
}

func approx(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

var lane1 = autoLane{GroupID: 1, Model: "m", Accounts: []int64{1, 2, 3}}

func TestAutoEqualAccountsGetOne(t *testing.T) {
	ev := map[evKey]*evStats{{1, "m"}: evOf(1000, 2000, 50, 10), {2, "m"}: evOf(1000, 2000, 50, 10), {3, "m"}: evOf(1000, 2000, 50, 10)}
	w := weights(computeAuto(lane1, ev, nil, nil, DefaultAutoConfig()))
	for id, v := range w {
		if !approx(v, 1, 1e-6) {
			t.Fatalf("表现一样的账号权重都是 1：%d → %v", id, v)
		}
	}
}

func TestAutoFasterGetsMore(t *testing.T) {
	ev := map[evKey]*evStats{{1, "m"}: evOf(1000, 1000, 50, 0), {2, "m"}: evOf(1000, 4000, 50, 0), {3, "m"}: evOf(1000, 2000, 50, 0)}
	cfg := DefaultAutoConfig()
	w := weights(computeAuto(lane1, ev, nil, nil, cfg))
	if !(w[1] > w[3] && w[3] > w[2]) {
		t.Fatalf("首字越快权重越高：%v", w)
	}
	if mean := (w[1] + w[2] + w[3]) / 3; !approx(mean, 1, 1e-3) {
		t.Fatalf("平均应是 1：%v", mean)
	}
	cfg.Strategy = StrategyQuality
	q := weights(computeAuto(lane1, ev, nil, nil, cfg))
	if !(q[1]/q[2] > w[1]/w[2]) {
		t.Fatalf("质量优先：快慢之间的差距要比均衡更大：均衡 %v，质量优先 %v", w, q)
	}
}

func TestAutoCheaperGetsMoreAndUnknownUsesMedian(t *testing.T) {
	ev := map[evKey]*evStats{{1, "m"}: evOf(1000, 2000, 50, 0), {2, "m"}: evOf(1000, 2000, 50, 0), {3, "m"}: evOf(1000, 2000, 50, 0)}
	rates := map[int64]autoRate{1: {0.05, RateMeasured}, 2: {0.1, RateDeclared}}
	out := computeAuto(lane1, ev, rates, nil, DefaultAutoConfig())
	w := weights(out)
	if !(w[1] > w[3] && w[3] >= w[2]-1e-9) {
		t.Fatalf("倍率越低权重越高，不知道倍率的按中位数：%v", w)
	}
	for _, x := range out {
		if x.AccountID == 3 && (x.Detail.RateSource != RateMedian || !approx(x.Detail.Rate, 0.075, 1e-9)) {
			t.Fatalf("3 号不知道倍率：按同线路已知的中位数 0.075：%+v", x.Detail)
		}
	}
	cfg := DefaultAutoConfig()
	cfg.Strategy = StrategyCost
	c := weights(computeAuto(lane1, ev, rates, nil, cfg))
	if !(c[1]/c[2] > w[1]/w[2]) {
		t.Fatalf("成本优先：便宜贵之间的差距要比均衡更大：均衡 %v，成本优先 %v", w, c)
	}
}

// 没有证据的账号（新账号）：各项靠到线路平均，权重约等于 1；放量由故障保护管
func TestAutoNoEvidenceIsAverage(t *testing.T) {
	ev := map[evKey]*evStats{{1, "m"}: evOf(1000, 2000, 50, 0), {2, "m"}: evOf(1000, 2000, 50, 0)}
	w := weights(computeAuto(lane1, ev, nil, nil, DefaultAutoConfig()))
	if !approx(w[3], 1, 0.02) {
		t.Fatalf("没有证据的账号约等于 1：%v", w)
	}
}

// 样本很少时不武断：2 次请求、首字 10 秒的账号不会被一下子打到很低
func TestAutoFewSamplesShrinkToLane(t *testing.T) {
	ev := map[evKey]*evStats{{1, "m"}: evOf(1000, 2000, 50, 0), {2, "m"}: evOf(1000, 2000, 50, 0), {3, "m"}: evOf(2, 10000, 50, 0)}
	w := weights(computeAuto(lane1, ev, nil, nil, DefaultAutoConfig()))
	if w[3] < 0.7 {
		t.Fatalf("2 次请求的证据不该把它压得很低：%v", w)
	}
}

// 客户看到报错的代价比换号救回大得多
func TestAutoFailuresCostWait(t *testing.T) {
	a := evOf(1000, 2000, 50, 0)
	b := evOf(1000, 2000, 50, 0)
	b.rescued = 100 // 10% 换号救回：每次多等 0.3 秒
	c := evOf(1000, 2000, 50, 100)
	ev := map[evKey]*evStats{{1, "m"}: a, {2, "m"}: b, {3, "m"}: c} // 3 号 10% 客户看到报错：每次多等 6 秒
	w := weights(computeAuto(lane1, ev, nil, nil, DefaultAutoConfig()))
	if !(w[1] > w[2] && w[2] > w[3]) {
		t.Fatalf("失败越伤客户权重越低：%v", w)
	}
}

// 每次重算最多变 MaxStep 倍；变化不到 5% 不动
func TestAutoSmoothing(t *testing.T) {
	ev := map[evKey]*evStats{{1, "m"}: evOf(1000, 500, 100, 0), {2, "m"}: evOf(1000, 4000, 20, 0), {3, "m"}: evOf(1000, 4000, 20, 0)}
	cfg := DefaultAutoConfig()
	free := weights(computeAuto(lane1, ev, nil, nil, cfg))
	if free[1] < 1.5 {
		t.Fatalf("测试前提：1 号这次算出来远高于 1：%v", free)
	}
	out := computeAuto(lane1, ev, nil, map[int64]float64{1: 1, 2: 1, 3: 1}, cfg)
	w := weights(out)
	if !approx(w[1], 1.5, 1e-9) {
		t.Fatalf("从 1 起最多升到 1.5：%v", w)
	}
	if !out[0].Detail.Smoothed || !approx(out[0].Detail.Target, free[1], 1e-3) {
		t.Fatalf("明细里写这次算出来的目标、标明被平滑过：%+v", out[0].Detail)
	}
	same := weights(computeAuto(lane1, ev, nil, map[int64]float64{1: free[1] * 1.02, 2: free[2], 3: free[3]}, cfg))
	if !approx(same[1], free[1]*1.02, 1e-3) {
		t.Fatalf("变化不到 5%% 不动：%v", same)
	}
}

// 证据：越近越重；凭证换过的账号只用换了以后的小时桶
func TestCollectEvidenceDecayAndCredChange(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 30, 0, 0, time.UTC)
	h := func(ago int) int64 { return now.Truncate(time.Hour).Add(-time.Duration(ago) * time.Hour).Unix() }
	rows := []TRow{
		{Bucket: h(0), TKey: TKey{Group: 1, Account: 1, Model: "m"}, Agg: Agg{Requests: 100}},
		{Bucket: h(12), TKey: TKey{Group: 2, Account: 1, Model: "m"}, Agg: Agg{Requests: 100}},
		{Bucket: h(30), TKey: TKey{Group: 1, Account: 1, Model: "m"}, Agg: Agg{Requests: 100}}, // 超过 24 小时
		{Bucket: h(5), TKey: TKey{Group: 1, Account: 2, Model: "m"}, Agg: Agg{Requests: 100}},
		{Bucket: h(1), TKey: TKey{Group: 1, Account: 2, Model: "m"}, Agg: Agg{Requests: 100, Errors: 10, Rescued: 4, Midstream: 1}},
	}
	tr := NewTrafficSet(now, rows)
	ev := collectEvidence(tr, now, map[int64]time.Time{2: now.Add(-3 * time.Hour)})
	a := ev[evKey{1, "m"}]
	if a == nil || !(a.ok > 100 && a.ok < 150) {
		t.Fatalf("1 号：两个分组合在一起，12 小时前的按半衰期打折，30 小时前的不算：%+v", a)
	}
	b := ev[evKey{2, "m"}]
	if b == nil || b.ok > 100 || !approx(b.rescued/b.mid, 4, 1e-9) || !approx(b.final/b.mid, 5, 1e-9) {
		t.Fatalf("2 号凭证 3 小时前换过：只算换了以后的；失败分成救回 4、中途断开 1、客户看到 5：%+v", b)
	}
}

// 没有首字和生成时间的线路（非流式）：按 10 秒底数算，零点几秒的失败折算不会被放大成很大的权重差
func TestAutoNoTimingUsesNominalWait(t *testing.T) {
	mk := func(final float64) *evStats { return &evStats{attempts: 100, ok: 100 - final, final: final} }
	ev := map[evKey]*evStats{{1, "m"}: mk(0), {2, "m"}: mk(0.05), {3, "m"}: mk(0)}
	out := computeAuto(lane1, ev, nil, nil, DefaultAutoConfig())
	w := weights(out)
	if w[1]/w[2] > 1.05 {
		t.Fatalf("100 次里多失败 0.05 次，权重差别应该很小：%v", w)
	}
	if out[0].Detail.BaseSec != nominalWait {
		t.Fatalf("明细里写明按 10 秒底数算：%+v", out[0].Detail)
	}
	ev[evKey{2, "m"}] = mk(20) // 20% 客户看到报错：每次多等 12 秒，明显该少分
	if w := weights(computeAuto(lane1, ev, nil, nil, DefaultAutoConfig())); !(w[2] < 0.8*w[1]) {
		t.Fatalf("失败很多时照样明显少分：%v", w)
	}
}

// 从初始基线搬来的极小权重：平滑从下限 0.05 起步
func TestAutoTinySeedStartsFromFloor(t *testing.T) {
	ev := map[evKey]*evStats{{1, "m"}: evOf(1000, 2000, 50, 0), {2, "m"}: evOf(1000, 2000, 50, 0), {3, "m"}: evOf(1000, 2000, 50, 0)}
	w := weights(computeAuto(lane1, ev, nil, map[int64]float64{1: 0.0013, 2: 1, 3: 1}, DefaultAutoConfig()))
	if !approx(w[1], 0.075, 1e-6) {
		t.Fatalf("0.0013 应该从 0.05 起步、这一轮升到 0.075：%v", w)
	}
}
