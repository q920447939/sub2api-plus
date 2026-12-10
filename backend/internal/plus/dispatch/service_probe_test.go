//go:build unit

package dispatch

import (
	"context"
	"strings"
	"testing"
	"time"
)

// probeRuns 只覆盖入队，其余方法被调到会 panic（说明测试漏了依赖）
type probeRuns struct {
	RunStore
	batch []Run
	one   []string
}

func (f *probeRuns) EnqueueBatch(_ context.Context, runs []Run) ([]int64, error) {
	f.batch = append(f.batch, runs...)
	ids := make([]int64, len(runs))
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	return ids, nil
}

func (f *probeRuns) Enqueue(_ context.Context, r Run) (int64, bool, error) {
	f.one = append(f.one, r.Model)
	return 1, true, nil
}

type noAudit struct{ AuditStore }

func (noAudit) AddAudit(context.Context, AuditEntry) error  { return nil }
func (noAudit) OperatorEmail(context.Context, int64) string { return "" }

func probeService(det *Detection, runs RunStore) *Service {
	now := time.Now()
	return &Service{
		Config:   restoreConfig{},
		Snap:     &Snapshotter{last: &Snapshot{At: now, Catalog: testCatalog(), Traffic: testTraffic(now)}},
		Detect:   &DetectionLoader{last: det, at: now},
		Rules:    &restoreRules{},
		Registry: NewRegistry(),
		Policy:   NewPolicy(nil, NewLaneCooldown()),
		Sched:    &Scheduler{Runs: runs},
		AuditDB:  noAudit{},
	}
}

func probeDet() *Detection {
	det := &Detection{Items: []Item{{ID: 1, Name: "糖果题", Type: "graded", Enabled: true}}, runs: map[string][]Run{}, reg: NewRegistry()}
	return det
}

// 新账号没有流量、也没测过：模型映射里声明的模型也要列出来，才能手动检测
func TestProbeSheetNewAccountListsDeclared(t *testing.T) {
	s := probeService(probeDet(), &probeRuns{})
	v, err := s.ProbeSheet(context.Background(), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Models) != 0 {
		t.Fatalf("还没测过，不该有结果：%+v", v.Models)
	}
	if len(v.Untested) != 2 || v.Untested[0].Model != "a" || v.Untested[1].Model != "b" {
		t.Fatalf("应当列出声明的 a、b：%+v", v.Untested)
	}
	for _, m := range v.Untested {
		if m.Source != "declared" || !m.Supports {
			t.Fatalf("来源应为 declared、账号声明支持：%+v", m)
		}
	}
	if !v.Direct {
		t.Fatal("API Key 账号应当能直连检测")
	}
	if len(v.Declared) != 2 || len(v.Planned) != 0 {
		t.Fatalf("declared/planned 不对：%+v %+v", v.Declared, v.Planned)
	}
}

// 手动测过的自由模型（账号没声明）也要出现在结果里，并且能给出结论（这里没有检测器，结论为 nil 也算列出）
func TestProbeSheetShowsFreeTestedModel(t *testing.T) {
	det := probeDet()
	det.runs[runKeyOf(1, "k10", "free-model")] = []Run{{ID: 9, Model: "free-model", Outcome: "pass"}}
	s := probeService(det, &probeRuns{})
	v, err := s.ProbeSheet(context.Background(), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range v.Models {
		if m.Model == "free-model" {
			found = true
			if len(m.Runs) != 1 {
				t.Fatalf("自由模型应当带上运行记录：%+v", m)
			}
		}
	}
	if !found {
		t.Fatalf("手动测过的自由模型要列出来：%+v", v.Models)
	}
}

// 不能直连的账号：明确返回原因，不入队
func TestRetestBlockedWhenNotDirect(t *testing.T) {
	runs := &probeRuns{}
	s := probeService(probeDet(), runs)
	s.Snap.last.Catalog.Accounts[10].Direct = false
	s.Snap.last.Catalog.Accounts[10].DirectWhy = "走代理，不能账号直连"
	res, err := s.Retest(context.Background(), 10, 1, []string{"a"}, 1, false, Actor{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Blocked || !strings.Contains(res.DirectWhy, "代理") || len(runs.one) != 0 || len(runs.batch) != 0 {
		t.Fatalf("非直连账号不该入队：%+v %+v %+v", res, runs.one, runs.batch)
	}
}

// repeat > 1 走批量：单事务、批内允许重复
func TestRetestBatchRepeat(t *testing.T) {
	runs := &probeRuns{}
	s := probeService(probeDet(), runs)
	res, err := s.Retest(context.Background(), 10, 1, []string{"a", " b "}, 3, false, Actor{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 6 || len(runs.batch) != 6 || len(runs.one) != 0 {
		t.Fatalf("两个模型各 3 次应当批量入队 6 条：%+v %+v", res, runs.batch)
	}
	if runs.batch[0].Model != "a" || runs.batch[5].Model != "b" || runs.batch[3].Model != "b" {
		t.Fatalf("模型名应当 trim 并保持顺序（每个模型连续 3 次）：%+v", runs.batch)
	}
}

// only_untested：只测没测过的
func TestRetestOnlyUntested(t *testing.T) {
	det := probeDet()
	det.runs[runKeyOf(1, "k10", "a")] = []Run{{ID: 1, Model: "a"}}
	runs := &probeRuns{}
	s := probeService(det, runs)
	res, err := s.Retest(context.Background(), 10, 1, nil, 1, true, Actor{ID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Queued != 1 || len(runs.one) != 1 || runs.one[0] != "b" {
		t.Fatalf("只该测没测过的 b：%+v %+v", res, runs.one)
	}
}

// 校验：模型名太长、一次太多都要拒绝
func TestRetestValidation(t *testing.T) {
	s := probeService(probeDet(), &probeRuns{})
	if _, err := s.Retest(context.Background(), 10, 1, []string{strings.Repeat("x", 129)}, 1, false, Actor{ID: 1}); err == nil {
		t.Fatal("超长模型名应当拒绝")
	}
	models := make([]string, 0, 21)
	for i := 0; i < 21; i++ {
		models = append(models, "m"+itoa(int64(i)))
	}
	if _, err := s.Retest(context.Background(), 10, 1, models, 1, false, Actor{ID: 1}); err == nil {
		t.Fatal("一次超过 20 个模型应当拒绝")
	}
}
