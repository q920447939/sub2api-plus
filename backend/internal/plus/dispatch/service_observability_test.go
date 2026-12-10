//go:build unit

package dispatch

import (
	"context"
	"testing"
	"time"
)

// obsConfig 固定配置
type obsConfig struct{ cfg Config }

func (c obsConfig) LoadConfig(context.Context) (Config, int64, error) { return c.cfg, 1, nil }
func (c obsConfig) SaveConfig(context.Context, Config, int64) (int64, error) {
	return 2, nil
}

// obsRuns 只覆盖检测健康用到的队列 / 统计方法
type obsRuns struct {
	RunStore
	running, queued int
	oldest          time.Time
	stats           []RunStat
	last            map[string]time.Time
}

func (f *obsRuns) CountRunning(context.Context) (int, error) { return f.running, nil }
func (f *obsRuns) CountQueued(context.Context) (int, error)  { return f.queued, nil }
func (f *obsRuns) OldestQueued(context.Context) (time.Time, error) {
	return f.oldest, nil
}
func (f *obsRuns) RunStats(context.Context, time.Time) ([]RunStat, error) { return f.stats, nil }
func (f *obsRuns) LastRunAt(context.Context) (map[string]time.Time, error) {
	return f.last, nil
}

func obsService(now time.Time, cfg Config, det *Detection, runs RunStore, cat *Catalog, tr *TrafficSet) *Service {
	if cat == nil {
		cat = testCatalog()
	}
	if tr == nil {
		tr = testTraffic(now)
	}
	return &Service{
		Config:   obsConfig{cfg},
		Snap:     &Snapshotter{last: &Snapshot{At: now, Catalog: cat, Traffic: tr}},
		Detect:   &DetectionLoader{last: det, at: now},
		Rules:    &restoreRules{},
		Registry: NewRegistry(&GradedDetector{}),
		Runs:     runs,
		Policy:   NewPolicy(nil, NewLaneCooldown()),
	}
}

func obsDet(now time.Time) *Detection {
	return &Detection{
		Items: []Item{{ID: 1, Name: "糖果题", Type: "graded", Enabled: true}},
		Plans: []Plan{
			{ID: 7, ItemID: 1, Platform: "anthropic", Models: []string{"a"}, IntervalMinutes: 60, Enabled: true,
				NextRunAt: now.Add(-3 * time.Hour)}, // 超过一个间隔没跑 → 到期
			{ID: 8, ItemID: 1, Platform: "anthropic", Models: []string{"b"}, IntervalMinutes: 60, Enabled: true,
				NextRunAt: now.Add(5 * time.Minute)},
			{ID: 9, ItemID: 1, Platform: "openai", Models: []string{"a"}, IntervalMinutes: 60, Enabled: false,
				NextRunAt: now.Add(-9 * time.Hour)},
		},
		runs: map[string][]Run{
			// 账号 10 的 a 测过一次
			"1|k10|a": {{ItemID: 1, CredKey: "k10", Model: "a", Outcome: OutcomePass, QueuedAt: now.Add(-2 * time.Hour)}},
		},
		reg: NewRegistry(&GradedDetector{}),
	}
}

func TestDetectHealthQueuePlanAndCoverage(t *testing.T) {
	now := time.Now()
	cfg := DefaultConfig()
	cfg.Detect, cfg.Concurrency, cfg.FaultRuns = true, 4, 3
	det := obsDet(now)
	runs := &obsRuns{
		running: 2, queued: 5, oldest: now.Add(-90 * time.Second),
		stats: []RunStat{
			{ItemID: 1, AccountID: 10, Model: "a", Outcome: OutcomePass, N: 7},
			{ItemID: 1, AccountID: 10, Model: "a", Outcome: OutcomeError, N: 3},
		},
		last: map[string]time.Time{"1|k10|a": now.Add(-2 * time.Hour)},
	}
	s := obsService(now, cfg, det, runs, nil, nil)

	v, err := s.DetectHealth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !v.Enabled || v.Concurrency != 4 || v.Running != 2 || v.Queued != 5 {
		t.Fatalf("队列 / 配置不对：%+v", v)
	}
	if v.OldestWaitSec < 85 || v.OldestWaitSec > 95 {
		t.Fatalf("最老排队时长应约 90 秒：%d", v.OldestWaitSec)
	}
	if v.Plans.Enabled != 2 || len(v.Plans.Overdue) != 1 {
		t.Fatalf("启用 2 个计划、1 个到期：%+v", v.Plans)
	}
	if o := v.Plans.Overdue[0]; o.ID != 7 || o.ItemName != "糖果题" || o.LateSeconds < 3*3600-5 {
		t.Fatalf("到期的应当是计划 7、晚了约 3 小时：%+v", o)
	}
	// 覆盖：账号 10（声明的 a、b）+ 账号 11（a），只有 10 的 a 测过 → 1/3
	if v.Coverage.Tested != 1 || v.Coverage.Total != 3 {
		t.Fatalf("覆盖应为 1/3：%+v", v.Coverage)
	}
	if len(v.Items) != 1 || v.Items[0].Runs24h != 10 || v.Items[0].Faults24h != 3 {
		t.Fatalf("检测项运行统计不对：%+v", v.Items)
	}
	if v.Runs24h != 10 || v.Faults24h != 3 || !near(v.FaultRate*100, 30) {
		t.Fatalf("24 小时故障率应为 30%%：%+v", v)
	}
	if v.Items[0].LastRunAt == nil || v.Items[0].AgeSeconds < 2*3600-5 {
		t.Fatalf("最近运行应在 2 小时前：%+v", v.Items[0])
	}
}

// 零流量账号：每条线路都要写出「现在会不会分到、为什么不会」，和 Explain 同一份决策链
func TestSilenceExplainsGateAndZeroTraffic(t *testing.T) {
	now := time.Now()
	cfg := DefaultConfig()
	gate := NewAccountGate()
	gate.now = func() time.Time { return now }
	gate.Set([]GateState{{AccountID: 10, Kind: GateKindBalance, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll}})
	s := obsService(now, cfg, obsDet(now), &obsRuns{}, nil, nil)
	s.GateLayer = gate
	s.Policy = NewPolicy(nil, NewLaneCooldown(), gate)

	v, err := s.Silence(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if v.AccountID != 10 || len(v.Lanes) != 2 {
		t.Fatalf("账号 10 声明了 a、b 两条线路：%+v", v)
	}
	for _, lane := range v.Lanes {
		if lane.Requests24h != 0 || lane.LastTraffic != nil {
			t.Fatalf("没有流量：%+v", lane)
		}
		if lane.Reason == nil || lane.Reason.Code != ReasonBalanceEmpty {
			t.Fatalf("主导原因应为余额用完：%+v", lane)
		}
		if lane.Gate != "fallback" {
			t.Fatalf("默认 fallback 模式：%+v", lane)
		}
		switch lane.Model {
		case "a":
			// 账号 11 还能接：被闸门拦下的 10 份额为 0
			if lane.Share != 0 {
				t.Fatalf("线路 a 还有别的账号，闸门拦下时份额应为 0：%+v", lane)
			}
		case "b":
			// 线路上只有它：fallback 兜底，仍然接（页面要能看出「只剩兜底」）
			if lane.Share != 100 {
				t.Fatalf("线路 b 只有它兜底，份额应为 100：%+v", lane)
			}
		}
	}
}

// 有流量的线路显示最近一次流量和 24 小时请求数；账号停用时给出说明
func TestSilenceShowsTrafficAndNote(t *testing.T) {
	now := time.Now()
	cat := testCatalog()
	cat.Accounts[10].Schedulable = false // 调度关闭
	tr := testTraffic(now, row(10, "a", 12))
	s := obsService(now, DefaultConfig(), obsDet(now), &obsRuns{}, cat, tr)

	v, err := s.Silence(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if v.Note != "调度已关闭" {
		t.Fatalf("应说明调度已关闭：%q", v.Note)
	}
	var found bool
	for _, lane := range v.Lanes {
		if lane.Model != "a" {
			continue
		}
		found = true
		if lane.Requests24h != 12 || lane.LastTraffic == nil {
			t.Fatalf("线路 a 应有 12 次请求和最近流量时间：%+v", lane)
		}
		if lane.Gate != "block" || lane.Reason == nil || lane.Reason.Code != ReasonNotServing {
			t.Fatalf("停用账号应说明不可用：%+v", lane)
		}
	}
	if !found {
		t.Fatal("应当列出线路 a")
	}
}
