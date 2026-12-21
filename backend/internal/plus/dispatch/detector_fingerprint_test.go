//go:build unit

package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

func TestFingerprintSpecAndNormalizeItem(t *testing.T) {
	d := &FingerprintDetector{}
	if !d.Spec().HasAliases {
		t.Fatal("FingerprintDetector.Spec().HasAliases 应为 true")
	}

	params, rule, err := d.NormalizeItem(
		json.RawMessage(`{"aliases":["  gpt-6.2-sol : gpt-6-astra , gpt-6.2  ","","  model-a | model-b  "]}`),
		json.RawMessage(`{"window":10,"bad_min":3,"min_confidence":75,"min_valid":3}`),
	)
	if err != nil {
		t.Fatalf("合法 aliases 不应报错: %v", err)
	}
	var gotP FingerprintParams
	if err := json.Unmarshal(params, &gotP); err != nil {
		t.Fatal(err)
	}
	if len(gotP.Aliases) != 2 || gotP.Aliases[0] != "gpt-6.2-sol: gpt-6-astra, gpt-6.2" || gotP.Aliases[1] != "model-a | model-b" {
		t.Fatalf("NormalizeItem 未正确清洗并保留 aliases: %+v", gotP.Aliases)
	}
	var gotR FingerprintRule
	if err := json.Unmarshal(rule, &gotR); err != nil || gotR.MinConfidence != 75 {
		t.Fatalf("rule 规范化错误: %+v err=%v", gotR, err)
	}

	// 非法别名格式必须返回 ErrInvalid
	badInputs := []string{
		`{"aliases":["missing-separator"]}`,
		`{"aliases":["gpt-6.2-sol:"]}`,
		`{"aliases":[":gpt-6-astra"]}`,
		`{"aliases":["a | "]}`,
		`{"aliases":["| b"]}`,
		`{"aliases":["only-one |"]}`,
	}
	for _, raw := range badInputs {
		if _, _, err := d.NormalizeItem(json.RawMessage(raw), nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("输入 %s 应返回 ErrInvalid，实际: %v", raw, err)
		}
	}
}

func TestFingerprintPlannerCoverAndSupportsItemAliases(t *testing.T) {
	lib := &FingerprintLibrary{
		models: map[string]string{
			normalizeModel("gpt-6-astra"): "gpt-6-astra",
		},
	}
	d := &FingerprintDetector{Library: lib}
	reg := NewRegistry(d)
	planner := Planner{Registry: reg}

	// 参考库没有 gpt-6.2-sol 和 custom-x
	if ok, why := d.Supports(context.Background(), "openai", "gpt-6.2-sol"); ok || !strings.Contains(why, "gpt-6.2-sol") {
		t.Fatalf("无等价组时 Supports 应拒绝 gpt-6.2-sol: ok=%v why=%q", ok, why)
	}

	cat := &Catalog{
		Accounts: map[int64]*CatAccount{
			10: {
				ID: 10, Name: "acc10", Platform: "openai", Type: "apikey",
				Status: "active", Schedulable: true, Direct: true, CredKey: "k10",
				Models: []string{"gpt-6.2-sol", "custom-x", "unlisted"},
				creds:  map[string]any{"model_mapping": map[string]any{"gpt-6.2-sol": "gpt-6.2-sol", "custom-x": "custom-x", "unlisted": "unlisted"}},
				memo:   &sync.Map{},
			},
		},
		Groups:   map[int64]*CatGroup{1: {ID: 1, Name: "g1", Platform: "openai", Status: "active", Accounts: []int64{10}}},
		GroupIDs: []int64{1},
	}
	plan := Plan{ID: 1, ItemID: 1, Platform: "openai", Models: []string{"gpt-6.2-sol", "custom-x", "unlisted"}, Enabled: true}
	item := Item{
		ID:      1,
		Type:    "fingerprint",
		Enabled: true,
		Params:  mustJSON(FingerprintParams{Aliases: []string{"gpt-6.2-sol: gpt-6-astra, gpt-6.2", "custom-x | gpt-6-astra"}}),
	}

	rows := planner.Cover(context.Background(), plan, item, cat)
	byModel := map[string]CoverRow{}
	for _, r := range rows {
		byModel[r.Model] = r
	}
	if !byModel["gpt-6.2-sol"].OK || !byModel["custom-x"].OK {
		t.Fatalf("定向与双向等价组目标在参考库时 Planner.Cover 应允许覆盖: %+v", byModel)
	}
	if byModel["unlisted"].OK || !strings.Contains(byModel["unlisted"].Why, "指纹参考库没有收录") {
		t.Fatalf("既不在库也不在等价组的模型应被拒绝: %+v", byModel["unlisted"])
	}
}

func TestFingerprintDynamicClassifyDescribeAndFloat64(t *testing.T) {
	lib := &FingerprintLibrary{
		models: map[string]string{
			normalizeModel("gpt-6-astra"): "gpt-6-astra",
		},
	}
	d := &FingerprintDetector{Library: lib}
	reg := NewRegistry(d)

	// 1. 校验 float64FromAny 兼容 int / int64 / float32 / float64 / json.Number
	for _, tc := range []struct {
		in   any
		want float64
		ok   bool
	}{
		{float64(87.5), 87.5, true},
		{float32(82.0), 82.0, true},
		{int(90), 90.0, true},
		{int64(95), 95.0, true},
		{json.Number("88.4"), 88.4, true},
		{"88", 0, false},
		{nil, 0, false},
	} {
		got, ok := float64FromAny(tc.in)
		if ok != tc.ok || (ok && !near(got, tc.want)) {
			t.Fatalf("float64FromAny(%T %v) = (%v, %v), want (%v, %v)", tc.in, tc.in, got, ok, tc.want, tc.ok)
		}
	}

	// 2. 无别名时，历史 OutcomeSkipped 保持 OutcomeSkipped；有别名时动态翻转为 OutcomePass 并改写 Describe
	baseItem := Item{
		Type:   "fingerprint",
		Rule:   json.RawMessage(`{"window":10,"bad_min":3,"min_confidence":60,"min_valid":3}`),
		Params: json.RawMessage(`{}`),
	}
	skippedRun := Run{
		ID:      1,
		Outcome: OutcomeSkipped,
		Detail: map[string]any{
			"declared":   "gpt-6.2-sol",
			"prediction": "gpt-6-astra",
			"confidence": json.Number("88"),
			"match":      false,
		},
	}
	if got := d.Classify(baseItem, skippedRun); got != OutcomeSkipped {
		t.Fatalf("无别名时 OutcomeSkipped 应保持 skipped，实际 %s", got)
	}

	aliasItem := Item{
		Type:   "fingerprint",
		Rule:   json.RawMessage(`{"window":10,"bad_min":3,"min_confidence":60,"min_valid":3}`),
		Params: mustJSON(FingerprintParams{Aliases: []string{"gpt-6.2-sol: gpt-6-astra, gpt-6.2"}}),
	}
	settled := settle(reg, aliasItem, skippedRun, Ignore{})
	if settled.Outcome != OutcomePass {
		t.Fatalf("配置定向别名后历史 skipped 应动态重算为 pass，实际 %+v", settled)
	}
	if settled.Summary != "声称 gpt-6.2-sol，识别为预期模型 gpt-6-astra（置信 88%）" {
		t.Fatalf("Describe 等价匹配文案不符: %q", settled.Summary)
	}

	// 3. 原先判 fail 的历史记录配置双向等价组后同样动态翻转为 pass（置信度为 int 时也正确显示）
	failRun := Run{
		ID:      2,
		Outcome: OutcomeFail,
		Detail: map[string]any{
			"declared":   "model-a",
			"prediction": "model-b",
			"confidence": 91,
			"match":      false,
		},
	}
	biItem := Item{
		Type:   "fingerprint",
		Rule:   json.RawMessage(`{"window":10,"bad_min":3,"min_confidence":60,"min_valid":3}`),
		Params: mustJSON(FingerprintParams{Aliases: []string{"model-a | model-b"}}),
	}
	settledBi := settle(reg, biItem, failRun, Ignore{})
	if settledBi.Outcome != OutcomePass {
		t.Fatalf("配置双向等价组后历史 fail 应动态翻转为 pass，实际 %+v", settledBi)
	}
	if settledBi.Summary != "声称 model-a，识别为预期模型 model-b（置信 91%）" {
		t.Fatalf("Describe 整数置信度与等价文案不符: %q", settledBi.Summary)
	}
	// 反向声称 model-b 识别为 model-a 也应通过
	revRun := Run{
		ID:      3,
		Outcome: OutcomeFail,
		Detail: map[string]any{
			"declared":   "model-b",
			"prediction": "model-a",
			"confidence": 91,
			"match":      false,
		},
	}
	if got := d.Classify(biItem, revRun); got != OutcomePass {
		t.Fatalf("双向等价组反向也应判 pass，实际 %s", got)
	}
	// 定向映射不能反向（声称 gpt-6-astra 识别为 gpt-6.2-sol 不应通过）
	dirRev := Run{
		ID:      4,
		Outcome: OutcomeFail,
		Detail: map[string]any{
			"declared":   "gpt-6-astra",
			"prediction": "gpt-6.2-sol",
			"confidence": 91.0,
			"match":      false,
		},
	}
	if got := d.Classify(aliasItem, dirRev); got != OutcomeFail {
		t.Fatalf("定向映射反向不应通过，实际 %s", got)
	}

	// 4. 别名目标在库中、但实际识别成完全不相关模型时，skipped 重算为 fail
	mismatchSkipped := Run{
		ID:      5,
		Outcome: OutcomeSkipped,
		Detail: map[string]any{
			"declared":   "gpt-6.2-sol",
			"prediction": "claude-opus-4-5",
			"confidence": 93.0,
			"match":      false,
		},
	}
	if got := d.Classify(aliasItem, mismatchSkipped); got != OutcomeFail {
		t.Fatalf("别名目标在库且预测不匹配时应重算为 fail，实际 %s", got)
	}

	// 5. 原模原样一致时 Describe 保持原文案
	exactMsg := d.Describe(OutcomePass, map[string]any{
		"declared":   "gpt-6-astra",
		"prediction": "gpt-6-astra",
		"confidence": int64(94),
	})
	if exactMsg != "识别为 gpt-6-astra（置信 94%），和声称的一致" {
		t.Fatalf("完全一致的 Describe 文案改变: %q", exactMsg)
	}
}

type probeIsolationSetup struct {
	SetupStore
	items []Item
	plans []Plan
}

func (s probeIsolationSetup) ListItems(context.Context) ([]Item, error) { return s.items, nil }
func (s probeIsolationSetup) ListPlans(context.Context) ([]Plan, error) { return s.plans, nil }

type probeIsolationRuns struct {
	RunStore
	enqueued []Run
	finished map[int64]ExecResult
}

func (r *probeIsolationRuns) Enqueue(_ context.Context, run Run) (int64, bool, error) {
	r.enqueued = append(r.enqueued, run)
	return int64(len(r.enqueued)), true, nil
}

func (r *probeIsolationRuns) FinishRun(_ context.Context, id int64, res ExecResult, _ int) error {
	if r.finished == nil {
		r.finished = map[int64]ExecResult{}
	}
	r.finished[id] = res
	return nil
}

type probeIsolationCatalog struct {
	CatalogSource
	cat *Catalog
}

func (c probeIsolationCatalog) LoadCatalog(context.Context) (*Catalog, error) { return c.cat, nil }
func (c probeIsolationCatalog) Credential(_ context.Context, id int64) (Credential, error) {
	a := c.cat.Accounts[id]
	if a == nil {
		return Credential{}, ErrNotFound
	}
	return Credential{
		Platform: a.Platform, Type: a.Type,
		BaseURL: "https://relay.example.com", APIKey: "sk-probe-test",
		Credentials: a.creds,
	}, nil
}

type stubCompleter struct {
	reply string
	err   error
}

func (c stubCompleter) Complete(context.Context, Target, string, int) (Completion, error) {
	if c.err != nil {
		return Completion{}, c.err
	}
	return Completion{Text: c.reply}, nil
}

// R5：主动探测（定时展开 + 执行失败/报错）绝不能修改 GateLayer 状态、Guard 状态或权重规则
func TestActiveProbingNeverMutatesGateOrWeights(t *testing.T) {
	now := time.Now()
	cat := testCatalog()
	item := Item{
		ID: 1, Name: "graded-check", Type: "graded", Enabled: true,
		Params: json.RawMessage(`{"prompt":"say ok","answers":["ok"]}`),
		Rule:   json.RawMessage(`{"window":5,"bad_below":3,"min_valid":1}`),
	}
	plan := Plan{ID: 1, ItemID: 1, Platform: "anthropic", Models: []string{"a"}, TimeoutSeconds: 10, Enabled: true}
	setup := probeIsolationSetup{items: []Item{item}, plans: []Plan{plan}}
	runs := &probeIsolationRuns{}
	reg := NewRegistry(GradedDetector{LLM: stubCompleter{reply: "totally wrong"}})

	gate := NewAccountGate()
	gate.now = func() time.Time { return now }
	gate.Set([]GateState{{AccountID: 10, Kind: GateKindBalance, State: GateStateOK, ObservedAt: now}})
	guard := runtime.New()
	rules := &restoreRules{rules: []Rule{{AccountID: 10, GroupID: 1, Model: "a", Weight: 2.5, Source: SourceManual}}}
	snap := &Snapshotter{
		Catalog: probeIsolationCatalog{cat: cat},
		last:    &Snapshot{At: now, Catalog: cat, Traffic: testTraffic(now)},
	}

	exec := &Executor{
		Runs:     runs,
		Setup:    setup,
		Registry: reg,
		Channel:  DirectChannel{Catalog: probeIsolationCatalog{cat: cat}},
	}
	sched := &Scheduler{
		Setup:   setup,
		Runs:    runs,
		Planner: Planner{Registry: reg},
		Snap:    snap,
		Exec:    exec,
	}

	// 1. 计划入队 + 执行失败（OutcomeFail）
	n, err := sched.EnqueuePlans(context.Background(), []Plan{plan}, "cron", nil)
	if err != nil || n != 2 {
		t.Fatalf("应展开 2 个账号入队，got n=%d err=%v", n, err)
	}
	pid := plan.ID
	exec.Execute(context.Background(), Run{ID: 1, PlanID: &pid, ItemID: 1, AccountID: 10, Platform: "anthropic", Model: "a"})
	if runs.finished[1].Outcome != OutcomeFail {
		t.Fatalf("期望主动检测记录为 fail，实际 %+v", runs.finished[1])
	}

	// 2. 即使检测请求报错（如 HTTP 401/402/500），也不得触发 GateLayer / Guard / Weights 变更
	regErr := NewRegistry(GradedDetector{LLM: stubCompleter{err: errors.New("账号上游返回 HTTP 402：insufficient balance")}})
	exec.Registry = regErr
	exec.Execute(context.Background(), Run{ID: 2, PlanID: &pid, ItemID: 1, AccountID: 10, Platform: "anthropic", Model: "a"})
	if runs.finished[2].Outcome != OutcomeError {
		t.Fatalf("期望主动检测报错记录为 error，实际 %+v", runs.finished[2])
	}

	states := gate.States()
	if len(states) != 1 || states[10].State != GateStateOK {
		t.Fatalf("主动探测不得改变 GateLayer 状态: %+v", states)
	}
	if len(guard.Snapshot()) != 0 {
		t.Fatalf("主动探测不得写入 runtime.Guard: %+v", guard.Snapshot())
	}
	if len(rules.rules) != 1 || rules.rules[0].Weight != 2.5 || len(rules.applied) != 0 {
		t.Fatalf("主动探测不得改变权重规则: %+v applied=%+v", rules.rules, rules.applied)
	}
}
