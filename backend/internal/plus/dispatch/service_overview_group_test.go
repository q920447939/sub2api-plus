//go:build unit

package dispatch

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func laneOf(d *GroupDetail, model string) *GroupLane {
	for i := range d.Lanes {
		if d.Lanes[i].Model == model {
			return &d.Lanes[i]
		}
	}
	return nil
}

func laneRowOf(l *GroupLane, id int64) *GroupLaneRow {
	for i := range l.Rows {
		if l.Rows[i].AccountID == id {
			return &l.Rows[i]
		}
	}
	return nil
}

func groupAccOf(d *GroupDetail, id int64) *GroupAccount {
	for i := range d.Accounts {
		if d.Accounts[i].AccountID == id {
			return &d.Accounts[i]
		}
	}
	return nil
}

// 线路 a（两个账号都能接，没设权重 → 目标 50 / 50，实际 60 / 40）；线路 b 只有账号 10 能接
func TestGroupDetailShowsShareDeviation(t *testing.T) {
	now := time.Now()
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 60), row(11, "a", 40), row(10, "b", 100))}
	d, err := (&Service{}).groupDetailOf(st, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Lanes) != 2 {
		t.Fatalf("应该有两条有流量的线路：%+v", d.Lanes)
	}
	a := laneOf(d, "a")
	if a == nil || len(a.Rows) != 2 {
		t.Fatalf("线路 a 应该有两个账号：%+v", a)
	}
	r10 := laneRowOf(a, 10)
	if r10 == nil || !near(r10.Target, 50) || !near(r10.Actual, 60) || !near(r10.Dev, 10) {
		t.Fatalf("账号 10 目标 50、实际 60、偏差 +10：%+v", r10)
	}
	if !a.Bad || a.MaxDev < devWarn {
		t.Fatalf("偏差达到 10 个百分点，线路 a 应该排前面：%+v", a)
	}
	b := laneOf(d, "b")
	if b == nil || len(b.Rows) != 1 || !near(b.Rows[0].Target, 100) || b.Bad {
		t.Fatalf("线路 b 只有账号 10，目标 100、没有偏差：%+v", b)
	}
	s10, s11 := groupAccOf(d, 10), groupAccOf(d, 11)
	if s10 == nil || s11 == nil || !near(s10.Target, 75) || !near(s10.Actual, 80) || !near(s11.Target, 25) || !near(s11.Actual, 20) {
		t.Fatalf("摘要按线路请求量折算：10 目标 75 实际 80，11 目标 25 实际 20：%+v %+v", s10, s11)
	}
	if s10.OffLanes != 1 || s11.OffLanes != 1 {
		t.Fatalf("线路 a 偏差大，两个账号各算一条：%+v %+v", s10, s11)
	}
}

// 零权重又没有流量的账号收成一栏，不占一行；摘要里它的目标份额是 0，状态是零权重
func TestGroupDetailCollapsesIdleZeroWeight(t *testing.T) {
	now := time.Now()
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 100)),
		rules: []Rule{{AccountID: 11, GroupID: 1, Weight: 0, Source: SourceAuto}}}
	d, err := (&Service{}).groupDetailOf(st, 1)
	if err != nil {
		t.Fatal(err)
	}
	a := laneOf(d, "a")
	if a == nil || len(a.Rows) != 1 || len(a.Idle) != 1 || a.Idle[0] != 11 {
		t.Fatalf("账号 11 零权重又没有流量，应该收进 Idle：%+v", a)
	}
	s := groupAccOf(d, 11)
	if s == nil || s.OK+s.Fail != 0 || !near(s.Target, 0) || !slices.Contains(s.States, StateZero) {
		t.Fatalf("摘要里账号 11 目标 0、状态零权重：%+v", s)
	}
	if d.Group.ZeroAccounts != 1 {
		t.Fatalf("分组里应该有 1 个零权重账号：%+v", d.Group)
	}
	// 页面要写「为什么没流量」，所以收起来的账号也要带上权重来源和状态
	if len(a.IdleRows) != 1 || a.IdleRows[0].AccountID != 11 || a.IdleRows[0].BaseSource != SourceAuto || a.IdleRows[0].State != StateZero {
		t.Fatalf("收起来的零权重账号要带明细（来源是自动权重、状态零权重）：%+v", a.IdleRows)
	}
}

func TestGroupDetailUnknownGroup(t *testing.T) {
	now := time.Now()
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now)}
	if _, err := (&Service{}).groupDetailOf(st, 99); err != ErrNotFound {
		t.Fatalf("不存在的分组应该返回 ErrNotFound：%v", err)
	}
}

// 实际份额与当前选定时间窗对齐：24h (groupDetailOf) 看近 24h 全量，1h (windowSec=3600) 看最近 1h
func TestGroupDetailActualIsRecent(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	old := row(10, "a", 1000)
	old.Bucket = now.UTC().Truncate(time.Hour).Add(-10 * time.Hour).Unix()
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now, old, row(11, "a", 50))}

	// 24h 窗口：Actual 应与 24h 全量对齐（10 号 95.2%，11 号 4.8%）
	d24, err := (&Service{}).groupDetailOf(st, 1)
	if err != nil {
		t.Fatal(err)
	}
	a24 := laneOf(d24, "a")
	r10_24, r11_24 := laneRowOf(a24, 10), laneRowOf(a24, 11)
	if r10_24 == nil || r11_24 == nil || !near(r10_24.Actual, 95.2) || !near(r11_24.Actual, 4.8) {
		t.Fatalf("24h 窗口 Actual 应与 24h 对齐：10 号 95.2%%、11 号 4.8%%：%+v %+v", r10_24, r11_24)
	}
	if !near(r10_24.Actual, r10_24.Actual24) || !near(r11_24.Actual, r11_24.Actual24) {
		t.Fatalf("24h 窗口 Actual 应等于 Actual24：%+v %+v", r10_24, r11_24)
	}
	if !near(r11_24.Dev, r11_24.Actual-r11_24.Target) {
		t.Fatalf("24h 偏差按 24h 实际份额算：%+v", r11_24)
	}

	// 1h 窗口（无 DB 时回退到 st.tr 近 1h）：最近全是 11 号在接 -> 10 号 0%、11 号 100%
	d1h, err := (&Service{}).groupDetailWithWindow(context.Background(), st, 1, 3600)
	if err != nil {
		t.Fatal(err)
	}
	a1h := laneOf(d1h, "a")
	r10, r11 := laneRowOf(a1h, 10), laneRowOf(a1h, 11)
	if r10 == nil || r11 == nil || !near(r10.Actual, 0) || !near(r11.Actual, 100) {
		t.Fatalf("1h 窗口最近全是 11 号在接：10 号 0%%、11 号 100%%：%+v %+v", r10, r11)
	}
	if r10.Actual24 < 90 || r11.Actual24 > 10 {
		t.Fatalf("近 24 小时的份额另给（10 号约 95%%）：%+v %+v", r10, r11)
	}
	if !near(r11.Dev, r11.Actual-r11.Target) {
		t.Fatalf("1h 偏差按 1h 实际份额算：%+v", r11)
	}
}

func TestGroupDetail_TrendExcludesNonCacheable_MedianTTFT_AndNilCache(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	curUTC := now.UTC().Truncate(time.Hour).Unix()

	cat := testCatalog()
	tr := NewTrafficSet(now, []TRow{
		// 当前小时：非缓存模型 o1 (0/50k) + 可缓存模型 sonnet (40k/50k = 80%)，85% 1.2s + 15% 40s
		{Bucket: curUTC, TKey: TKey{Group: 1, Account: 10, Model: "o1"}, Agg: Agg{
			Requests: 15, TTFTN: 15, P50N: 15, TTFTP50: 40000, CacheRead: 0, CacheTotal: 50000,
		}},
		{Bucket: curUTC, TKey: TKey{Group: 1, Account: 10, Model: "sonnet"}, Agg: Agg{
			Requests: 85, TTFTN: 85, P50N: 85, TTFTP50: 1200, CacheRead: 40000, CacheTotal: 50000,
		}},
		// 前 1 小时只有非缓存模型 o1 → 趋势点 CacheRate 应为 nil (null)
		{Bucket: curUTC - 3600, TKey: TKey{Group: 1, Account: 10, Model: "o1"}, Agg: Agg{
			Requests: 20, TTFTN: 20, P50N: 20, TTFTP50: 1000, CacheRead: 0, CacheTotal: 30000,
		}},
	})
	st := diagTestState(now, cat, tr)
	d, err := (&Service{}).groupDetailOf(st, 1)
	if err != nil {
		t.Fatal(err)
	}

	// GroupDetail.Group 必须与 Overview 口径一致
	if d.Group.TTFTMs == nil || !near(*d.Group.TTFTMs, 1200.0) {
		t.Fatalf("Group.TTFTMs 应为加权中位数 1200ms: %+v", d.Group.TTFTMs)
	}
	if d.Group.CacheRate == nil || !near(*d.Group.CacheRate, 80.0) {
		t.Fatalf("Group.CacheRate 应排除 o1 后为 80.0%%: %+v", d.Group.CacheRate)
	}

	// TrendPoint[23] (curUTC): TTFTMs=1200, CacheRate=80%, CacheTotal=50000 (排除 o1)
	pCur := d.Trend.Points[23]
	if pCur.TTFTMs == nil || !near(*pCur.TTFTMs, 1200.0) {
		t.Fatalf("TrendPoint.TTFTMs 应为 1200ms: %+v", pCur)
	}
	if pCur.CacheRate == nil || !near(*pCur.CacheRate, 80.0) || pCur.CacheTotal != 50000 {
		t.Fatalf("TrendPoint 应排除 24h 零缓存模型 o1: %+v", pCur)
	}
	// TrendPoint[22] (curUTC - 3600): 只有非缓存模型 o1 -> CacheRate 必须为 nil (JSON null)
	pPrev := d.Trend.Points[22]
	if pPrev.CacheRate != nil || pPrev.CacheTotal != 0 {
		t.Fatalf("仅非缓存模型的小时点 CacheRate 应为 nil, CacheTotal=0: %+v", pPrev)
	}
	raw, err := json.Marshal(d.Trend)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, "ttft_p90_ms") || !strings.Contains(s, `"cache_rate":null`) {
		t.Fatalf("Trend JSON 应含 ttft_ms 与 cache_rate:null 且不含 ttft_p90_ms: %s", s)
	}
}

func TestGroupDetail_LanesWindowSync_AndFallbackDeadLane(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()

	cat := testCatalog()
	cat.Accounts[10].Models = []string{"a", "b"}
	cat.Accounts[10].creds = map[string]any{"model_mapping": map[string]any{"a": "a", "b": "b"}}
	// 24h traffic: a=100 reqs, b=50 reqs
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb - 3600, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 100, TTFTN: 100, P50N: 100, TTFTP50: 1000, CacheRead: 8000, CacheTotal: 10000}},
		{Bucket: nb - 3600, TKey: TKey{Group: 1, Account: 10, Model: "b"}, Agg: Agg{Requests: 50, TTFTN: 50, P50N: 50, TTFTP50: 2000}},
	})
	st := diagTestState(now, cat, tr)

	// 使用 sqlmock 验证 15m (900) 与 1h (3600) 窄窗口 Lanes 同步 + found==false Dead 回退线路
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	usageCols := []string{"group_id", "account_id", "model", "n", "p90", "tn", "p50", "ot", "gm", "tps_n", "cr", "ct", "prev_cr", "prev_ct"}
	errCols := []string{"group_id", "account_id", "model", "status_code", "upstream_status_code", "error_type", "error_owner", "error_source", "error_phase", "msg", "up_msg", "err_msg", "up_errs"}

	// 15m window mock: a has 12 reqs (TTFT 1500ms, Cache 90%), orphan-model has 0 reqs + 3 errors (no serving candidate -> Dead+Bad fallback lane)
	mock.ExpectQuery("WITH cur AS").WillReturnRows(
		sqlmock.NewRows(usageCols).
			AddRow(int64(1), int64(10), "a", int64(12), 1800.0, int64(12), 1500.0, int64(600), int64(15000), int64(10), int64(9000), int64(10000), int64(0), int64(0)),
	)
	mock.ExpectQuery("FROM ops_error_logs o").WillReturnRows(
		sqlmock.NewRows(errCols).
			AddRow(int64(1), int64(0), "orphan-model", 503, 0, "account_pool_unavailable", "platform", "routing", "routing", "No available accounts", "", "", "[]").
			AddRow(int64(1), int64(0), "orphan-model", 503, 0, "account_pool_unavailable", "platform", "routing", "routing", "No available accounts", "", "", "[]").
			AddRow(int64(1), int64(0), "orphan-model", 503, 0, "account_pool_unavailable", "platform", "routing", "routing", "No available accounts", "", "", "[]"),
	)
	mock.ExpectQuery("SELECT user_id").WillReturnRows(sqlmock.NewRows([]string{"user_id", "requests", "total_tokens", "cost_usd"}))
	mock.ExpectQuery("SELECT o.user_id").WillReturnRows(sqlmock.NewRows([]string{"user_id", "s", "us", "t", "ow", "src", "ph", "m"}))

	svc := &Service{DB: db}
	d15, err := svc.groupDetailWithWindow(context.Background(), st, 1, 900)
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	// 验证 15m Lanes 严格同步 900s 数据（非 24h 的 100/50）
	la := laneOf(d15, "a")
	if la == nil || la.OK != 12 || la.Fail != 0 || la.TTFTMs == nil || !near(*la.TTFTMs, 1500.0) || la.CacheRate == nil || !near(*la.CacheRate, 90.0) {
		t.Fatalf("15m 窗口 lane a 未严格同步窄窗口指标: %+v", la)
	}
	r10 := laneRowOf(la, 10)
	if r10 == nil || r10.OK != 12 {
		t.Fatalf("15m 窗口 GroupLaneRow.OK 应同步为 12: %+v", r10)
	}
	lb := laneOf(d15, "b")
	if lb == nil || lb.OK != 0 || lb.Fail != 0 || lb.CacheRate != nil || !lb.NoRecent || lb.MaxDev != 0 {
		t.Fatalf("15m 窗口无流量的 lane b 应显示 0 请求且 CacheRate=nil, NoRecent=true, MaxDev=0: %+v", lb)
	}
	if r10b := laneRowOf(lb, 10); r10b == nil || r10b.Actual != 0 || r10b.Dev != 0 {
		t.Fatalf("15m 无流量 lane b 的账号行 Actual=0 且 Dev=0: %+v", r10b)
	}
	lo := laneOf(d15, "orphan-model")
	if lo == nil || !lo.Dead || !lo.Bad || lo.Fail != 3 || !near(lo.ClientFailRate, 100.0) {
		t.Fatalf("l.explain found==false 但有窄窗口流量时应生成 Dead+Bad 线路: %+v", lo)
	}

	// 验证 24h (86400) 返回 24h 数据 (100 / 50)
	d24, err := (&Service{}).groupDetailWithWindow(context.Background(), st, 1, 86400)
	if err != nil {
		t.Fatal(err)
	}
	la24 := laneOf(d24, "a")
	if la24 == nil || la24.OK != 100 || la24.TTFTMs == nil || !near(*la24.TTFTMs, 1000.0) {
		t.Fatalf("24h 窗口 lane a 应为 100 次 / 1000ms: %+v", la24)
	}
}

func TestGroupDetail_AccountAttributionsIncludesAllBoundZeroRequestAccounts(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	cat := testCatalog()
	mk := func(id int64, status string, sched bool) *CatAccount {
		return &CatAccount{
			ID: id, Name: "acc" + itoa(id), Platform: "anthropic", Type: "apikey",
			Status: status, Schedulable: sched, Concurrency: 5, Groups: []int64{1},
			creds: map[string]any{"model_mapping": map[string]any{"a": "a"}},
			memo:  &sync.Map{}, Models: []string{"a"}, CredKey: "k" + itoa(id),
		}
	}
	cat.Accounts[12] = mk(12, "disabled", false) // 停用
	cat.Accounts[13] = mk(13, "active", true)    // gate 拦截
	cat.Accounts[14] = mk(14, "active", true)    // guard 暂停
	cat.Accounts[15] = mk(15, "active", true)    // 零权重
	cat.Groups[1].Accounts = []int64{10, 11, 12, 13, 14, 15}

	gate := NewAccountGate()
	gate.now = func() time.Time { return now }
	gate.SetConfig(GateConfig{Enabled: true, Mode: GateModeBlock, StaleSeconds: 3600})
	gate.Set([]GateState{{AccountID: 13, Kind: GateKindKey, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll}})

	rules := []Rule{{AccountID: 15, GroupID: 1, Model: "", Weight: 0, Source: SourceManual}}
	st := diagTestState(now, cat, testTraffic(now, row(10, "a", 50)), rules...)
	until := now.Add(5 * time.Minute)
	st.guard[14] = []GuardTag{{Model: "a", Kind: "avoid", Until: &until}}

	d, err := (&Service{GateLayer: gate}).groupDetailOf(st, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.AccountAttributions) != 5 {
		t.Fatalf("AccountAttributions 应剔除非在岗账号 12 并保留 5 个在岗账号: got %d", len(d.AccountAttributions))
	}
	if d.Group.Accounts != 5 || d.Group.Serving != 2 || d.Group.BlockedAccounts != 2 || d.Group.ZeroAccounts != 1 ||
		d.Group.Accounts != d.Group.Serving+d.Group.BlockedAccounts+d.Group.ZeroAccounts {
		t.Fatalf("Group 口径应只统计在岗账号且满足 Accounts=Serving+Blocked+Zero: %+v", d.Group)
	}
	byID := map[int64]AccountAttributionRow{}
	for _, r := range d.AccountAttributions {
		byID[r.AccountID] = r
	}
	if _, hasDisabled := byID[12]; hasDisabled {
		t.Fatalf("停用账号 12 不应出现在 AccountAttributions 中: %+v", byID[12])
	}
	if byID[13].BlockReason != "gate_key" ||
		byID[14].BlockReason != "guard_paused" || byID[15].BlockReason != "zero_weight" {
		t.Fatalf("0 请求受阻/零权重账号 BlockReason 错误: %+v", byID)
	}
	if byID[13].CacheRate != nil || byID[13].TTFTMs != nil {
		t.Fatalf("0 请求账号 CacheRate/TTFTMs 应为 nil: %+v", byID[13])
	}
}

func TestGroupDetail_WindowAlignedActual_24hAndMultiHop(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()

	// 账号 10: 10 小时前 90 次成功（old）；账号 11: 当前小时 10 次成功 + 2 次 Rescued/多跳 AttemptErrors=20 (ClientErrors=0, Errors=2)
	// 若使用旧的 Failed() 只有 2；使用 accountFailed() 为 20，24h 总计 = 90 + (10 + 20) = 120 -> 10 号 75.0%, 11 号 25.0%
	// 且两账号目标各 50% -> Dev=+25 / -25
	cat := testCatalog()
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb - 10*3600, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 90}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{
			Requests:      10,
			Errors:        2,
			Rescued:       2,
			AttemptErrors: 20,
		}},
	})
	st := diagTestState(now, cat, tr)

	d24, err := (&Service{}).groupDetailWithWindow(context.Background(), st, 1, 86400)
	if err != nil {
		t.Fatal(err)
	}
	la := laneOf(d24, "a")
	if la == nil || la.NoRecent {
		t.Fatalf("24h 窗口应有流量且 NoRecent=false: %+v", la)
	}
	r10, r11 := laneRowOf(la, 10), laneRowOf(la, 11)
	if r10 == nil || r11 == nil {
		t.Fatalf("应有账号 10 与 11 行: %+v", la.Rows)
	}
	if r11.Fail != 20 {
		t.Fatalf("24h 窗口 GroupLaneRow.Fail 应使用 accountFailed()=20: %+v", r11)
	}
	if !near(r10.Actual, 75.0) || !near(r10.Actual24, 75.0) || !near(r11.Actual, 25.0) || !near(r11.Actual24, 25.0) {
		t.Fatalf("24h 窗口 Actual 应与 Actual24 对齐（75.0%% / 25.0%%）: r10=%+v r11=%+v", r10, r11)
	}
	if !near(r10.Dev, 25.0) || !near(r11.Dev, -25.0) || !near(la.MaxDev, 25.0) {
		t.Fatalf("24h 窗口 Dev/MaxDev 计算错误: r10=%+v r11=%+v MaxDev=%v", r10, r11, la.MaxDev)
	}
	ga10, ga11 := groupAccOf(d24, 10), groupAccOf(d24, 11)
	if ga10 == nil || ga11 == nil || ga10.NoRecent || ga11.NoRecent {
		t.Fatalf("24h GroupAccount 不应标记 NoRecent: %+v %+v", ga10, ga11)
	}
	if !near(ga10.Actual, 75.0) || !near(ga11.Actual, 25.0) || ga11.Fail != 20 {
		t.Fatalf("24h GroupAccount 应使用 accountFailed() 与 24h Actual: %+v %+v", ga10, ga11)
	}

	// 零权重账号仅有 AttemptErrors（Requests=0, Errors=0）时，不应被折叠进 Idle
	stIdle := diagTestState(now, cat, NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 40}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{AttemptErrors: 5, Rescued: 1}},
	}), Rule{AccountID: 11, GroupID: 1, Weight: 0, Source: SourceManual})
	dIdle, err := (&Service{}).groupDetailWithWindow(context.Background(), stIdle, 1, 86400)
	if err != nil {
		t.Fatal(err)
	}
	laIdle := laneOf(dIdle, "a")
	if laIdle == nil || len(laIdle.Idle) != 0 || laneRowOf(laIdle, 11) == nil {
		t.Fatalf("零权重但有 AttemptErrors 的账号不应折叠进 Idle: %+v", laIdle)
	}
}

func TestGroupDetail_NarrowWindowActual_15mAnd1h(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()

	cat := testCatalog()
	// 24h traffic: 10=900, 11=100 (90% / 10%)
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb - 5*3600, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 900}},
		{Bucket: nb - 5*3600, TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 100}},
	})
	st := diagTestState(now, cat, tr)

	usageCols := []string{"group_id", "account_id", "model", "n", "p90", "tn", "p50", "ot", "gm", "tps_n", "cr", "ct", "prev_cr", "prev_ct"}
	errCols := []string{"group_id", "account_id", "model", "status_code", "upstream_status_code", "error_type", "error_owner", "error_source", "error_phase", "msg", "up_msg", "err_msg", "up_errs"}

	for _, tc := range []struct {
		name      string
		windowSec int
		acc10Req  int64
		acc11Req  int64
		acc11Err  int
		want10    float64
		want11    float64
	}{
		// 15m: 10 has 10 reqs; 11 has 20 reqs + 10 attempt fails = 30 -> total=40 -> 25.0% / 75.0%
		{name: "15m", windowSec: 900, acc10Req: 10, acc11Req: 20, acc11Err: 10, want10: 25.0, want11: 75.0},
		// 1h: 10 has 30 reqs; 11 has 10 reqs + 0 fails -> total=40 -> 75.0% / 25.0%
		{name: "1h", windowSec: 3600, acc10Req: 30, acc11Req: 10, acc11Err: 0, want10: 75.0, want11: 25.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()

			mock.ExpectQuery("WITH cur AS").WillReturnRows(
				sqlmock.NewRows(usageCols).
					AddRow(int64(1), int64(10), "a", tc.acc10Req, 1000.0, tc.acc10Req, 1000.0, int64(500), int64(10000), tc.acc10Req, int64(0), int64(0), int64(0), int64(0)).
					AddRow(int64(1), int64(11), "a", tc.acc11Req, 1000.0, tc.acc11Req, 1000.0, int64(500), int64(10000), tc.acc11Req, int64(0), int64(0), int64(0), int64(0)),
			)
			errRows := sqlmock.NewRows(errCols)
			for i := 0; i < tc.acc11Err; i++ {
				errRows.AddRow(int64(1), int64(11), "a", 502, 502, "upstream_error", "provider", "upstream", "upstream", "bad gateway", "", "", "[]")
			}
			mock.ExpectQuery("FROM ops_error_logs o").WillReturnRows(errRows)
			mock.ExpectQuery("SELECT user_id").WillReturnRows(sqlmock.NewRows([]string{"user_id", "requests", "total_tokens", "cost_usd"}))
			mock.ExpectQuery("SELECT o.user_id").WillReturnRows(sqlmock.NewRows([]string{"user_id", "s", "us", "t", "ow", "src", "ph", "m"}))

			d, err := (&Service{DB: db}).groupDetailWithWindow(context.Background(), st, 1, tc.windowSec)
			if err != nil {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
			la := laneOf(d, "a")
			if la == nil || la.NoRecent {
				t.Fatalf("%s 窗口不应标记 NoRecent: %+v", tc.name, la)
			}
			r10, r11 := laneRowOf(la, 10), laneRowOf(la, 11)
			if r10 == nil || r11 == nil {
				t.Fatalf("应有账号 10 和 11: %+v", la.Rows)
			}
			if !near(r10.Actual, tc.want10) || !near(r11.Actual, tc.want11) {
				t.Fatalf("%s Actual 应为 %.1f%% / %.1f%%, got r10=%+v r11=%+v", tc.name, tc.want10, tc.want11, r10, r11)
			}
			if !near(r10.Actual24, 90.0) || !near(r11.Actual24, 10.0) {
				t.Fatalf("%s Actual24 仍应为 90%% / 10%%, got r10=%+v r11=%+v", tc.name, r10, r11)
			}
			if !near(r10.Dev, tc.want10-50.0) || !near(r11.Dev, tc.want11-50.0) || !near(la.MaxDev, 25.0) {
				t.Fatalf("%s Dev/MaxDev 应按窄窗口计算: r10=%+v r11=%+v MaxDev=%v", tc.name, r10, r11, la.MaxDev)
			}
			ga10, ga11 := groupAccOf(d, 10), groupAccOf(d, 11)
			if ga10 == nil || ga11 == nil || ga10.NoRecent || ga11.NoRecent {
				t.Fatalf("%s GroupAccount 不应为 NoRecent: %+v %+v", tc.name, ga10, ga11)
			}
			if !near(ga10.Actual, tc.want10) || !near(ga11.Actual, tc.want11) || !near(ga10.Dev, tc.want10-50.0) {
				t.Fatalf("%s GroupAccount Actual/Dev 应同步窄窗口: %+v %+v", tc.name, ga10, ga11)
			}
		})
	}
}

func TestGroupDetail_NoRecentZeroTraffic_DevAndMaxDevZero(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()

	cat := testCatalog()
	// 1. 24h 窗口：仅 account=0 无可用号报错进入 extraModels，各候选账号自身 0 流量（winTotal == 0）
	stZero24 := diagTestState(now, cat, NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 0, Model: "a"}, Agg: Agg{ClientErrors: 2, NoAccountFail: 2}},
	}))
	dZero24, err := (&Service{}).groupDetailWithWindow(context.Background(), stZero24, 1, 86400)
	if err != nil {
		t.Fatal(err)
	}
	laZero := laneOf(dZero24, "a")
	if laZero == nil || !laZero.NoRecent || laZero.MaxDev != 0 || laZero.Bad {
		t.Fatalf("24h 零流量线路应 NoRecent=true, MaxDev=0, Bad=false: %+v", laZero)
	}
	for _, r := range laZero.Rows {
		if r.Actual != 0 || r.Dev != 0 {
			t.Fatalf("24h 零流量账号行 Actual 和 Dev 必须为 0（禁止 0-Target）: %+v", r)
		}
	}
	for _, ga := range dZero24.Accounts {
		if !ga.NoRecent || ga.Actual != 0 || ga.Dev != 0 || ga.OffLanes != 0 {
			t.Fatalf("24h 零流量 GroupAccount 必须 NoRecent=true, Actual=0, Dev=0, OffLanes=0: %+v", ga)
		}
	}

	// 2. 24h 有流量（100 次，位于 4h 前），分别验证 1h（nil DB 回退）与 15m（narrow != nil）零流量 -> NoRecent=true, Dev=0, MaxDev=0
	tr24 := NewTrafficSet(now, []TRow{
		{Bucket: nb - 4*3600, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 80}},
		{Bucket: nb - 4*3600, TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 20}},
	})
	st24 := diagTestState(now, cat, tr24)

	d1hZero, err := (&Service{}).groupDetailWithWindow(context.Background(), st24, 1, 3600)
	if err != nil {
		t.Fatal(err)
	}
	la1h := laneOf(d1hZero, "a")
	if la1h == nil || !la1h.NoRecent || la1h.MaxDev != 0 || la1h.Bad {
		t.Fatalf("1h 零流量线路应 NoRecent=true, MaxDev=0, Bad=false: %+v", la1h)
	}
	for _, r := range la1h.Rows {
		if r.Actual != 0 || r.Dev != 0 {
			t.Fatalf("1h 零流量线路行 Actual/Dev 必须为 0: %+v", r)
		}
	}
	for _, ga := range d1hZero.Accounts {
		if !ga.NoRecent || ga.Actual != 0 || ga.Dev != 0 || ga.OffLanes != 0 {
			t.Fatalf("1h 零流量 GroupAccount 必须 NoRecent=true, Actual=0, Dev=0, OffLanes=0: %+v", ga)
		}
	}

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	usageCols := []string{"group_id", "account_id", "model", "n", "p90", "tn", "p50", "ot", "gm", "tps_n", "cr", "ct", "prev_cr", "prev_ct"}
	errCols := []string{"group_id", "account_id", "model", "status_code", "upstream_status_code", "error_type", "error_owner", "error_source", "error_phase", "msg", "up_msg", "err_msg", "up_errs"}
	mock.ExpectQuery("WITH cur AS").WillReturnRows(sqlmock.NewRows(usageCols))
	mock.ExpectQuery("FROM ops_error_logs o").WillReturnRows(sqlmock.NewRows(errCols))
	mock.ExpectQuery("SELECT user_id").WillReturnRows(sqlmock.NewRows([]string{"user_id", "requests", "total_tokens", "cost_usd"}))
	mock.ExpectQuery("SELECT o.user_id").WillReturnRows(sqlmock.NewRows([]string{"user_id", "s", "us", "t", "ow", "src", "ph", "m"}))

	d15Zero, err := (&Service{DB: db}).groupDetailWithWindow(context.Background(), st24, 1, 900)
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	la15 := laneOf(d15Zero, "a")
	if la15 == nil || !la15.NoRecent || la15.MaxDev != 0 || la15.Bad {
		t.Fatalf("15m 窄窗口零流量线路应 NoRecent=true, MaxDev=0, Bad=false: %+v", la15)
	}
	r10, r11 := laneRowOf(la15, 10), laneRowOf(la15, 11)
	if r10 == nil || r11 == nil || r10.Actual != 0 || r10.Dev != 0 || r11.Actual != 0 || r11.Dev != 0 {
		t.Fatalf("15m 零流量线路行 Actual/Dev 必须为 0（禁止 -50）: r10=%+v r11=%+v", r10, r11)
	}
	if !near(r10.Actual24, 80.0) || !near(r11.Actual24, 20.0) {
		t.Fatalf("15m 零流量时 Actual24 仍保留 24h 口径 80%% / 20%%: r10=%+v r11=%+v", r10, r11)
	}
	for _, ga := range d15Zero.Accounts {
		if !ga.NoRecent || ga.Actual != 0 || ga.Dev != 0 || ga.OffLanes != 0 {
			t.Fatalf("15m 窄窗口全分组零流量 GroupAccount 必须 NoRecent=true, Actual=0, Dev=0, OffLanes=0: %+v", ga)
		}
	}
}

func TestGroupDetail_RowStateAlignsWithAccountFailed(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()

	// 1. 线路级多跳失败 (AttemptErrors=25, Errors=0) 与救回赢家 (Errors=25, Rescued=25, AttemptErrors=0)
	//    账号 10: 救回赢家 -> accountFailed()=0 -> StateNormal (不得误判为 StateFailing)
	//    账号 11: 多跳失败 -> accountFailed()=25 -> StateFailing, Inherited=false, lane.Failing=1, GroupAccount.States 含 StateFailing
	cat := testCatalog()
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{
			Requests: 10, Errors: 25, Rescued: 25, AttemptErrors: 0,
		}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{
			Requests: 1, Errors: 0, Rescued: 1, AttemptErrors: 25,
		}},
	})
	st := diagTestState(now, cat, tr)
	d, err := (&Service{}).groupDetailOf(st, 1)
	if err != nil {
		t.Fatal(err)
	}
	la := laneOf(d, "a")
	if la == nil || la.Failing != 1 || !la.Bad {
		t.Fatalf("多跳失败应计入 lane.Failing=1 且 lane.Bad=true: %+v", la)
	}
	r10, r11 := laneRowOf(la, 10), laneRowOf(la, 11)
	if r10 == nil || r10.State != StateNormal || r10.Fail != 0 {
		t.Fatalf("救回赢家（Errors=25, Rescued=25, AttemptErrors=0）应为 StateNormal 且 Fail=0: %+v", r10)
	}
	if r11 == nil || r11.State != StateFailing || r11.Inherited || r11.Fail != 25 {
		t.Fatalf("多跳失败账号 11 应为 StateFailing (Inherited=false, Fail=25): %+v", r11)
	}
	ga10, ga11 := groupAccOf(d, 10), groupAccOf(d, 11)
	if ga10 == nil || slices.Contains(ga10.States, StateFailing) {
		t.Fatalf("救回赢家账号 10 GroupAccount.States 不应含 failing: %+v", ga10)
	}
	if ga11 == nil || !slices.Contains(ga11.States, StateFailing) {
		t.Fatalf("多跳失败账号 11 GroupAccount.States 应含 failing: %+v", ga11)
	}

	// 2. 账号级 dayOf 继承：账号 11 在分组 2 多跳失败 (AttemptErrors=25, Errors=0)，
	//    在分组 1 线路 a 上本身无流量，应通过 dayOf(11).accountFailed() 继承为 StateFailing (Inherited=true)
	cat2 := testCatalog()
	cat2.Accounts[11].Groups = []int64{1, 2}
	cat2.Groups[2] = &CatGroup{ID: 2, Name: "g2", Platform: "anthropic", Status: "active", Accounts: []int64{11}}
	cat2.GroupIDs = []int64{1, 2}
	tr2 := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 30}},
		{Bucket: nb, TKey: TKey{Group: 2, Account: 11, Model: "a"}, Agg: Agg{Requests: 1, Errors: 0, Rescued: 1, AttemptErrors: 25}},
	})
	st2 := diagTestState(now, cat2, tr2)
	d2, err := (&Service{}).groupDetailOf(st2, 1)
	if err != nil {
		t.Fatal(err)
	}
	la2 := laneOf(d2, "a")
	if la2 == nil || la2.Failing != 1 || !la2.Bad {
		t.Fatalf("账号级 dayOf 多跳失败继承应计入 lane.Failing=1: %+v", la2)
	}
	ra11 := laneRowOf(la2, 11)
	if ra11 == nil || ra11.State != StateFailing || !ra11.Inherited {
		t.Fatalf("账号 11 在线路 a 应继承 StateFailing (Inherited=true): %+v", ra11)
	}
	if ga2_11 := groupAccOf(d2, 11); ga2_11 == nil || !slices.Contains(ga2_11.States, StateFailing) {
		t.Fatalf("继承失败的账号 11 GroupAccount.States 应含 failing: %+v", ga2_11)
	}
}

func TestGroupDetail_GateModeFallbackAndAccountsFormula(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()
	mk := func(id int64, status string, sched bool, groups ...int64) *CatAccount {
		return &CatAccount{
			ID: id, Name: "acc" + itoa(id), Platform: "anthropic", Type: "apikey",
			Status: status, Schedulable: sched, Concurrency: 5, Groups: groups,
			creds: map[string]any{"model_mapping": map[string]any{"a": "a"}},
			memo:  &sync.Map{}, Models: []string{"a"}, CredKey: "k" + itoa(id),
		}
	}
	cat := &Catalog{
		Accounts: map[int64]*CatAccount{
			10: mk(10, "active", true, 1),     // serving
			11: mk(11, "active", true, 1, 2),  // GateModeFallback balance empty
			12: mk(12, "active", true, 1, 2),  // GateModeFallback key empty
			13: mk(13, "active", true, 1),     // zero weight
			14: mk(14, "disabled", false, 1),  // 非在岗（即使有历史流量也必须剔除）
		},
		Groups: map[int64]*CatGroup{
			1: {ID: 1, Name: "g1", Platform: "anthropic", Status: "active", Accounts: []int64{10, 11, 12, 13, 14}},
			2: {ID: 2, Name: "g2", Platform: "anthropic", Status: "active", Accounts: []int64{11, 12}},
		},
		GroupIDs: []int64{1, 2},
	}

	gate := NewAccountGate()
	gate.now = func() time.Time { return now }
	gate.SetConfig(GateConfig{Enabled: true, Mode: GateModeFallback, StaleSeconds: 3600})
	gate.Set([]GateState{
		{AccountID: 11, Kind: GateKindBalance, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll},
		{AccountID: 12, Kind: GateKindKey, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll},
	})
	rules := []Rule{{AccountID: 13, GroupID: 1, Model: "", Weight: 0, Source: SourceManual}}
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 40}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 14, Model: "a"}, Agg: Agg{Requests: 15, AttemptErrors: 5}},
	})
	st := diagTestState(now, cat, tr, rules...)
	svc := &Service{GateLayer: gate}

	// 直接验证 accountBadStateInGroup 识别 gate_balance_fallback / gate_key_fallback
	for _, aid := range []int64{11, 12} {
		bad, stateStr := svc.accountBadStateInGroup(st, nil, 1, cat.Accounts[aid], Agg{}, gate.Config(), gate.States(), true)
		if !bad || stateStr != "blocked" {
			t.Fatalf("账号 %d GateModeFallback 应判 bad=true, state=blocked: bad=%v state=%q", aid, bad, stateStr)
		}
	}

	d, err := svc.groupDetailWithWindow(context.Background(), st, 1, 86400)
	if err != nil {
		t.Fatal(err)
	}
	if d.Group.Serving != 1 || d.Group.BlockedAccounts != 2 || d.Group.ZeroAccounts != 1 || d.Group.Accounts != 4 ||
		d.Group.Accounts != d.Group.Serving+d.Group.BlockedAccounts+d.Group.ZeroAccounts {
		t.Fatalf("GroupDetail.Group 口径错误: %+v", d.Group)
	}
	if len(d.AccountAttributions) != 4 {
		t.Fatalf("有历史流量的停用账号 14 也应被剔除出 AccountAttributions: got %d", len(d.AccountAttributions))
	}
	byID := map[int64]AccountAttributionRow{}
	for _, r := range d.AccountAttributions {
		byID[r.AccountID] = r
	}
	if _, has14 := byID[14]; has14 {
		t.Fatalf("停用账号 14 不应出现在 AccountAttributions 中: %+v", byID[14])
	}
	if byID[11].BlockReason != "gate_balance_fallback" || byID[12].BlockReason != "gate_key_fallback" || byID[13].BlockReason != "zero_weight" {
		t.Fatalf("BlockReason 不符预期: %+v", byID)
	}
	if len(d.SharedBadAccounts) != 2 {
		t.Fatalf("跨分组 GateModeFallback 受限账号 11/12 应进入 SharedBadAccounts: %+v", d.SharedBadAccounts)
	}
	for _, sb := range d.SharedBadAccounts {
		if len(sb.OtherGroups) != 1 || sb.OtherGroups[0].State != "blocked" {
			t.Fatalf("SharedBadAccount OtherGroups 状态应为 blocked: %+v", sb)
		}
	}
}
