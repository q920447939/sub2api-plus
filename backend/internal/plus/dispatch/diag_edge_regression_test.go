//go:build unit

package dispatch

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOverviewPlatform_24hConsistentWithClientFailAndComposite(t *testing.T) {
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()

	cat := testCatalog()
	cat.Accounts[10].Groups = []int64{1, 2}
	cat.Groups[2] = &CatGroup{ID: 2, Name: "comp-grp", Platform: "composite", Status: "active", Accounts: []int64{10}}
	cat.GroupIDs = []int64{1, 2}

	// 分组 1 (anthropic): 成功 10, 客户失败 1, 已换号救回 4, 503 无号 2 (account_id=0)
	//   -> ClientFail = 3 (1 + 2), Rescued = 4 (不得算作平台失败!)
	// 分组 2 (composite): 账号 10 成功 5, 客户失败 2 (不得重复计入 anthropic 平台卡片!)
	tr := NewTrafficSet(now, []TRow{
		{Bucket: nb, TKey: TKey{Group: 1, Account: 10, Model: "a"}, Agg: Agg{
			Requests: 10, Errors: 5, Rescued: 4, ClientErrors: 1, AttemptErrors: 5,
		}},
		{Bucket: nb, TKey: TKey{Group: 1, Account: 0, Model: "a"}, Agg: Agg{
			ClientErrors: 2, NoAccountFail: 2,
		}},
		{Bucket: nb, TKey: TKey{Group: 2, Account: 10, Model: "a"}, Agg: Agg{
			Requests: 5, Errors: 2, ClientErrors: 2, AttemptErrors: 2,
		}},
	})
	st := diagTestState(now, cat, tr)
	ov, err := (&Service{}).overviewOf(context.Background(), st, 86400)
	if err != nil {
		t.Fatal(err)
	}

	var anth, comp *OverviewPlatform
	for i := range ov.Platforms {
		switch ov.Platforms[i].Platform {
		case "anthropic":
			anth = &ov.Platforms[i]
		case "composite":
			comp = &ov.Platforms[i]
		}
	}
	if anth == nil || comp == nil {
		t.Fatalf("missing platforms: %+v", ov.Platforms)
	}
	if comp.OK != 5 || comp.Fail != 2 {
		t.Fatalf("composite platform want ok=5 fail=2, got ok=%d fail=%d", comp.OK, comp.Fail)
	}
	if anth.OK != 10 || anth.Fail != 3 {
		t.Fatalf("anthropic platform 24h should match its groups (ok=10, client_fail=3 without rescued or composite leak), got ok=%d fail=%d", anth.OK, anth.Fail)
	}
}

func TestDiagCached_ErrorDoesNotPoisonCacheAndEdgeHops(t *testing.T) {
	svc := &Service{diagTTLs: map[string]any{}}
	var calls atomic.Int32

	// 1. 失败不得写入 TTL 缓存
	_, err := svc.diagCached("err-key", func() (any, error) {
		calls.Add(1)
		return nil, errors.New("transient db error")
	})
	if err == nil {
		t.Fatal("expected error")
	}
	v, err := svc.diagCached("err-key", func() (any, error) {
		calls.Add(1)
		return "recovered", nil
	})
	if err != nil || v != "recovered" || calls.Load() != 2 {
		t.Fatalf("failed query must not poison cache: v=%v err=%v calls=%d", v, err, calls.Load())
	}

	// 2. 边界 JSON 解析与 IgnoredCategories 豁免
	badJSON := opsErrRow{
		GroupID:           1,
		AccountID:         10,
		StatusCode:        502,
		ErrorPhase:        "upstream",
		UpstreamErrorsRaw: "{invalid-json",
	}
	clBad := classifyOpsErrRow(badJSON, nil)
	if !clBad.Kept || len(clBad.Hops) != 1 || clBad.Hops[0].AccountID != 10 || clBad.Hops[0].Status != 502 {
		t.Fatalf("invalid upstream_errors JSON should fallback to top-level account_id: %+v", clBad)
	}

	// multi-hop 中 stage=account_auth 且 upstream_status_code=0 不继承外层 502，非 account_auth 单跳继承外层 effStatus
	singleZeroHop := opsErrRow{
		GroupID:           1,
		AccountID:         10,
		StatusCode:        504,
		ErrorPhase:        "network",
		UpstreamErrorsRaw: `[{"account_id":12,"upstream_status_code":0,"stage":"upstream"}]`,
	}
	clSingle := classifyOpsErrRow(singleZeroHop, nil)
	if len(clSingle.Hops) != 1 || clSingle.Hops[0].AccountID != 12 || clSingle.Hops[0].Status != 504 {
		t.Fatalf("single hop with upstream_status_code=0 should inherit effStatus=504: %+v", clSingle.Hops)
	}

	// scope=provider 过滤后无有效跳，回退 top-level account_id
	providerScopeOnly := opsErrRow{
		GroupID:           1,
		AccountID:         10,
		StatusCode:        500,
		ErrorPhase:        "upstream",
		UpstreamErrorsRaw: `[{"account_id":99,"upstream_status_code":500,"scope":"provider"}]`,
	}
	clProv := classifyOpsErrRow(providerScopeOnly, nil)
	if len(clProv.Hops) != 1 || clProv.Hops[0].AccountID != 10 {
		t.Fatalf("provider-only hops should fallback to top-level account_id=10: %+v", clProv.Hops)
	}

	// IgnoredCategories 不吞 503 无号与 cyber_policy
	ignored := map[string]bool{"account_pool_unavailable": true, "content_policy": true}
	r503 := classifyOpsErrRow(opsErrRow{
		GroupID: 1, AccountID: 0, StatusCode: 503, ErrorPhase: "routing", Message: "No available accounts",
	}, ignored)
	if !r503.Kept || r503.ClientAgg.NoAccountFail != 1 {
		t.Fatalf("503 pool exhausted must not be dropped by IgnoredCategories: %+v", r503)
	}
	rCyber := classifyOpsErrRow(opsErrRow{
		GroupID: 1, AccountID: 10, StatusCode: 200, ErrorType: "cyber_policy", Message: "blocked",
	}, ignored)
	if !rCyber.Kept || !rCyber.IsClientFail {
		t.Fatalf("cyber_policy must not be dropped by IgnoredCategories: %+v", rCyber)
	}

	// Nil catalog / nil ops / nil DB safety
	var nilCat *Catalog
	ccNil := nilCat.Concurrency(context.Background(), nil, nil, []int64{1}, true)
	if ccNil.GroupSlots == nil || ccNil.RealtimeUsers == nil {
		t.Fatalf("nil Catalog.Concurrency should return initialized maps: %+v", ccNil)
	}
	cat := testCatalog()
	ccActiveNoDB := cat.concurrencyWithSource(context.Background(), &fakeConcSource{activeIDs: []int64{101}}, []int64{1}, true)
	if len(ccActiveNoDB.RealtimeUsers) != 0 || ccActiveNoDB.GroupSlots[1] != 0 {
		t.Fatalf("empty activeKeys should yield zero slots/users cleanly: %+v", ccActiveNoDB)
	}

	// Concurrent diagCached with -race
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := "race|" + itoa(int64(id%3))
			_, _ = svc.diagCached(key, func() (any, error) {
				return id, nil
			})
		}(i)
	}
	wg.Wait()
}
