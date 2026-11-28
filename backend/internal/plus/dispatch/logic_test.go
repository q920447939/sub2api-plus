//go:build unit

package dispatch

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
)

// ---------- 测试数据：分组 1 里账号 10、11；10 有模型 a、b，11 只有 a ----------

func testCatalog() *Catalog {
	mk := func(id int64, models ...string) *CatAccount {
		mm := map[string]any{}
		for _, m := range models {
			mm[m] = m
		}
		return &CatAccount{ID: id, Name: "acc" + itoa(id), Platform: "anthropic", Type: "apikey", Status: "active", Schedulable: true,
			Groups: []int64{1}, creds: map[string]any{"model_mapping": mm}, memo: &sync.Map{}, Models: models, CredKey: "k" + itoa(id)}
	}
	cat := &Catalog{Accounts: map[int64]*CatAccount{10: mk(10, "a", "b"), 11: mk(11, "a")},
		Groups: map[int64]*CatGroup{1: {ID: 1, Name: "g", Platform: "anthropic", Accounts: []int64{10, 11}}}, GroupIDs: []int64{1}}
	return cat
}

func testTraffic(now time.Time, rows ...TRow) *TrafficSet {
	b := now.Truncate(time.Hour).Unix()
	for i := range rows {
		if rows[i].Bucket == 0 {
			rows[i].Bucket = b
		}
	}
	return NewTrafficSet(now, rows)
}

func row(acc int64, model string, n int64) TRow {
	return TRow{TKey: TKey{Group: 1, Account: acc, Model: model}, Agg: Agg{Requests: n}}
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.6 }

func TestGroupViewFromAllocation(t *testing.T) {
	now := time.Now()
	// 线路 a（100 次）：10、11 都没设 → 均分；线路 b（100 次）：只有 10 能跑
	// 预计来自分配表本身，不再沿用近 24 小时 60:40 的实际占比
	l := NewLanes(testCatalog(), testTraffic(now, row(10, "a", 60), row(11, "a", 40), row(10, "b", 100)), nil)
	v := l.GroupView(10, "", 1, nil)
	if !near(v.Pct, 75) || !near(v.Locked, 50) || !near(v.Reach, 100) || len(v.Alone) != 1 || v.Alone[0] != "b" {
		t.Fatalf("%+v", v)
	}
	sum := 0.0
	for _, r := range v.Rows {
		sum += r.Pct
	}
	if !near(sum, 100) {
		t.Fatalf("rows must add up to 100: %v", v.Rows)
	}
}

func TestPauseKeepsOnlyLaneUnlessHard(t *testing.T) {
	now := time.Now()
	l := NewLanes(testCatalog(), testTraffic(now, row(10, "a", 60), row(11, "a", 40), row(10, "b", 100)), nil)
	zero := 0.0
	soft := setRules(nil, []RuleChange{{AccountID: 10, GroupID: 1, Weight: &zero}})
	v := l.GroupView(10, "", 1, soft)
	if !near(v.Pct, 50) || len(v.Kept) != 1 || len(v.Dead) != 0 {
		t.Fatalf("soft pause keeps lane b: %+v", v)
	}
	hard := setRules(nil, []RuleChange{{AccountID: 10, GroupID: 1, Weight: &zero, Hard: true}})
	v = l.GroupView(10, "", 1, hard)
	if !near(v.Pct, 0) || len(v.Dead) != 1 || v.Dead[0] != "b" {
		t.Fatalf("hard pause kills lane b: %+v", v)
	}
}

func TestSolveWeightHitsTargetShare(t *testing.T) {
	now := time.Now()
	l := NewLanes(testCatalog(), testTraffic(now, row(10, "a", 60), row(11, "a", 40)), nil)
	rules := l.solveWeight(nil, 10, "", 1, 20)
	v := l.GroupView(10, "", 1, rules)
	if !near(v.Pct, 20) {
		t.Fatalf("got %+v", v)
	}
	for _, r := range v.Rows {
		if r.ID == 11 && !near(r.Pct, 80) {
			t.Fatalf("receiver %+v", r)
		}
	}
}

func TestSolveWeightLeavesOtherAccountsAlone(t *testing.T) {
	// 调一个账号只改它自己的权重，同组别的账号的设置不动（切换前要按比例让出空间、连带改别人的规则）
	now := time.Now()
	l := NewLanes(testCatalog(), testTraffic(now, row(10, "a", 60), row(11, "a", 40)), nil)
	rules := l.solveWeight(nil, 11, "", 1, 50)
	before := exactRule(rules, 11, 1, "").Weight
	rules = l.solveWeight(rules, 10, "", 1, 80)
	if exactRule(rules, 11, 1, "").Weight != before {
		t.Fatalf("other account's weight must not change: %+v", rules)
	}
	if v := l.GroupView(10, "", 1, rules); !near(v.Pct, 80) {
		t.Fatalf("got %+v", v)
	}
}

func TestLegacyRecordsReadButCannotBeUndone(t *testing.T) {
	var rec Record
	raw := `{"groups":[{"group_id":1,"from":null,"to":{"share":0.4,"hard":false,"pct":40}}],"side":[]}`
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatal(err)
	}
	to := rec.Groups[0].To
	if to == nil || !to.Legacy || to.Weight != 0.4 || ruleText(to) != "权重 40%" {
		t.Fatalf("legacy state must still render: %+v", to)
	}
	if !rec.Legacy() {
		t.Fatal("legacy record must be recognised")
	}
	var fresh RuleState
	if err := json.Unmarshal([]byte(`{"weight":0,"hard":true}`), &fresh); err != nil || fresh.Legacy || ruleText(&fresh) != "暂停（全停）" {
		t.Fatalf("new state: %+v %v", fresh, err)
	}
}

// ---------- 检测结论 ----------

func runsOf(outcomes ...string) []Run {
	out := make([]Run, len(outcomes))
	for i, o := range outcomes {
		out[i] = Run{ID: int64(len(outcomes) - i), Outcome: o, Detail: map[string]any{"prediction": "x"}}
	}
	return out // 新 → 旧
}

func TestFingerprintVerdict(t *testing.T) {
	d := &FingerprintDetector{}
	item := Item{Rule: json.RawMessage(`{"window":10,"bad_min":3,"min_confidence":60,"min_valid":3}`)}
	if v := d.Judge(item, runsOf("fail", "pass", "fail", "low", "fail")); v.Level != LevelBad || v.Short != "像 x" {
		t.Fatalf("%+v", v)
	}
	if v := d.Judge(item, runsOf("fail", "pass", "pass", "pass")); v.Level != LevelOK || v.Bad != 1 {
		t.Fatalf("%+v", v)
	}
	if v := d.Judge(item, runsOf("pass", "low", "error")); v.Level != LevelFew {
		t.Fatalf("%+v", v)
	}
	// 被标为误报的不算
	if v := d.Judge(item, runsOf("ignored", "ignored", "ignored", "pass", "pass", "pass")); v.Level != LevelOK || !v.Ignored {
		t.Fatalf("%+v", v)
	}
}

func TestGradedVerdictScalesBeforeWindowFull(t *testing.T) {
	d := GradedDetector{}
	item := Item{Rule: json.RawMessage(`{"window":10,"bad_below":3,"min_valid":5}`)}
	if v := d.Judge(item, runsOf("pass", "pass", "pass", "pass", "pass")); v.Level != LevelOK {
		t.Fatalf("5/5 must pass: %+v", v)
	}
	if v := d.Judge(item, runsOf("fail", "fail", "fail", "fail", "pass")); v.Level != LevelBad {
		t.Fatalf("1/5 must fail: %+v", v)
	}
}

func TestFaultVerdict(t *testing.T) {
	rs := runsOf("error", "error", "error", "pass")
	rs[0].Error = "HTTP 404"
	if v := faultVerdict(&Verdict{Level: LevelFew}, rs, 3); v.Level != LevelFault {
		t.Fatalf("%+v", v)
	}
	if v := faultVerdict(&Verdict{Level: LevelBad}, rs, 3); v.Level != LevelBad {
		t.Fatal("bad must not be overwritten")
	}
}

func TestSettleIgnoresOnlyMarkedRuns(t *testing.T) {
	reg := NewRegistry(GradedDetector{})
	it := Item{Type: "graded"}
	ig := Ignore{UpToRun: 5}
	if r := settle(reg, it, Run{ID: 5, Outcome: OutcomeFail}, ig); r.Outcome != OutcomeIgnored {
		t.Fatal("marked fail must be ignored")
	}
	if r := settle(reg, it, Run{ID: 6, Outcome: OutcomeFail}, ig); r.Outcome != OutcomeFail {
		t.Fatal("new fail must count again")
	}
}

// ---------- 健康分 ----------

func TestHealthCurrentWidensWindow(t *testing.T) {
	now := time.Now()
	nb := now.Truncate(time.Hour).Unix()
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{1, 10, "a"}, Agg: Agg{Requests: 20}},
		{Bucket: nb - 3*3600, TKey: TKey{1, 10, "a"}, Agg: Agg{Requests: 40, Errors: 10}},
	})
	h := Health{Rules: channelstatus.DefaultRules()}
	c := h.Current(tr, TFilter{Account: 10})
	if c.Hours != 4 || c.Score == nil || c.Agg.Total() != 70 {
		t.Fatalf("%+v", c)
	}
	bars := h.Timeline(tr, TFilter{Account: 10}, GranHour, 24)
	if len(bars) != 24 || bars[23].N != 20 || bars[20].N != 50 {
		t.Fatalf("bars %+v", bars[20:])
	}
}

func TestCachedModelsReadsBundleHeader(t *testing.T) {
	bundle := []byte(`{"models":[{"id":"gemini-4-argon"},{"id":"claude-fable-5.2"}]}`)
	buf := make([]byte, 4, 4+len(bundle)+8)
	binary.LittleEndian.PutUint32(buf, uint32(len(bundle)))
	buf = append(append(buf, bundle...), []byte("detector")...)
	p := filepath.Join(t.TempDir(), "data.bin")
	if err := os.WriteFile(p, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	ms := cachedModels(p)
	if ms["claude-fable-5-2"] != "claude-fable-5.2" || ms["gemini-4-argon"] != "gemini-4-argon" || len(ms) != 2 {
		t.Fatalf("%v", ms)
	}
	if cachedModels(filepath.Join(t.TempDir(), "missing")) != nil {
		t.Fatal("missing file should be nil")
	}
}

// 「调用失败多」只看最近 6 小时，最近一个有请求的小时已经不失败了就不挂（真实情况：tk image 17 点那波 404 已恢复，标签却挂到第二天）
func TestFailModelOnlyRecentAndNotRecovered(t *testing.T) {
	now := time.Date(2026, 11, 14, 21, 30, 0, 0, time.UTC)
	nb := now.Truncate(time.Hour).Unix()
	acc := &CatAccount{ID: 10}
	row := func(hoursAgo int64, ok, errs int64) TRow {
		return TRow{Bucket: nb - hoursAgo*3600, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: ok, Errors: errs}}
	}
	st := func(rows ...TRow) *state {
		return &state{tr: NewTrafficSet(now, rows), health: Health{Rules: channelstatus.DefaultRules()}}
	}
	if f := st(row(4, 5, 60), row(1, 4, 6)).failModel(acc, "a"); f == nil || f.Failed != 66 || f.Total != 75 || f.Hours != failWindowHours {
		t.Fatalf("still failing: %+v", f)
	}
	if f := st(row(4, 5, 60), row(1, 4, 0)).failModel(acc, "a"); f != nil {
		t.Fatalf("recovered in the latest hour: %+v", f)
	}
	if f := st(row(10, 5, 60), row(1, 45, 5)).failModel(acc, "a"); f != nil { // 算上 10 小时前那波就是异常，只看 6 小时只是降级
		t.Fatalf("failures older than 6 hours do not count: %+v", f)
	}
}

// ---------- 切换到分配表的初始权重 ----------

func TestInitialRulesKeepEachLaneAsItWas(t *testing.T) {
	cat := testCatalog()
	// 12 支持 a、b；平时在线路 a 上排在后面接不到流量，但线路 b 只有它支持，它是主力
	cat.Accounts[12] = &CatAccount{ID: 12, Name: "acc12", Platform: "anthropic", Type: "apikey", Status: "active", Schedulable: true,
		Groups: []int64{1}, creds: map[string]any{"model_mapping": map[string]any{"a": "a", "c": "c"}}, memo: &sync.Map{}, Models: []string{"a", "c"}}
	cat.Groups[1].Accounts = []int64{10, 11, 12}
	traffic := laneTraffic{
		{1, "a"}: {10: 70, 11: 30},
		{1, "c"}: {12: 40},
	}
	rules := initialRules(cat, traffic, nil)

	now := time.Now()
	l := NewLanes(cat, testTraffic(now, row(10, "a", 70), row(11, "a", 30), row(12, "c", 40)), nil)
	want := map[laneKey]map[int64]float64{{1, "a"}: {10: 70, 11: 30, 12: 0}, {1, "c"}: {12: 100}}
	for k, accs := range want {
		sp := l.split(k.Group, k.Model, rules)
		for _, r := range sp.rows {
			if !near(r.Pct, accs[r.ID]) {
				t.Fatalf("lane %v: account %d got %.1f%% want %.1f%% (rules %+v)", k, r.ID, r.Pct, accs[r.ID], rules)
			}
		}
	}
	// 12 在两条线路上差别大：按模型分开写；10、11 只在一条线路上：合成一条「全部模型」
	for _, r := range rules {
		if r.Source != SourceMigrate || r.Pct == nil {
			t.Fatalf("migrated rules carry source and pct: %+v", r)
		}
		if (r.AccountID == 10 || r.AccountID == 11) && r.Model != "" {
			t.Fatalf("single-lane accounts collapse to an all-models rule: %+v", r)
		}
	}
	if r := exactRule(rules, 12, 1, "a"); r == nil || r.Weight != 0 {
		t.Fatalf("12 never served lane a: paused there (kept as fallback): %+v", rules)
	}
	if exactRule(rules, 12, 1, "c") != nil {
		t.Fatalf("weight 1 is the default and is not written: %+v", rules)
	}
}

func TestInitialRulesRespectManualSettings(t *testing.T) {
	cat := testCatalog()
	existing := []Rule{{AccountID: 10, GroupID: 1, Weight: 0, Source: SourceManual}}
	rules := initialRules(cat, laneTraffic{{1, "a"}: {10: 90, 11: 10}}, existing)
	if exactRule(rules, 10, 1, "") != nil {
		t.Fatalf("a manual setting must not be overwritten: %+v", rules)
	}
}
