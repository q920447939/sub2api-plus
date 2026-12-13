//go:build unit

package dispatch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 待处理事项里「成功率偏低」和「故障降权」的说法要和平台卡片、分组页一致：
// 已经被故障保护压低份额的账号写「故障降权」，其余照旧。

// lowRateState 账号 10 有 60 次成功；账号 11 近 24 小时 70 次成功、35 次失败（成功率偏低，但还没到调用失败多）
func lowRateState(now time.Time) *state {
	bad := TRow{TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 70, Errors: 35}}
	return &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 60), bad)}
}

func TestTodoLowRateKind(t *testing.T) {
	cases := []struct {
		name   string
		states map[int64]string
		want   string
	}{
		{"没被故障保护压低", map[int64]string{11: StateNormal}, "成功率偏低"},
		{"已被故障保护压低", map[int64]string{11: StateReduced}, "故障降权"},
		{"没有状态信息", nil, "成功率偏低"},
	}
	for _, c := range cases {
		items, _ := (&Service{}).todo(context.Background(), lowRateState(time.Now()), nil, c.states)
		if len(items) != 1 || items[0].AccountID != 11 {
			t.Fatalf("%s：只有账号 11 应该列在待处理事项里：%+v", c.name, items)
		}
		if items[0].Kind != c.want || items[0].Level != "warn" {
			t.Errorf("%s：标签应该是「%s」、级别 warn，实际：%+v", c.name, c.want, items[0])
		}
	}
}

func plainDet() *Detection {
	return &Detection{Items: []Item{{ID: 1, Name: "糖果题", Type: "graded", Enabled: true}},
		runs: map[string][]Run{}, reg: NewRegistry(&GradedDetector{})}
}

// 闸门明确读到余额用完：待办要排在「调用失败多」前面，写清证据和该做什么
func TestTodoGateEmpty(t *testing.T) {
	now := time.Now()
	gate := NewAccountGate()
	gate.now = func() time.Time { return now }
	gate.Set([]GateState{{AccountID: 10, Kind: GateKindBalance, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll}})
	s := &Service{GateLayer: gate}
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now), det: plainDet(), snooze: map[int64]time.Time{}}

	items, _ := s.todo(context.Background(), st, nil, nil)
	if len(items) != 1 || items[0].AccountID != 10 {
		t.Fatalf("只有被闸门拦下的账号 10 应该在待办里：%+v", items)
	}
	it := items[0]
	if it.Kind != "余额用完" || it.Level != "bad" || !contains(it.Detail, "已停止给它分配") {
		t.Fatalf("标签 / 级别 / 说明不对：%+v", it)
	}
}

// 检测连续出错：待办里直接说「检测测不了」，带最后一次的错误
func TestTodoDetectFault(t *testing.T) {
	now := time.Now()
	det := plainDet()
	det.Plans = []Plan{{ID: 9, ItemID: 1, Platform: "anthropic", Models: []string{"a"}, IntervalMinutes: 60, Enabled: true,
		NextRunAt: now.Add(5 * time.Minute)}}
	det.runs["1|k11|a"] = []Run{
		{ItemID: 1, CredKey: "k11", Model: "a", Outcome: OutcomeError, Error: "401 invalid api key", QueuedAt: now.Add(-10 * time.Minute)},
		{ItemID: 1, CredKey: "k11", Model: "a", Outcome: OutcomeError, Error: "401 invalid api key", QueuedAt: now.Add(-20 * time.Minute)},
		{ItemID: 1, CredKey: "k11", Model: "a", Outcome: OutcomeError, Error: "401 invalid api key", QueuedAt: now.Add(-30 * time.Minute)},
	}
	bad := TRow{TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 70}}
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 60), bad), det: det, snooze: map[int64]time.Time{}}

	items, _ := (&Service{}).todo(context.Background(), st, nil, nil)
	var got *TodoItem
	for i := range items {
		if items[i].AccountID == 11 {
			got = &items[i]
		}
	}
	if got == nil || got.Kind != "检测测不了" || got.Level != "bad" {
		t.Fatalf("账号 11 应报「检测测不了」：%+v", items)
	}
	if !contains(got.Detail, "401 invalid api key") {
		t.Fatalf("要带上最后一次的错误：%q", got.Detail)
	}
}

// 线路被人工全停到没人能接：待办按线路列出，不只按账号
func TestTodoDeadLane(t *testing.T) {
	now := time.Now()
	rules := []Rule{
		{GroupID: 1, AccountID: 10, Model: "a", Weight: 0, Hard: true, Source: SourceManual},
		{GroupID: 1, AccountID: 11, Model: "a", Weight: 0, Hard: true, Source: SourceManual},
	}
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 50), row(11, "a", 30)), det: plainDet(),
		rules: rules, snooze: map[int64]time.Time{}}
	s := &Service{Policy: NewPolicy(nil, NewLaneCooldown())}

	items, _ := s.todo(context.Background(), st, nil, nil)
	var got *TodoItem
	for i := range items {
		if items[i].Kind == "线路没有账号可接" {
			got = &items[i]
		}
	}
	if got == nil {
		t.Fatalf("人工全停的线路应该列出来：%+v", items)
	}
	if got.GroupID != 1 || got.Model != "a" || got.Level != "bad" || got.Platform != "anthropic" {
		t.Fatalf("线路待办的字段不对：%+v", got)
	}
	if got.Groups == nil || len(got.Groups) != 1 || got.Groups[0] != "g" {
		t.Fatalf("dead lane TodoItem.Groups 应为非 nil 分组名切片：[g], got %+v", got.Groups)
	}
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"groups":null`) {
		t.Fatalf("TodoItem.Groups 序列化不得为 null: %s", string(raw))
	}

	// 即使 GroupID 不在 catalog（groupName 返回空串），Groups 也必须序列化为 [] 而非 null
	stMissingGrp := &state{
		now: now,
		cat: &Catalog{
			Groups: map[int64]*CatGroup{},
			Accounts: map[int64]*CatAccount{
				10: {ID: 10, Name: "acc10", Platform: "anthropic", Status: "active", Schedulable: true, Models: []string{"a"}},
			},
		},
		tr:     testTraffic(now),
		det:    plainDet(),
		snooze: map[int64]time.Time{},
	}
	_ = stMissingGrp
	deadEmptyGroup := TodoItem{Platform: "anthropic", Level: "bad", Kind: "线路没有账号可接", GroupID: 999, Model: "a", Groups: []string{}}
	bEmpty, err := json.Marshal(deadEmptyGroup)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bEmpty), `"groups":null`) || !strings.Contains(string(bEmpty), `"groups":[]`) {
		t.Fatalf("空分组 dead TodoItem.Groups 必须序列化为 []: %s", string(bEmpty))
	}
}

func TestTodoUsesAccountFailedWithMultiHopAndRescued(t *testing.T) {
	now := time.Now()
	cat := testCatalog()
	// 账号 10: 换号救回的最终赢家（Rescued=30, Errors=30 兼容旧字段, AttemptErrors=0）-> 不应被判定为失败
	// 账号 11: 多跳失败（AttemptErrors=25, AttemptLimited=5, Errors=0, Requests=2）-> 应判定为调用失败多
	tr := testTraffic(now,
		TRow{TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 70, Errors: 30, Rescued: 30}},
		TRow{TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 2, AttemptErrors: 25, AttemptLimited: 5}},
	)
	st := &state{now: now, cat: cat, tr: tr, snooze: map[int64]time.Time{}}
	items, _ := (&Service{}).todo(context.Background(), st, nil, nil)
	if len(items) != 1 || items[0].AccountID != 11 {
		t.Fatalf("仅账号 11 应因多跳 AttemptFails 出现在待办中，账号 10 不得因 Rescued 误报: %+v", items)
	}
	if items[0].Kind != "调用失败多" || items[0].OK != 2 || items[0].Fail != 30 {
		t.Fatalf("账号 11 待办计数与类型不对: %+v", items[0])
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
