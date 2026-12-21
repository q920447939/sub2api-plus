//go:build unit

package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func diagTestState(now time.Time, cat *Catalog, tr *TrafficSet, rules ...Rule) *state {
	return &state{
		now:   now,
		cat:   cat,
		tr:    tr,
		rules: rules,
		det:   &Detection{reg: NewRegistry(&GradedDetector{})},
		guard: map[int64][]GuardTag{},
	}
}

func TestClassifyOpsErr_RescuedNotDoubleCountedAndAutoCompatible(t *testing.T) {
	// 1. 换号救回记录：status_code=200 + "Recovered..."，含 2 个失败跳（10 限流，11 上游 502），最终 12 成功
	rescuedRow := opsErrRow{
		GroupID:            1,
		AccountID:          12,
		Model:              "claude-sonnet-4-6",
		StatusCode:         200,
		UpstreamStatusCode: 502,
		ErrorPhase:         "upstream",
		Message:            "Recovered after failover",
		UpstreamErrorsRaw: `[{"account_id":10,"upstream_status_code":429},{"account_id":11,"upstream_status_code":502},{"account_id":99,"upstream_status_code":400,"scope":"request"}]`,
	}
	cl := classifyOpsErrRow(rescuedRow, nil)
	if !cl.Kept || cl.IsClientFail {
		t.Fatalf("救回记录不应算作 ClientFail: %+v", cl)
	}
	if cl.ClientAgg.Rescued != 1 || cl.ClientAgg.ClientFail() != 0 || cl.ClientAgg.ClientTotal() != 0 {
		t.Fatalf("救回记录只加 Rescued，不得加 ClientFail/ClientTotal: %+v", cl.ClientAgg)
	}
	// 保留兼容旧口径：account_id > 0 的 Errors=1，使 auto.go:170 fails - (Rescued + Midstream) = 0
	if cl.ClientAgg.Errors != 1 || cl.ClientAgg.Limited != 0 {
		t.Fatalf("account_id>0 旧口径 Errors 应为 1 以兼容 auto.go: %+v", cl.ClientAgg)
	}
	// 多跳展开：10 记 1 次 AttemptLimited，11 记 1 次 AttemptErrors，scope=request 的 99 忽略
	if len(cl.Hops) != 2 || cl.Hops[0].AccountID != 10 || cl.Hops[0].Agg.AttemptLimited != 1 ||
		cl.Hops[1].AccountID != 11 || cl.Hops[1].Agg.AttemptErrors != 1 {
		t.Fatalf("多跳展开错误: %+v", cl.Hops)
	}

	// 验证 collectEvidence (auto.go:170) 在新口径下保持 zero regression
	now := time.Date(2026, 12, 11, 15, 30, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 12, Model: "a"}, Agg: Agg{Requests: 10}.Add(cl.ClientAgg)},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 0, Model: "a"}, Agg: Agg{ClientErrors: 2, NoAccountFail: 2}},
	})
	ev := collectEvidence(tr, now, nil)
	if s := ev[evKey{12, "a"}]; s == nil || s.final > 1e-9 || s.rescued <= 0 {
		t.Fatalf("auto.go collectEvidence 救回请求 final 应为 0: %+v", s)
	}
	if _, hasZero := ev[evKey{0, "a"}]; hasZero && ev[evKey{0, "a"}].final != 0 {
		t.Fatalf("account_id=0 的 503 不得污染 auto.go 账号证据: %+v", ev[evKey{0, "a"}])
	}

	// 验证 ClientTotal / ClientFailRate 公式（不再暴露 RescueRate）
	gAgg := Agg{Requests: 19, ClientErrors: 1, Rescued: 4}
	var g OverviewGroup
	populateOverviewGroupMetrics(&g, overviewMetricsInput{
		Cur:        gAgg,
		CurByModel: map[string]Agg{"a": gAgg},
	})
	if g.ClientTotal != 20 || g.ClientFail != 1 || !near(g.ClientFailRate, 5.0) {
		t.Fatalf("ClientTotal=20, ClientFail=1, FailRate=5.0%%, got %+v", g)
	}
}

func TestClassifyOpsErr_CyberPolicyWithHTTP200AndMidstreamPriority(t *testing.T) {
	// cyber_policy 即使 HTTP status_code=200 且消息带 "Recovered" 也必须先判为 ClientFail，不能被吞成 Rescued/Midstream
	cyber := opsErrRow{
		GroupID:    1,
		AccountID:  10,
		StatusCode: 200,
		ErrorType:  "cyber_policy",
		ErrorPhase: "upstream",
		Message:    "Recovered check blocked by cyber_policy",
	}
	cl := classifyOpsErrRow(cyber, nil)
	if !cl.Kept || !cl.IsClientFail || cl.ClientAgg.ClientErrors != 1 || cl.ClientAgg.Rescued != 0 || cl.ClientAgg.Midstream != 0 {
		t.Fatalf("cyber_policy HTTP 200 必须优先判为 ClientFail: %+v", cl)
	}

	// 普通非 Recovered 的 < 400 才判为 Midstream
	mid := opsErrRow{
		GroupID:    1,
		AccountID:  10,
		StatusCode: 200,
		ErrorPhase: "network",
		Message:    "stream interrupted",
	}
	mcl := classifyOpsErrRow(mid, nil)
	if !mcl.Kept || mcl.IsClientFail || mcl.ClientAgg.Midstream != 1 || mcl.ClientAgg.ClientFail() != 0 {
		t.Fatalf("普通 200 非 Recovered 应为 Midstream: %+v", mcl)
	}
}

func TestClassifyOpsErr_503NoAccountAuthAndEffectiveStatus(t *testing.T) {
	// 1. 503 无可用账号 (is_business_limited=true 场景下仍纳入，account_id=0)
	noAcc := opsErrRow{
		GroupID:    1,
		AccountID:  0,
		StatusCode: 503,
		ErrorPhase: "routing",
		Message:    "No available accounts for model",
	}
	cl := classifyOpsErrRow(noAcc, nil)
	if !cl.Kept || !cl.IsClientFail || cl.ClientAccID != 0 {
		t.Fatalf("503 无可用账号应保留并归入 account_id=0: %+v", cl)
	}
	if cl.ClientAgg.Errors != 0 || cl.ClientAgg.Limited != 0 || cl.ClientAgg.ClientErrors != 1 || cl.ClientAgg.NoAccountFail != 1 {
		t.Fatalf("503 account_id=0 应只写 ClientErrors=1/NoAccountFail=1 且旧 Errors=0: %+v", cl.ClientAgg)
	}
	if len(cl.Hops) != 0 {
		t.Fatalf("503 无号且无 upstream_errors 时不应记账号尝试失败: %+v", cl.Hops)
	}

	// 1b. 503 routing 携带 upstream_status_code=429（如全账号限流导致的 503 无可用账号）：不得双重计入 ClientLimited
	noAcc429 := opsErrRow{
		GroupID:            1,
		AccountID:          0,
		StatusCode:         503,
		UpstreamStatusCode: 429,
		ErrorPhase:         "routing",
		Message:            "Accounts supporting model are currently rate-limited",
	}
	cl503_429 := classifyOpsErrRow(noAcc429, nil)
	if !cl503_429.Kept || !cl503_429.IsClientFail {
		t.Fatalf("503 routing + 429 应归为 ClientFail: %+v", cl503_429)
	}
	if cl503_429.ClientAgg.ClientErrors != 1 || cl503_429.ClientAgg.ClientLimited != 0 || cl503_429.ClientAgg.NoAccountFail != 1 || cl503_429.ClientAgg.ClientFail() != 1 {
		t.Fatalf("503 routing + 429 应仅计入 ClientErrors=1/NoAccountFail=1 且 ClientLimited=0: %+v", cl503_429.ClientAgg)
	}
	slices503 := buildFailureComposition(cl503_429.ClientAgg)
	if len(slices503) != 1 || slices503[0].Category != "no_account" || slices503[0].Count != 1 {
		t.Fatalf("503 routing + 429 失败构成不得重复计数: %+v", slices503)
	}

	// 2. error_phase = 'account_auth' (401/402/403)
	for _, st := range []int{401, 402, 403} {
		auth := opsErrRow{
			GroupID:            1,
			AccountID:          10,
			StatusCode:         st,
			UpstreamStatusCode: st,
			ErrorPhase:         "account_auth",
			Message:            "auth failed",
		}
		acl := classifyOpsErrRow(auth, nil)
		if !acl.Kept || !acl.IsClientFail || acl.ClientAgg.AuthFail != 1 || acl.ClientAgg.ClientErrors != 1 {
			t.Fatalf("account_auth %d 应归入 AuthFail: %+v", st, acl)
		}
	}

	// 3. COALESCE(NULLIF(upstream_status_code, 0), status_code, 0)
	timeoutRow := opsErrRow{
		GroupID:            1,
		AccountID:          10,
		StatusCode:         504,
		UpstreamStatusCode: 0,
		ErrorPhase:         "network",
		Message:            "gateway timeout",
	}
	tcl := classifyOpsErrRow(timeoutRow, nil)
	if tcl.ClientAgg.TimeoutFail != 1 || tcl.Hops[0].Status != 504 {
		t.Fatalf("upstream_status_code=0 应回退 status_code=504: %+v", tcl)
	}

	rateRow := opsErrRow{
		GroupID:            1,
		AccountID:          10,
		StatusCode:         502,
		UpstreamStatusCode: 429,
		ErrorPhase:         "upstream",
		Message:            "rate limit exceeded",
	}
	rcl := classifyOpsErrRow(rateRow, nil)
	if rcl.ClientAgg.ClientLimited != 1 || rcl.Hops[0].Agg.AttemptLimited != 1 || rcl.Hops[0].Status != 429 {
		t.Fatalf("upstream_status_code=429 应优先于 status_code=502: %+v", rcl)
	}

	// 4. 空 upstream_errors 回退 top-level account_id
	emptyHops := opsErrRow{
		GroupID:            1,
		AccountID:          15,
		StatusCode:         500,
		UpstreamStatusCode: 500,
		ErrorPhase:         "upstream",
		UpstreamErrorsRaw:  "[]",
	}
	ecl := classifyOpsErrRow(emptyHops, nil)
	if len(ecl.Hops) != 1 || ecl.Hops[0].AccountID != 15 || ecl.Hops[0].Agg.AttemptErrors != 1 {
		t.Fatalf("空 upstream_errors 应回退顶层 account_id: %+v", ecl.Hops)
	}
}

func TestJudgePriority_HardFaultsBypassMinSamplesAndSorting(t *testing.T) {
	// 503 无可用账号（即使总样本只有 1 < MinSamples=20）也必须直判 bad
	g503 := OverviewGroup{ID: 1, Serving: 2, ClientTotal: 1, ClientFail: 1, NoAccount503: 1, ClientFailRate: 100}
	judgeOverviewGroup(&g503)
	if g503.Level != "bad" || g503.Verdict != "无可用账号" {
		t.Fatalf("503 应优先于 MinSamples 判 bad: %+v", g503)
	}

	// 真正在岗=0 且有流量或活跃绑定（即使样本 < 20）也必须直判 bad
	gZeroServing := OverviewGroup{ID: 2, Serving: 0, Accounts: 2, BlockedAccounts: 2, Keys: 1, ClientTotal: 0}
	judgeOverviewGroup(&gZeroServing)
	if gZeroServing.Level != "bad" || gZeroServing.Verdict != "无可用账号" {
		t.Fatalf("在岗为 0 且有绑定应判 bad: %+v", gZeroServing)
	}

	// 未使用分组（在岗=0 且无绑定无流量）应落入 idle，不误报 bad
	gUnused := OverviewGroup{ID: 3, Serving: 0, Accounts: 0, Keys: 0, Users: 0, ClientTotal: 0}
	judgeOverviewGroup(&gUnused)
	if gUnused.Level != "idle" || gUnused.Verdict != "样本少" {
		t.Fatalf("未使用分组应判 idle: %+v", gUnused)
	}

	// 短标签判定与排序（bad > warn > good > idle；同级 ClientFail desc, ClientFailRate desc）
	g429Bad := OverviewGroup{ID: 10, Serving: 2, ClientTotal: 50, ClientFail: 10, Limited: 8, ClientFailRate: 20}
	judgeOverviewGroup(&g429Bad)
	if g429Bad.Level != "bad" || g429Bad.Verdict != "429 限流集中" {
		t.Fatalf("429 集中应判 bad 429 限流集中: %+v", g429Bad)
	}

	gAuthWarn := OverviewGroup{ID: 11, Serving: 2, ClientTotal: 100, ClientFail: 5, authFail: 4, ClientFailRate: 5}
	judgeOverviewGroup(&gAuthWarn)
	if gAuthWarn.Level != "warn" || gAuthWarn.Verdict != "鉴权/余额异常" {
		t.Fatalf("鉴权错误集中应判 warn 鉴权/余额异常: %+v", gAuthWarn)
	}

	gGood := OverviewGroup{ID: 12, Serving: 2, ClientTotal: 100, ClientFail: 1, ClientFailRate: 1}
	judgeOverviewGroup(&gGood)
	if gGood.Level != "good" || gGood.Verdict != "运行正常" {
		t.Fatalf("正常分组应判 good: %+v", gGood)
	}

	groups := []OverviewGroup{gUnused, gGood, gAuthWarn, gZeroServing, g503, g429Bad}
	sortOverviewGroups(groups)
	// bad: g429Bad(fail=10), g503(fail=1, rate=100), gZeroServing(fail=0); warn: gAuthWarn; good: gGood; idle: gUnused
	wantIDs := []int64{10, 1, 2, 11, 12, 3}
	gotIDs := make([]int64, len(groups))
	for i, g := range groups {
		gotIDs[i] = g.ID
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("排序错误: want %v, got %v", wantIDs, gotIDs)
	}
}

func TestTrulyServingExclusions_AndDisabledGroupsFiltered(t *testing.T) {
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	cat := testCatalog()
	// 扩展账号与分组：
	// 账号 10: 正常 Serving (conc=5)
	// 账号 11: Gate Block (GateModeBlock, balance empty)
	// 账号 12: Hard Block (Weight=0, Hard=true)
	// 账号 13: Guard StatePaused (avoid until now+5m)
	// 账号 14: 软零权重 (Weight=0, Hard=false, conc=4) -> 仍在岗且计入 ZeroAccounts
	mk := func(id int64) *CatAccount {
		return &CatAccount{
			ID: id, Name: "acc" + itoa(id), Platform: "anthropic", Type: "apikey",
			Status: "active", Schedulable: true, Concurrency: 4, Groups: []int64{1},
			creds: map[string]any{"model_mapping": map[string]any{"a": "a"}},
			memo:  &sync.Map{}, Models: []string{"a"}, CredKey: "k" + itoa(id),
		}
	}
	cat.Accounts[10].Concurrency = 5
	cat.Accounts[12] = mk(12)
	cat.Accounts[13] = mk(13)
	cat.Accounts[14] = mk(14)
	cat.Groups[1].Accounts = []int64{10, 11, 12, 13, 14}
	// 分组 2 为 disabled（Overview 必须跳过，不能报无可用账号）
	cat.Groups[2] = &CatGroup{ID: 2, Name: "disabled-grp", Platform: "anthropic", Status: "disabled", Accounts: []int64{}}
	// 分组 3 为 composite 复合分组
	cat.Groups[3] = &CatGroup{ID: 3, Name: "comp-grp", Platform: "composite", Status: "active", Accounts: []int64{10}}
	cat.Accounts[10].Groups = []int64{1, 3}
	cat.GroupIDs = []int64{1, 2, 3}

	gate := NewAccountGate()
	gate.now = func() time.Time { return now }
	gate.SetConfig(GateConfig{Enabled: true, Mode: GateModeBlock, StaleSeconds: 3600})
	gate.Set([]GateState{{AccountID: 11, Kind: GateKindBalance, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll}})

	rules := []Rule{
		{AccountID: 12, GroupID: 1, Model: "", Weight: 0, Hard: true, Source: SourceManual},
		{AccountID: 14, GroupID: 1, Model: "", Weight: 0, Hard: false, Source: SourceManual},
	}
	st := diagTestState(now, cat, testTraffic(now, row(10, "a", 30)), rules...)
	until := now.Add(5 * time.Minute)
	st.guard[13] = []GuardTag{{Model: "a", Kind: "avoid", Until: &until}}

	svc := &Service{GateLayer: gate}
	ov, err := svc.overviewOf(context.Background(), st, 86400)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Groups) != 2 {
		t.Fatalf("disabled 分组应被过滤，只剩分组 1 和 3: %+v", ov.Groups)
	}
	var g1, g3 *OverviewGroup
	for i := range ov.Groups {
		switch ov.Groups[i].ID {
		case 1:
			g1 = &ov.Groups[i]
		case 3:
			g3 = &ov.Groups[i]
		}
	}
	if g1 == nil || g3 == nil {
		t.Fatalf("缺少分组 1 或 3: %+v", ov.Groups)
	}
	// 分组 1：10 真正在岗 (Serving=1), 11/12/13 受阻 (BlockedAccounts=3), 14 为软零权重不计入 Serving (ZeroAccounts=1)
	if g1.Serving != 1 || g1.BlockedAccounts != 3 || g1.ZeroAccounts != 1 || g1.Accounts != 5 ||
		g1.Accounts != g1.Serving+g1.BlockedAccounts+g1.ZeroAccounts {
		t.Fatalf("分组 1 TrulyServing/Blocked/Zero 口径错误: %+v", g1)
	}
	// 平台卡片应包含 composite 平台
	var hasComposite bool
	for _, p := range ov.Platforms {
		if p.Platform == "composite" && p.GroupsCount == 1 {
			hasComposite = true
		}
	}
	if !hasComposite {
		t.Fatalf("OverviewPlatform 应包含 composite 平台卡片: %+v", ov.Platforms)
	}
	// GroupDetail 仍能查询 disabled 分组
	gdDisabled, err := svc.groupDetailOf(st, 2)
	if err != nil || gdDisabled.Group.ID != 2 {
		t.Fatalf("GroupDetail 应可查看未删除的 disabled 分组: %+v, err=%v", gdDisabled, err)
	}
}

func TestCacheRateTokenWeighted_BaselineAlertAndTPSN(t *testing.T) {
	var g OverviewGroup
	// 当前窗口：50,000 tokens，命中 25,000 -> 50.0%
	// 基线窗口：60,000 tokens，命中 48,000 -> 80.0%
	// 差值：-30.0 个百分点 (> 15pp) -> warn 缓存率下降 + culprit 文案
	cur := Agg{Requests: 100, OutTokens: 5000, GenMs: 100000, TPSN: 80, TTFTN: 100, P50N: 100, TTFTP50: 1500, CacheRead: 25000, CacheTotal: 50000}
	base := Agg{CacheRead: 48000, CacheTotal: 60000}
	populateOverviewGroupMetrics(&g, overviewMetricsInput{
		Cur:            cur,
		CurByModel:     map[string]Agg{"claude-sonnet": cur},
		BaseByModel:    map[string]Agg{"claude-sonnet": base},
		CurTTFTAll:     []weightedSample{{val: 1500, weight: 100}},
		CurTTFTByModel: map[string][]weightedSample{"claude-sonnet": {{val: 1500, weight: 100}}},
	})
	if g.CacheRate == nil || !near(*g.CacheRate, 50.0) || g.CacheDelta == nil || !near(*g.CacheDelta, -30.0) || !g.CacheAlert {
		t.Fatalf("Token 加权缓存与 24h 基线告警错误: %+v", g)
	}
	if g.CacheAlertModel != "claude-sonnet" || g.CacheAlertText != "claude-sonnet 跌至 50.0%（平时 80.0%）" {
		t.Fatalf("缓存告警归因文案错误: %+v", g)
	}
	if g.TPS == nil || !near(*g.TPS, 50.0) || g.TPSSamples != 80 || g.TTFTSamples != 100 {
		t.Fatalf("TPS / TPSSamples 不得混用 TTFTN: %+v", g)
	}
	g.Serving = 2
	g.Accounts = 2
	judgeOverviewGroup(&g)
	if g.Level != "warn" || g.Verdict != "缓存率下降" {
		t.Fatalf("缓存降幅 > 15pp 应判 warn 缓存率下降: %+v", g)
	}

	// 基线不足 50,000 tokens 时抑制单模型点名告警；不足 10,000 时抑制整组基线对比
	var gSmall OverviewGroup
	populateOverviewGroupMetrics(&gSmall, overviewMetricsInput{
		Cur:         cur,
		CurByModel:  map[string]Agg{"claude-sonnet": cur},
		BaseByModel: map[string]Agg{"claude-sonnet": {CacheRead: 40000, CacheTotal: 49999}},
	})
	if gSmall.CacheAlertModel != "" {
		t.Fatalf("基线不足 50,000 tokens 时应抑制单模型点名告警: %+v", gSmall)
	}
	var gTiny OverviewGroup
	populateOverviewGroupMetrics(&gTiny, overviewMetricsInput{
		Cur:         cur,
		CurByModel:  map[string]Agg{"claude-sonnet": cur},
		BaseByModel: map[string]Agg{"claude-sonnet": {CacheRead: 8000, CacheTotal: 9999}},
	})
	if gTiny.CacheDelta != nil || gTiny.CacheAlert {
		t.Fatalf("基线不足 10,000 tokens 时应抑制全部缓存对比告警: %+v", gTiny)
	}
}

func TestGroupDetail_24hTrendUTCAndProbeItemCompositeAndCrossGroup(t *testing.T) {
	now := time.Date(2026, 12, 11, 15, 25, 0, 0, time.UTC)
	curUTC := now.UTC().Truncate(time.Hour).Unix()

	cat := testCatalog()
	cat.Accounts[10].Groups = []int64{1, 2}
	cat.Groups[2] = &CatGroup{ID: 2, Name: "comp-group", Platform: "composite", Status: "active", Accounts: []int64{10}}
	cat.GroupIDs = []int64{1, 2}

	tr := NewTrafficSet(now, []TRow{
		{Bucket: curUTC, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{
			Requests: 10, AttemptErrors: 10, ClientErrors: 1, CacheRead: 300, CacheTotal: 1000, TPSN: 7, OutTokens: 700, GenMs: 14000, TTFTN: 9, TTFTP90: 1200,
		}},
		{Bucket: curUTC, TKey: TKey{Group: 1, Account: 0, Model: "a"}, Agg: Agg{ClientErrors: 2, NoAccountFail: 2}},
		{Bucket: curUTC - 2*3600, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{
			Requests: 5, CacheRead: 900, CacheTotal: 1000,
		}},
		// 账号 10 在分组 2 (composite) 也异常
		{Bucket: curUTC, TKey: TKey{Group: 2, Account: 10, Model: "a"}, Agg: Agg{
			Requests: 10, AttemptErrors: 10, ClientErrors: 5,
		}},
	})
	st := diagTestState(now, cat, tr)
	st.det = &Detection{
		Items: []Item{
			{ID: 3, Name: "openai-probe", Type: "graded", Enabled: true},
			{ID: 7, Name: "anthropic-probe", Type: "graded", Enabled: true},
		},
		Plans: []Plan{
			{ID: 1, ItemID: 7, Platform: "anthropic", Models: []string{"a"}, Enabled: true},
		},
		runs: map[string][]Run{},
		reg:  NewRegistry(&GradedDetector{}),
	}

	// Nil-DB 调用 groupDetailOf 必须安全通过并完整计算 24h UTC 趋势、跨分组与 composite probe_item_id
	d, err := (&Service{}).groupDetailOf(st, 2)
	if err != nil {
		t.Fatal(err)
	}
	if d.Trend == nil || len(d.Trend.Points) != 24 {
		t.Fatalf("24h UTC 趋势应始终返回 24 个整点: %+v", d.Trend)
	}
	if d.Trend.Points[23].T != curUTC {
		t.Fatalf("最后一个点应对齐 curUTC=%d, got %d", curUTC, d.Trend.Points[23].T)
	}
	if len(d.AccountAttributions) != 1 || d.AccountAttributions[0].ProbeItemID != 7 {
		t.Fatalf("composite 分组内账号应按账号自身 platform 匹配 probe_item_id=7: %+v", d.AccountAttributions)
	}
	if len(d.SharedBadAccounts) != 1 || d.SharedBadAccounts[0].AccountID != 10 || len(d.SharedBadAccounts[0].OtherGroups) != 1 {
		t.Fatalf("应识别跨分组共享坏账号 10: %+v", d.SharedBadAccounts)
	}
	if d.AccountAttributions[0].CrossGroup == nil || d.AccountAttributions[0].CrossGroup.TotalGroups != 2 || d.AccountAttributions[0].CrossGroup.FailingGroups != 1 {
		t.Fatalf("cross_group 统计错误: %+v", d.AccountAttributions[0].CrossGroup)
	}

	// 验证分组 1 的 24h 趋势点含 503 account_id=0 失败与 tps_n
	d1, err := (&Service{}).groupDetailOf(st, 1)
	if err != nil {
		t.Fatal(err)
	}
	last := d1.Trend.Points[23]
	if last.Errors != 3 || last.ClientTotal != 13 || last.TPSN != 7 || d1.Group.NoAccount503 != 2 {
		t.Fatalf("趋势点应包含 503 且保留 tps_n=7: %+v, group=%+v", last, d1.Group)
	}
}

func TestDiagCached_SingleflightCoalescesAndTTL(t *testing.T) {
	svc := &Service{diagTTLs: map[string]any{}}
	var calls atomic.Int32
	gate := make(chan struct{})

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := svc.diagCached("ov|900", func() (any, error) {
				calls.Add(1)
				<-gate
				return "ok-value", nil
			})
			if err != nil || v != "ok-value" {
				t.Errorf("unexpected result: v=%v err=%v", v, err)
			}
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("并发请求应被 singleflight 合并为 1 次, got %d", got)
	}

	// TTL 内再次读取命中缓存，不再执行 fn
	_, err := svc.diagCached("ov|900", func() (any, error) {
		calls.Add(1)
		return "ok-value", nil
	})
	if err != nil || calls.Load() != 1 {
		t.Fatalf("TTL 内应命中内存缓存, calls=%d err=%v", calls.Load(), err)
	}
}

type fakeConcSource struct {
	activeIDs   []int64
	activeKeys  []activeUserKeyRow
	keyConcs    map[int64]int
	userLoads   map[int64]*service.UserLoadInfo
	accLoads    map[int64]*service.AccountLoadInfo
	queryCalls  int
	keyCalls    int
	userCalls   int
	accCalls    int
	queriedUIDs []int64
}

func (f *fakeConcSource) ActiveUserIDs(context.Context) []int64 { return f.activeIDs }
func (f *fakeConcSource) AccountsLoadBatch(_ context.Context, _ []service.AccountWithConcurrency) map[int64]*service.AccountLoadInfo {
	f.accCalls++
	return f.accLoads
}
func (f *fakeConcSource) APIKeyConcurrencyBatch(_ context.Context, _ []int64) map[int64]int {
	f.keyCalls++
	return f.keyConcs
}
func (f *fakeConcSource) UsersLoadBatch(_ context.Context, _ []service.UserWithConcurrency) map[int64]*service.UserLoadInfo {
	f.userCalls++
	return f.userLoads
}
func (f *fakeConcSource) QueryActiveUserKeys(_ context.Context, uids, _ []int64) ([]activeUserKeyRow, error) {
	f.queryCalls++
	f.queriedUIDs = append([]int64(nil), uids...)
	return f.activeKeys, nil
}

func TestCatalogConcurrency_ActiveUserIndexSkipsIdleAndReadsAccountLoad(t *testing.T) {
	cat := testCatalog()
	cat.Accounts[10].Concurrency = 10
	cat.Accounts[11].Concurrency = 5

	// 1. 活跃用户为空 -> 零次 api_keys 查询与 Key/User Redis 批查，但仍读取账号负载
	emptySrc := &fakeConcSource{
		accLoads: map[int64]*service.AccountLoadInfo{10: {AccountID: 10, CurrentConcurrency: 3, WaitingCount: 1}},
	}
	cc := cat.concurrencyWithSource(context.Background(), emptySrc, []int64{1}, true)
	if emptySrc.accCalls != 1 || emptySrc.queryCalls != 0 || emptySrc.keyCalls != 0 || emptySrc.userCalls != 0 {
		t.Fatalf("活跃用户为空时禁止查 api_keys 与 Key/User Redis: %+v", emptySrc)
	}
	if cc.AccountLoads[10] == nil || cc.AccountLoads[10].CurrentConcurrency != 3 {
		t.Fatalf("账号侧并发应已读取: %+v", cc.AccountLoads)
	}

	// 2. 有活跃用户 -> 仅查询活跃用户的 api_keys，并构建 realtime_users
	activeSrc := &fakeConcSource{
		activeIDs: []int64{101},
		activeKeys: []activeUserKeyRow{
			{keyID: 501, userID: 101, groupID: 1, email: "ops@example.com", username: "ops", maxConc: 8},
			{keyID: 502, userID: 101, groupID: 1, email: "ops@example.com", username: "ops", maxConc: 8},
		},
		keyConcs:  map[int64]int{501: 4, 502: 2},
		userLoads: map[int64]*service.UserLoadInfo{101: {UserID: 101, CurrentConcurrency: 6, WaitingCount: 2}},
	}
	cc2 := cat.concurrencyWithSource(context.Background(), activeSrc, []int64{1}, true)
	if activeSrc.queryCalls != 1 || !slices.Equal(activeSrc.queriedUIDs, []int64{101}) || activeSrc.keyCalls != 1 || activeSrc.userCalls != 1 {
		t.Fatalf("应仅按活跃用户查询并批查: %+v", activeSrc)
	}
	if cc2.GroupSlots[1] != 6 || cc2.GroupKeys[1] != 2 || cc2.GroupUsers[1] != 1 {
		t.Fatalf("分组并发计数错误: %+v", cc2)
	}
	if len(cc2.RealtimeUsers[1]) != 1 || cc2.RealtimeUsers[1][0].Waiting != 2 || math.Abs(cc2.RealtimeUsers[1][0].LoadRate-100) > 0.1 {
		t.Fatalf("realtime_users 计算错误: %+v", cc2.RealtimeUsers[1])
	}
}

type failingConfigStore struct{ err error }

func (f failingConfigStore) LoadConfig(context.Context) (Config, int64, error) {
	return Config{}, 0, f.err
}
func (f failingConfigStore) SaveConfig(context.Context, Config, int64) (int64, error) {
	return 0, f.err
}

func TestHandlerOverview_WindowParamAndErrorPropagation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. 内部错误应返回 500 通用错误，不吞错误也不泄露底层细节
	hErr := &Handler{S: &Service{Config: failingConfigStore{err: errors.New("pq: relation missing")}}}
	rErr := gin.New()
	rErr.GET("/overview", hErr.overview)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/overview?window=3600", nil)
	rErr.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("期望 500，得到 %d: %s", w.Code, w.Body.String())
	}
	if contains(w.Body.String(), "pq:") {
		t.Fatalf("不应将内部 SQL 错误暴露给客户端: %s", w.Body.String())
	}

	// 2. 正常请求支持 ?window=900|3600|86400（未知值回落 900）
	now := time.Now().UTC()
	st := diagTestState(now, testCatalog(), testTraffic(now, row(10, "a", 25)))
	hOK := &Handler{S: &Service{
		Config: obsConfig{DefaultConfig()},
		Snap:   &Snapshotter{last: &Snapshot{At: now, Catalog: st.cat, Traffic: st.tr}},
		Detect: &DetectionLoader{last: st.det, at: now},
		Rules:  &restoreRules{},
	}}
	rOK := gin.New()
	rOK.GET("/overview", hOK.overview)
	rOK.GET("/overview/groups/:id", hOK.overviewGroup)

	for _, tc := range []struct {
		q    string
		want int
	}{
		{"", 900},
		{"?window=3600", 3600},
		{"?window=86400", 86400},
		{"?window=999", 900},
	} {
		rec := httptest.NewRecorder()
		rOK.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/overview"+tc.q, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", tc.q, rec.Code, rec.Body.String())
		}
		var body struct {
			Data Overview `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Data.WindowSec != tc.want {
			t.Fatalf("window %s: want %d, got %d", tc.q, tc.want, body.Data.WindowSec)
		}
	}

	// 3. 不存在的分组返回 404
	rec404 := httptest.NewRecorder()
	rOK.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/overview/groups/999?window=3600", nil))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("不存在分组应返回 404, got %d: %s", rec404.Code, rec404.Body.String())
	}
}

func TestWeightedMedianTTFT_SlowReasoningTailDoesNotPullMedian(t *testing.T) {
	// 85% 请求为 1500ms，15% 慢推理模型为 50000ms（或 300000ms）→ 加权中位数必须仍为 1500ms (1.5s)
	med := weightedMedianMs([]weightedSample{
		{val: 50000, weight: 15},
		{val: 1500, weight: 85},
	})
	if med == nil || !near(*med, 1500.0) {
		t.Fatalf("85%% 1.5s + 15%% 50s 加权中位数应为 1500ms，实际=%v", med)
	}

	// 验证 24h st.tr 直接按 (bucket, account, model) 汇总，不被 Agg.Add 均值污染
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()
	cat := testCatalog()
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "claude-sonnet"}, Agg: Agg{Requests: 85, TTFTN: 85, P50N: 85, TTFTP50: 1500}},
		{Bucket: nb - 3600, TKey: TKey{Group: 1, Account: 10, Model: "claude-opus-thinking"}, Agg: Agg{Requests: 15, TTFTN: 15, P50N: 15, TTFTP50: 300000}},
	})
	st := diagTestState(now, cat, tr)
	ov, err := (&Service{}).overviewOf(context.Background(), st, 86400)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Groups) != 1 || ov.Groups[0].TTFTMs == nil || !near(*ov.Groups[0].TTFTMs, 1500.0) {
		t.Fatalf("OverviewGroup.TTFTMs 应为 1500ms 而非被慢模型拉高: %+v", ov.Groups)
	}
}

func TestCacheRate_ExcludesNonCacheable_NilWhenZero_CatchesDropAndSpread(t *testing.T) {
	// 1. 纯不可缓存模型 (24h CacheRead == 0 && cur CacheRead == 0) 必须排除，CacheRate 必须为 nil (JSON null)
	var gNonCache OverviewGroup
	populateOverviewGroupMetrics(&gNonCache, overviewMetricsInput{
		Cur:         Agg{Requests: 40, CacheRead: 0, CacheTotal: 80000},
		CurByModel:  map[string]Agg{"o1-pro": {Requests: 40, CacheRead: 0, CacheTotal: 80000}},
		BaseByModel: map[string]Agg{"o1-pro": {Requests: 100, CacheRead: 0, CacheTotal: 200000}},
	})
	if gNonCache.CacheRate != nil || gNonCache.CacheTotal != 0 || gNonCache.CacheAlert {
		t.Fatalf("不可缓存模型应排除且 CacheRate=nil: %+v", gNonCache)
	}
	rawNonCache, err := json.Marshal(gNonCache)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(rawNonCache), `"cache_rate":null`) {
		t.Fatalf("CacheTotal==0 时 cache_rate 必须序列化为 null: %s", string(rawNonCache))
	}

	// 2. 混合场景：o1 不可缓存 (0/100k)，sonnet 可缓存 (80k/100k -> 80%) → 组命中率应为 80%，不能被 o1 稀释成 40%
	var gMixed OverviewGroup
	populateOverviewGroupMetrics(&gMixed, overviewMetricsInput{
		Cur: Agg{Requests: 100, CacheRead: 80000, CacheTotal: 200000},
		CurByModel: map[string]Agg{
			"o1":     {Requests: 50, CacheRead: 0, CacheTotal: 100000},
			"sonnet": {Requests: 50, CacheRead: 80000, CacheTotal: 100000},
		},
		BaseByModel: map[string]Agg{
			"o1":     {Requests: 50, CacheRead: 0, CacheTotal: 100000},
			"sonnet": {Requests: 50, CacheRead: 80000, CacheTotal: 100000},
		},
	})
	if gMixed.CacheRate == nil || !near(*gMixed.CacheRate, 80.0) || gMixed.CacheTotal != 100000 || gMixed.CacheAlert {
		t.Fatalf("不可缓存模型不应稀释可缓存模型的命中率: %+v", gMixed)
	}

	// 3. 24h CacheRead > 0 但当前跌到 0% (CacheTotal >= 50k) -> 不能排除，必须报跌至 0.0%
	var gDropZero OverviewGroup
	populateOverviewGroupMetrics(&gDropZero, overviewMetricsInput{
		Cur:         Agg{Requests: 40, CacheRead: 0, CacheTotal: 60000},
		CurByModel:  map[string]Agg{"sonnet": {Requests: 40, CacheRead: 0, CacheTotal: 60000}},
		BaseByModel: map[string]Agg{"sonnet": {Requests: 100, CacheRead: 45000, CacheTotal: 60000}},
	})
	if gDropZero.CacheRate == nil || !near(*gDropZero.CacheRate, 0.0) || !gDropZero.CacheAlert || gDropZero.CacheAlertModel != "sonnet" {
		t.Fatalf("平时有缓存但当前跌至 0%% 必须保留并触发告警: %+v", gDropZero)
	}
	if !contains(gDropZero.CacheAlertText, "sonnet 跌至 0.0%（平时 75.0%）") {
		t.Fatalf("CacheAlertText 不符: %q", gDropZero.CacheAlertText)
	}

	// 4. 组内差异 > 25pp 且无跌落告警时显示「主力 <topModel> <pct>%」
	var gSpread OverviewGroup
	populateOverviewGroupMetrics(&gSpread, overviewMetricsInput{
		Cur: Agg{Requests: 100, CacheRead: 110000, CacheTotal: 200000},
		CurByModel: map[string]Agg{
			"claude-sonnet": {Requests: 70, CacheRead: 96000, CacheTotal: 120000}, // 80%
			"claude-haiku":  {Requests: 30, CacheRead: 16000, CacheTotal: 80000},  // 20%
		},
		BaseByModel: map[string]Agg{
			"claude-sonnet": {Requests: 70, CacheRead: 96000, CacheTotal: 120000},
			"claude-haiku":  {Requests: 30, CacheRead: 16000, CacheTotal: 80000},
		},
	})
	if gSpread.CacheAlert || gSpread.CacheSpreadText != "主力 claude-sonnet 80.0%" {
		t.Fatalf("组内缓存差异 > 25pp 应提示主力模型: %+v", gSpread)
	}
}

func TestPerModelBaseline_NoFalseAlarmOnMixShift_AndCulpritNaming(t *testing.T) {
	// 1. 模型结构切换（Mix Shift）：model-a 平时 90%缓存/1s TTFT/60 tok/s，model-b 平时 10%缓存/4s TTFT/25 tok/s
	// 当前流量从 80/20 切换为 20/80，但每个模型自身指标完全未变 → 不得误报 CacheAlert / TTFTAlert / TPSAlert
	var gMix OverviewGroup
	populateOverviewGroupMetrics(&gMix, overviewMetricsInput{
		Cur: Agg{
			Requests: 100, OutTokens: 5000, GenMs: 166667, TPSN: 100,
			TTFTN: 100, P50N: 100, CacheRead: 260000, CacheTotal: 1000000,
		},
		CurByModel: map[string]Agg{
			"model-a": {Requests: 20, OutTokens: 1200, GenMs: 20000, TPSN: 20, TTFTN: 20, P50N: 20, TTFTP50: 1000, CacheRead: 180000, CacheTotal: 200000},
			"model-b": {Requests: 80, OutTokens: 4000, GenMs: 160000, TPSN: 80, TTFTN: 80, P50N: 80, TTFTP50: 4000, CacheRead: 80000, CacheTotal: 800000},
		},
		BaseByModel: map[string]Agg{
			"model-a": {Requests: 80, OutTokens: 4800, GenMs: 80000, TPSN: 80, TTFTN: 80, P50N: 80, TTFTP50: 1000, CacheRead: 720000, CacheTotal: 800000},
			"model-b": {Requests: 20, OutTokens: 1000, GenMs: 40000, TPSN: 20, TTFTN: 20, P50N: 20, TTFTP50: 4000, CacheRead: 20000, CacheTotal: 200000},
		},
		CurTTFTAll: []weightedSample{{val: 1000, weight: 20}, {val: 4000, weight: 80}},
		CurTTFTByModel: map[string][]weightedSample{
			"model-a": {{val: 1000, weight: 20}},
			"model-b": {{val: 4000, weight: 80}},
		},
		BaseTTFTByModel: map[string][]weightedSample{
			"model-a": {{val: 1000, weight: 80}},
			"model-b": {{val: 4000, weight: 20}},
		},
	})
	if gMix.CacheAlert || gMix.TTFTAlert || gMix.TPSAlert {
		t.Fatalf("模型流量占比变化但各模型自身指标未退化时不得误报: %+v", gMix)
	}

	// 2. 真实退化：model-b TTFT >= 2x && +3s, TPS 降 > 35%, Cache 跌 > 15pp → 准确点名 model-b
	var gReg OverviewGroup
	populateOverviewGroupMetrics(&gReg, overviewMetricsInput{
		Cur: Agg{
			Requests: 100, OutTokens: 4000, GenMs: 200000, TPSN: 100,
			TTFTN: 100, P50N: 100, CacheRead: 190000, CacheTotal: 300000,
		},
		CurByModel: map[string]Agg{
			"model-a": {Requests: 70, OutTokens: 3000, GenMs: 50000, TPSN: 70, TTFTN: 70, P50N: 70, TTFTP50: 1000, CacheRead: 180000, CacheTotal: 200000},
			"model-b": {Requests: 30, OutTokens: 1000, GenMs: 100000, TPSN: 30, TTFTN: 30, P50N: 30, TTFTP50: 9500, CacheRead: 10000, CacheTotal: 100000}, // 10 tok/s, 10% cache, 9.5s TTFT
		},
		BaseByModel: map[string]Agg{
			"model-a": {Requests: 70, OutTokens: 3000, GenMs: 50000, TPSN: 70, TTFTN: 70, P50N: 70, TTFTP50: 1000, CacheRead: 180000, CacheTotal: 200000},
			"model-b": {Requests: 30, OutTokens: 3000, GenMs: 100000, TPSN: 30, TTFTN: 30, P50N: 30, TTFTP50: 2000, CacheRead: 80000, CacheTotal: 100000}, // 30 tok/s, 80% cache, 2.0s TTFT
		},
		CurTTFTAll: []weightedSample{{val: 1000, weight: 70}, {val: 9500, weight: 30}},
		CurTTFTByModel: map[string][]weightedSample{
			"model-a": {{val: 1000, weight: 70}},
			"model-b": {{val: 9500, weight: 30}},
		},
		BaseTTFTByModel: map[string][]weightedSample{
			"model-a": {{val: 1000, weight: 70}},
			"model-b": {{val: 2000, weight: 30}},
		},
	})
	if !gReg.TTFTAlert || gReg.TTFTAlertModel != "model-b" || gReg.TTFTAlertText != "model-b 慢至 9.5s" {
		t.Fatalf("TTFT 退化归因错误: %+v", gReg)
	}
	if !gReg.TPSAlert || gReg.TPSAlertModel != "model-b" || gReg.TPSAlertText != "model-b 降至 10.0 tok/s" {
		t.Fatalf("TPS 退化归因错误: %+v", gReg)
	}
	if !gReg.CacheAlert || gReg.CacheAlertModel != "model-b" || gReg.CacheAlertText != "model-b 跌至 10.0%（平时 80.0%）" {
		t.Fatalf("Cache 退化归因错误: %+v", gReg)
	}
}

func TestOverviewGroup_NoPseudoMetrics_DeadAndFallbackLanes_ReasonsDedup(t *testing.T) {
	// 1. JSON 不得包含 rescued, rescue_rate, capacity, ttft_p90_ms；数组字段不为 null
	g := OverviewGroup{
		ID:              1,
		Name:            "grp",
		Platform:        "anthropic",
		Serving:         2,
		Accounts:        2,
		DeadLanes:       1,
		DeadModels:      []string{"claude-opus"},
		ClientTotal:     100,
		ClientFail:      15,
		ClientFailRate:  15.0,
		GuardedAccounts: []GuardedAcc{},
		TopModels:       []OverviewModelStat{},
	}
	judgeOverviewGroup(&g)
	if g.Level != "bad" || g.Verdict != "线路无可用账号" || !contains(g.Summary, "claude-opus") {
		t.Fatalf("DeadLanes > 0 应判 bad 线路无可用账号: %+v", g)
	}
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, forbidden := range []string{`"rescued"`, `"rescue_rate"`, `"capacity"`, `"ttft_p90_ms"`} {
		if contains(s, forbidden) {
			t.Fatalf("OverviewGroup JSON 不得包含伪指标 %s: %s", forbidden, s)
		}
	}
	for _, nullField := range []string{`"guarded_accounts":null`, `"top_models":null`, `"reasons":null`} {
		if contains(s, nullField) {
			t.Fatalf("OverviewGroup JSON 数组字段不得为 null (%s): %s", nullField, s)
		}
	}

	// 2. FallbackLanes > 0 应判 warn 仅零权重兜底
	gFallback := OverviewGroup{ID: 2, Serving: 1, Accounts: 1, FallbackLanes: 1, ClientTotal: 5}
	judgeOverviewGroup(&gFallback)
	if gFallback.Level != "warn" || gFallback.Verdict != "仅零权重兜底" {
		t.Fatalf("FallbackLanes > 0 应判 warn 仅零权重兜底: %+v", gFallback)
	}

	// 3. Summary 和 Reasons 不得重复「失败率 X%（a/b）」
	gFail := OverviewGroup{ID: 3, Serving: 2, Accounts: 2, ClientTotal: 100, ClientFail: 12, ClientFailRate: 12.0}
	judgeOverviewGroup(&gFail)
	if gFail.Summary != "失败率 12.0%（12/100）" {
		t.Fatalf("Summary 不符: %q", gFail.Summary)
	}
	for _, r := range gFail.Reasons {
		if r == gFail.Summary || contains(r, "失败率 12.0%（12/100）") {
			t.Fatalf("Reasons 不得与 Summary 重复: summary=%q reasons=%v", gFail.Summary, gFail.Reasons)
		}
	}
}

func TestOverview_R3GateModeFallback_JudgeAndServingAccountIDs(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	mk := func(id int64, status string, sched bool) *CatAccount {
		return &CatAccount{
			ID: id, Name: "acc" + itoa(id), Platform: "anthropic", Type: "apikey",
			Status: status, Schedulable: sched, Concurrency: 4, Groups: []int64{1},
			creds: map[string]any{"model_mapping": map[string]any{"a": "a"}},
			memo:  &sync.Map{}, Models: []string{"a"}, CredKey: "k" + itoa(id),
		}
	}

	// 1. GateModeFallback 耗尽计数进 BlockedAccounts (okServ=false, gate_balance_fallback / gate_key_fallback)，
	//    且 1 serving + N disabled 不误报「仅单账号可用」
	cat1 := &Catalog{
		Accounts: map[int64]*CatAccount{
			10: mk(10, "active", true),    // 正常 serving
			11: mk(11, "active", true),    // GateModeFallback balance empty -> BlockedAccounts
			12: mk(12, "active", true),    // GateModeFallback key empty -> BlockedAccounts
			13: mk(13, "disabled", false), // 非在岗停用账号 -> 彻底不计入 Accounts / ServingAccountIDs
		},
		Groups:   map[int64]*CatGroup{1: {ID: 1, Name: "g1", Platform: "anthropic", Status: "active", Accounts: []int64{10, 11, 12, 13}}},
		GroupIDs: []int64{1},
	}
	gate := NewAccountGate()
	gate.now = func() time.Time { return now }
	gate.SetConfig(GateConfig{Enabled: true, Mode: GateModeFallback, StaleSeconds: 3600})
	gate.Set([]GateState{
		{AccountID: 11, Kind: GateKindBalance, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll},
		{AccountID: 12, Kind: GateKindKey, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll},
	})
	st1 := diagTestState(now, cat1, testTraffic(now, row(10, "a", 30)))
	svc := &Service{GateLayer: gate}

	// 校验 groupAccountStatus 返回 gate_balance_fallback / gate_key_fallback
	if ok, reason := svc.groupAccountStatus(st1, nil, 1, cat1.Accounts[11], gate.Config(), gate.States(), true); ok || reason != "gate_balance_fallback" {
		t.Fatalf("GateModeFallback 余额空应返回 false + gate_balance_fallback: ok=%v reason=%q", ok, reason)
	}
	if ok, reason := svc.groupAccountStatus(st1, nil, 1, cat1.Accounts[12], gate.Config(), gate.States(), true); ok || reason != "gate_key_fallback" {
		t.Fatalf("GateModeFallback Key 失效应返回 false + gate_key_fallback: ok=%v reason=%q", ok, reason)
	}

	ov1, err := svc.overviewOf(context.Background(), st1, 86400)
	if err != nil {
		t.Fatal(err)
	}
	g := ov1.Groups[0]
	if g.Serving != 1 || g.BlockedAccounts != 2 || g.ZeroAccounts != 0 || g.Accounts != 3 ||
		g.Accounts != g.Serving+g.BlockedAccounts+g.ZeroAccounts {
		t.Fatalf("GateModeFallback 组口径错误: %+v", g)
	}
	if !slices.Equal(ov1.ServingAccountIDs, []int64{10, 11, 12}) {
		t.Fatalf("ServingAccountIDs 应剔除 disabled 账号 13 并按 ID 排序: %+v", ov1.ServingAccountIDs)
	}

	// 2. 1 serving + N disabled（组内仅剩 1 个在岗账号）：Accounts=1, Serving=1，不得触发「仅单账号可用」
	catSingle := &Catalog{
		Accounts: map[int64]*CatAccount{
			10: mk(10, "active", true),
			11: mk(11, "disabled", false),
			12: mk(12, "active", false),
		},
		Groups:   map[int64]*CatGroup{1: {ID: 1, Name: "g-single", Platform: "anthropic", Status: "active", Accounts: []int64{10, 11, 12}}},
		GroupIDs: []int64{1},
	}
	ovSingle, err := (&Service{}).overviewOf(context.Background(), diagTestState(now, catSingle, testTraffic(now, row(10, "a", 30))), 86400)
	if err != nil {
		t.Fatal(err)
	}
	gs := ovSingle.Groups[0]
	if gs.Accounts != 1 || gs.Serving != 1 || gs.Level != "good" || gs.Verdict != "运行正常" {
		t.Fatalf("1 serving + N disabled 不应误报仅单账号可用: %+v", gs)
	}

	// 3. 0 serving + >=1 zero（即使 FallbackLanes == 0）不得报「无可用账号」，应回落到「仅零权重兜底」
	gZeroOnly := OverviewGroup{ID: 2, Serving: 0, ZeroAccounts: 2, Accounts: 2, FallbackLanes: 0, ClientTotal: 25}
	judgeOverviewGroup(&gZeroOnly)
	if gZeroOnly.Level != "warn" || gZeroOnly.Verdict != "仅零权重兜底" || gZeroOnly.Summary != "绑定 2 个在岗账号，当前均为零权重兜底" {
		t.Fatalf("0 serving + >=1 zero (FallbackLanes=0) 应判 warn 仅零权重兜底: %+v", gZeroOnly)
	}

	// 4. 全为非在岗账号时，Overview.ServingAccountIDs 必须序列化为 [] 而非 null
	catEmpty := &Catalog{
		Accounts: map[int64]*CatAccount{10: mk(10, "disabled", false)},
		Groups:   map[int64]*CatGroup{1: {ID: 1, Name: "g-empty", Platform: "anthropic", Status: "active", Accounts: []int64{10}}},
		GroupIDs: []int64{1},
	}
	ovEmpty, err := (&Service{}).overviewOf(context.Background(), diagTestState(now, catEmpty, testTraffic(now)), 86400)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(ovEmpty)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(raw), `"serving_account_ids":[]`) {
		t.Fatalf("0 个在岗账号时 serving_account_ids 必须序列化为 [] 而非 null: %s", string(raw))
	}
}
