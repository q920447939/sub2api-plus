//go:build unit

package dispatch

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
)

func TestBoardAndHealthWeightedMedianTTFT(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	nb := now.Truncate(time.Hour).Unix()
	// 85 个样本 1500ms，15 个样本 30000ms：
	// 旧算术加权均值 = (85*1500 + 15*30000)/100 = 5775ms (5.8s)
	// 真样本加权中位数 = 1500ms (1.5s)
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "sonnet"}, Agg: Agg{Requests: 85, TTFTN: 85, P50N: 85, TTFTP50: 1500}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "opus"}, Agg: Agg{Requests: 15, TTFTN: 15, P50N: 15, TTFTP50: 30000}},
	})
	rules := channelstatus.DefaultRules()
	h := Health{Rules: rules}
	st := &state{now: now, cat: testCatalog(), tr: tr, health: h}

	cols := st.cols(TFilter{Account: 10})
	if cols.TTFT == nil || !near(*cols.TTFT, 1.5) {
		t.Fatalf("st.cols TTFT 应为样本加权中位数 1.5s（而非均值 5.8s），got %+v", cols.TTFT)
	}

	cur := h.Current(tr, TFilter{Account: 10})
	if cur.Agg.TTFTP50 != 1500 {
		t.Fatalf("Health.Current Agg.TTFTP50 应为中位数 1500ms，got %v", cur.Agg.TTFTP50)
	}
	wantScore := h.Score(Agg{Requests: 100, P50N: 100, TTFTP50: 1500}, rules.MinSample)
	meanScore := h.Score(Agg{Requests: 100, P50N: 100, TTFTP50: 5775}, rules.MinSample)
	if cur.Score == nil || wantScore == nil || meanScore == nil || *cur.Score != *wantScore || *cur.Score <= *meanScore {
		t.Fatalf("Health.Current Score 应按中位数 1500ms 评分 (%v)，高于均值评分 (%v)，实际 %v", wantScore, meanScore, cur.Score)
	}

	bars := h.Timeline(tr, TFilter{Account: 10}, GranHour, 24)
	last := bars[len(bars)-1]
	if last.TTFT == nil || !near(*last.TTFT, 1.5) {
		t.Fatalf("Health.Timeline 最新槽位 TTFT 应为 1.5s，got %+v", last.TTFT)
	}
	if last.Score == nil || *last.Score != *wantScore {
		t.Fatalf("Health.Timeline 最新槽位 Score 应按中位数 1500ms 评分 (%v)，got %v", wantScore, last.Score)
	}
}

func TestBoardColsNonCacheableModelExclusionAndNilCache(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	nb := now.Truncate(time.Hour).Unix()

	// Case A: 可缓存模型 80% + 不可缓存模型 (CacheRead=0, CacheTotal=100000) -> 排除后者，整体应为 80.0%
	trMixed := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "claude-sonnet"}, Agg: Agg{Requests: 50, CacheRead: 80000, CacheTotal: 100000}},
		{Bucket: nb - 2*3600, TKey: TKey{Group: 1, Account: 10, Model: "gpt-image"}, Agg: Agg{Requests: 30, CacheRead: 0, CacheTotal: 100000}},
	})
	stMixed := &state{now: now, cat: testCatalog(), tr: trMixed, health: Health{Rules: channelstatus.DefaultRules()}}
	colsMixed := stMixed.cols(TFilter{Account: 10})
	if colsMixed.CacheRead != 80000 {
		t.Fatalf("CacheRead 应为 80000，got %d", colsMixed.CacheRead)
	}
	if colsMixed.Cache == nil || !near(*colsMixed.Cache, 80.0) {
		t.Fatalf("排除不可缓存模型后 Cache 应为 80.0%%，got %v", colsMixed.Cache)
	}

	// Case B: 全天所有模型 CacheRead 均为 0 -> Cache 必须为 nil (JSON 为 null，而非 0.0)
	trZero := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "gpt-image"}, Agg: Agg{Requests: 30, CacheRead: 0, CacheTotal: 50000}},
	})
	stZero := &state{now: now, cat: testCatalog(), tr: trZero, health: Health{Rules: channelstatus.DefaultRules()}}
	colsZero := stZero.cols(TFilter{Account: 10})
	if colsZero.CacheRead != 0 || colsZero.Cache != nil {
		t.Fatalf("24h 无缓存命中时 CacheRead 应为 0 且 Cache 为 nil，got read=%d cache=%v", colsZero.CacheRead, colsZero.Cache)
	}
	raw, err := json.Marshal(colsZero)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if v, exists := decoded["cache"]; !exists || v != nil {
		t.Fatalf("JSON cache 应为 null，got %s", string(raw))
	}
}

func TestAccountFailedMultiHopAndLegacyFallback(t *testing.T) {
	// 1. 直接验证 accountFailed() 规则
	legacy := Agg{Requests: 10, Errors: 3, Limited: 2}
	if got := legacy.accountFailed(); got != 5 {
		t.Fatalf("旧夹具应回退 Failed()=5，got %d", got)
	}
	rescuedWinner := Agg{Requests: 10, Errors: 3, Rescued: 3, AttemptErrors: 0, AttemptLimited: 0}
	if got := rescuedWinner.accountFailed(); got != 0 {
		t.Fatalf("换号救回赢家账号应按 AttemptFails()=0 计算，got %d", got)
	}
	multiHopFail := Agg{Requests: 10, Errors: 0, AttemptErrors: 4, AttemptLimited: 2}
	if got := multiHopFail.accountFailed(); got != 6 {
		t.Fatalf("多跳失败应返回 AttemptFails()=6，got %d", got)
	}

	// 2. 验证 Health.Current / Health.Timeline / st.cols / accountRow / failModel 全面采用 accountFailed()
	now := time.Now().UTC()
	nb := now.Truncate(time.Hour).Unix()
	cat := testCatalog()
	// 账号 10: 仅是救回请求的最终赢家（Errors=50 是旧兼容字段，Rescued=50, AttemptErrors=0）
	// 账号 11: 在多跳中被尝试失败（AttemptErrors=35, AttemptLimited=15, Errors=0, Requests=10）
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 60, Errors: 50, Rescued: 50}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 10, AttemptErrors: 35, AttemptLimited: 15}},
	})
	rules := channelstatus.DefaultRules() // MinSample=50
	st := &state{now: now, cat: cat, tr: tr, health: Health{Rules: rules}, det: plainDet()}

	cols10 := st.cols(TFilter{Account: 10})
	if cols10.N24 != 60 || cols10.Failed != 0 || cols10.ErrPct == nil || *cols10.ErrPct != 0 || cols10.Status != channelstatus.StatusUp {
		t.Fatalf("救回赢家账号 10 不得计入失败：%+v", cols10)
	}
	if fm10 := st.failModel(cat.Accounts[10], "a"); fm10 != nil {
		t.Fatalf("救回赢家账号 10 不应触发 failModel：%+v", fm10)
	}

	cols11 := st.cols(TFilter{Account: 11})
	if cols11.N24 != 60 || cols11.Failed != 50 || cols11.Hours != 1 || cols11.Status != channelstatus.StatusDown {
		t.Fatalf("多跳失败账号 11 应计入 AttemptFails=50/N24=60 且在 1h 窗内达到 MinSample 判异常：%+v", cols11)
	}
	fm11 := st.failModel(cat.Accounts[11], "a")
	if fm11 == nil || fm11.Failed != 50 || fm11.Total != 60 {
		t.Fatalf("多跳失败账号 11 应触发 failModel(Failed=50, Total=60)：%+v", fm11)
	}

	bars11 := st.health.Timeline(tr, TFilter{Account: 11}, GranHour, 24)
	last11 := bars11[len(bars11)-1]
	if last11.N != 60 || last11.ErrPct == nil || !near(*last11.ErrPct, 83.3) {
		t.Fatalf("Timeline 账号 11 最新槽位应为 N=60, ErrPct=83.3%%：%+v", last11)
	}

	s := obsService(now, DefaultConfig(), plainDet(), nil, cat, tr)
	row10 := s.accountRow(context.Background(), st, cat.Accounts[10], GranHour, 24, nil)
	row11 := s.accountRow(context.Background(), st, cat.Accounts[11], GranHour, 24, nil)
	if row10.WeekOK != 60 || row10.WeekFail != 0 || row11.WeekOK != 10 || row11.WeekFail != 50 {
		t.Fatalf("WeekOK/WeekFail 口径不对: row10=(%d,%d) row11=(%d,%d)", row10.WeekOK, row10.WeekFail, row11.WeekOK, row11.WeekFail)
	}
}

type boardRules struct{ restoreRules }

func (*boardRules) ListRecords(context.Context, int64, int) ([]Record, error) { return nil, nil }

func TestBoardIncludesNonServingAccountsWithoutInflatingPlatformSum(t *testing.T) {
	now := time.Now().UTC()
	nb := now.Truncate(time.Hour).Unix()

	mkAcc := func(id int64, platform, status string, schedulable bool, groupID int64) *CatAccount {
		return &CatAccount{
			ID: id, Name: "acc" + itoa(id), Platform: platform, Type: "apikey",
			Status: status, Schedulable: schedulable, Direct: true, Groups: []int64{groupID},
			creds: map[string]any{"model_mapping": map[string]any{"a": "a"}},
			memo:  &sync.Map{}, Models: []string{"a"}, CredKey: "k" + itoa(id),
		}
	}
	cat := &Catalog{
		Accounts: map[int64]*CatAccount{
			10: mkAcc(10, "anthropic", "active", true, 1),    // serving
			11: mkAcc(11, "anthropic", "active", false, 1),   // non-serving: schedulable=false
			12: mkAcc(12, "anthropic", "disabled", true, 2),  // non-serving: status=disabled (group 2 only has disabled account)
			13: mkAcc(13, "openai", "disabled", false, 3),    // platform with ONLY non-serving accounts
		},
		Groups: map[int64]*CatGroup{
			1: {ID: 1, Name: "grp-1", Platform: "anthropic", Status: "active", Accounts: []int64{10, 11}},
			2: {ID: 2, Name: "grp-2", Platform: "anthropic", Status: "active", Accounts: []int64{12}},
			3: {ID: 3, Name: "grp-3", Platform: "openai", Status: "active", Accounts: []int64{13}},
		},
		GroupIDs: []int64{1, 2, 3},
	}
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 60}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 200, Errors: 50}}, // non-serving historical traffic
		{Bucket: nb, TKey: TKey{Group: 3, Account: 13, Model: "a"}, Agg: Agg{Requests: 10}},
	})
	s := obsService(now, DefaultConfig(), plainDet(), nil, cat, tr)
	s.Rules = &boardRules{}

	b, err := s.Board(context.Background(), GranHour)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Accounts) != 4 {
		t.Fatalf("Board 应包含全部 4 个账号（含非在岗），got %d", len(b.Accounts))
	}

	byID := map[int64]AccountRow{}
	for _, a := range b.Accounts {
		byID[a.ID] = a
	}
	if !byID[10].Serving || !byID[10].Schedulable || byID[10].AccountStatus != "active" || byID[10].State == "" {
		t.Fatalf("在岗账号 10 字段不对: %+v", byID[10])
	}
	if byID[11].Serving || byID[11].Schedulable || byID[11].AccountStatus != "active" || byID[11].State != "" {
		t.Fatalf("未启用调度账号 11 字段不对: %+v", byID[11])
	}
	if byID[12].Serving || !byID[12].Schedulable || byID[12].AccountStatus != "disabled" || byID[12].State != "" {
		t.Fatalf("已停用账号 12 字段不对: %+v", byID[12])
	}

	platByName := map[string]PlatformSum{}
	for _, p := range b.Platforms {
		platByName[p.Platform] = p
	}
	anth := platByName["anthropic"]
	if anth.Accounts != 1 || anth.Cols.N24 != 60 || anth.Bad != 0 || anth.Worst != channelstatus.StatusUp {
		t.Fatalf("anthropic PlatformSum 不得计入非在岗账号 11/12 的数量或流量: %+v", anth)
	}
	oai, ok := platByName["openai"]
	if !ok || oai.Accounts != 0 || oai.Cols.N24 != 0 || oai.Worst != channelstatus.StatusUnknown {
		t.Fatalf("仅含非在岗账号的平台 openai 应保留条目但 Accounts=0/N24=0/StatusUnknown: %+v", oai)
	}

	groupIDs := map[int64]bool{}
	for _, g := range b.Groups {
		groupIDs[g.ID] = true
	}
	if !groupIDs[1] || !groupIDs[2] || !groupIDs[3] {
		t.Fatalf("Board.Groups 应包含非在岗账号所属分组 2/3，got %+v", b.Groups)
	}

	raw, err := json.Marshal(byID[11])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["serving"] != false || m["schedulable"] != false || m["account_status"] != "active" {
		t.Fatalf("AccountRow JSON 字段缺失或不对: %s", string(raw))
	}
}
