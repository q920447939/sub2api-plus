//go:build unit

package dispatch

import (
	"sync"
	"testing"
	"time"
)

// 新接入的账号没有历史流量，按近 7 天占比算出来必然是 0，写下去就永远没流量：不写初始基线；老账号照旧。
func TestInitialRulesSkipNewcomers(t *testing.T) {
	cat := testCatalog()
	mk := func(id int64, created time.Time) *CatAccount {
		return &CatAccount{ID: id, Name: "acc", Platform: "anthropic", Type: "apikey", Status: "active", Schedulable: true,
			Groups: []int64{1}, creds: map[string]any{"model_mapping": map[string]any{"a": "a"}}, memo: &sync.Map{}, Models: []string{"a"}, CreatedAt: created}
	}
	cat.Accounts[12] = mk(12, time.Now().Add(-time.Hour))
	cat.Accounts[13] = mk(13, time.Now().Add(-10*24*time.Hour))
	cat.Groups[1].Accounts = []int64{10, 11, 12, 13}
	rules := initialRules(cat, laneTraffic{{1, "a"}: {10: 70, 11: 30}}, nil)
	if exactRule(rules, 12, 1, "") != nil || exactRule(rules, 12, 1, "a") != nil {
		t.Fatalf("创建才一小时的账号不该写初始基线：%+v", rules)
	}
	if r := exactRule(rules, 13, 1, ""); r == nil || r.Weight != 0 {
		t.Fatalf("创建 10 天、一直没流量的老账号照旧写 0：%+v", rules)
	}
}
