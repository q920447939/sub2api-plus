//go:build unit

package dispatch

import (
	"context"
	"testing"
	"time"
)

func TestFailingThreshold(t *testing.T) {
	cases := []struct {
		name     string
		ok, fail int64
		want     bool
	}{
		{"失败不到 20 次不算", 0, 19, false},
		{"一次成功都没有、失败 20 次", 0, 20, true},
		{"成功占到失败的一成不算", 2, 20, false},
		{"成功不到失败的一成", 1, 20, true},
	}
	for _, c := range cases {
		if got := isFailing(c.ok, c.fail); got != c.want {
			t.Errorf("%s：得到 %v，应该是 %v", c.name, got, c.want)
		}
	}
}

func TestAccountStatesFailingAndNormal(t *testing.T) {
	now := time.Now()
	bad := TRow{TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Errors: 30}}
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 60), bad)}
	states := (&Service{}).allocationOf(st)
	got := accountStates(st, states, nil)
	if got[10] != StateNormal || got[11] != StateFailing {
		t.Fatalf("10 应该是常规调度、11 近 24 小时 30 次全失败应该是调用失败多：%v", got)
	}
}

func TestOverviewOf_TopModelsDeadLanesAndStrategy(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()
	cat := testCatalog()
	cat.Accounts[10].Models = []string{"m1", "m2", "m3", "m4", "dead-m"}
	cat.Accounts[11].Models = []string{"m1", "m2", "m3", "m4", "dead-m"}
	for _, a := range []*CatAccount{cat.Accounts[10], cat.Accounts[11]} {
		a.creds = map[string]any{"model_mapping": map[string]any{
			"m1": "m1", "m2": "m2", "m3": "m3", "m4": "m4", "dead-m": "dead-m",
		}}
	}
	rules := []Rule{
		{GroupID: 1, AccountID: 10, Model: "dead-m", Weight: 0, Hard: true, Source: SourceManual},
		{GroupID: 1, AccountID: 11, Model: "dead-m", Weight: 0, Hard: true, Source: SourceManual},
	}
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "m1"}, Agg: Agg{Requests: 50, TTFTN: 50, P50N: 50, TTFTP50: 1200, OutTokens: 5000, GenMs: 100000, TPSN: 50, CacheRead: 80000, CacheTotal: 100000}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "m2"}, Agg: Agg{Requests: 30, TTFTN: 30, P50N: 30, TTFTP50: 2000, CacheRead: 0, CacheTotal: 10000}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "m3"}, Agg: Agg{Requests: 15}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "m4"}, Agg: Agg{Requests: 5}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "dead-m"}, Agg: Agg{Requests: 1, ClientErrors: 2}},
	})
	st := diagTestState(now, cat, tr, rules...)
	st.cfg.Auto = AutoConfig{Enabled: true, Strategy: "quality"}

	ov, err := (&Service{}).overviewOf(context.Background(), st, 86400)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Groups) != 1 {
		t.Fatalf("want 1 group, got %d", len(ov.Groups))
	}
	g := ov.Groups[0]
	if g.Strategy != "quality" {
		t.Fatalf("want strategy=quality, got %q", g.Strategy)
	}
	if g.DeadLanes != 1 || len(g.DeadModels) != 1 || g.DeadModels[0] != "dead-m" || g.Level != "bad" {
		t.Fatalf("dead lane 应反映在 DeadLanes/DeadModels 和 bad 状态中: %+v", g)
	}
	if len(g.TopModels) != 3 {
		t.Fatalf("TopModels 最多保留 3 个: %+v", g.TopModels)
	}
	if g.TopModels[0].Model != "m1" || g.TopModels[1].Model != "m2" || g.TopModels[2].Model != "m3" {
		t.Fatalf("TopModels 应按请求量降序: %+v", g.TopModels)
	}
	if g.TopModels[0].CacheRate == nil || !near(*g.TopModels[0].CacheRate, 80.0) {
		t.Fatalf("m1 缓存率应为 80.0%%: %+v", g.TopModels[0])
	}
	if g.TopModels[1].CacheRate != nil {
		t.Fatalf("m2 不可缓存模型 CacheRate 应为 nil: %+v", g.TopModels[1])
	}
}

func TestAccountStatesMultiHopAndRescuedAlignment(t *testing.T) {
	now := time.Now().UTC()
	nb := now.Truncate(time.Hour).Unix()
	cat := testCatalog()
	// 账号 10: 救回请求赢家（Errors=30 为旧兼容字段，Rescued=30, AttemptErrors=0）-> 应为 StateNormal（非 StateFailing）
	// 账号 11: 多跳尝试失败（AttemptErrors=25, AttemptLimited=5, Errors=0, Requests=2）-> 应为 StateFailing
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{Requests: 2, Errors: 30, Rescued: 30}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 11, Model: "a"}, Agg: Agg{Requests: 2, AttemptErrors: 25, AttemptLimited: 5}},
	})
	st := diagTestState(now, cat, tr)
	s := obsService(now, DefaultConfig(), plainDet(), nil, cat, tr)
	s.Rules = &boardRules{}

	// 1. accountStates 直接验证
	gotStates := accountStates(st, s.allocationOf(st), nil)
	if gotStates[10] != StateNormal {
		t.Fatalf("救回赢家账号 10 accountStates 应为 %q，实际 %q", StateNormal, gotStates[10])
	}
	if gotStates[11] != StateFailing {
		t.Fatalf("多跳失败账号 11 accountStates 应为 %q，实际 %q", StateFailing, gotStates[11])
	}

	// 2. Board.Accounts[].State 验证
	b, err := s.Board(context.Background(), GranHour)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]AccountRow{}
	for _, a := range b.Accounts {
		byID[a.ID] = a
	}
	if byID[10].State != StateNormal || byID[11].State != StateFailing {
		t.Fatalf("Board.Accounts[].State 未对齐 accountFailed(): acc10=%q acc11=%q", byID[10].State, byID[11].State)
	}

	// 3. Overview.Platforms[].States 验证
	ov, err := s.overviewOf(context.Background(), st, 86400)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Platforms) != 1 {
		t.Fatalf("期望 1 个平台，实际 %+v", ov.Platforms)
	}
	pStates := ov.Platforms[0].States
	if pStates[StateNormal] != 1 || pStates[StateFailing] != 1 {
		t.Fatalf("Overview.Platforms[0].States 未对齐 accountFailed(): %+v", pStates)
	}
}
