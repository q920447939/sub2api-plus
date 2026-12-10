//go:build unit

package dispatch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func explainService(cold *LaneCooldown) *Service {
	now := time.Now()
	return &Service{
		Config: restoreConfig{},
		Snap:   &Snapshotter{last: &Snapshot{At: now, Catalog: testCatalog(), Traffic: testTraffic(now)}},
		Detect: &DetectionLoader{last: &Detection{}, at: now},
		Rules:  &restoreRules{},
		Policy: NewPolicy(nil, cold),
	}
}

// 冷却中的账号要出现在解释里，并且线路仍由别的账号服务
func TestExplainLaneShowsCooldown(t *testing.T) {
	cold := NewLaneCooldown()
	now := time.Now()
	cold.Put(CooldownEntry{AccountID: 10, Model: "a", Code: ReasonModelUnavailable, Status: 404,
		Until: now.Add(5 * time.Minute), ObservedAt: now})
	v, err := explainService(cold).Explain(context.Background(), 0, 1, "a")
	if err != nil {
		t.Fatal(err)
	}
	if v.Mode != "serving" || v.LaneDead {
		t.Fatalf("还有账号能接，线路不该是死的：mode=%s dead=%v", v.Mode, v.LaneDead)
	}
	if len(v.Rows) != 2 {
		t.Fatalf("两个账号都该列出来：%+v", v.Rows)
	}
	var cooled, other *ExplainRow
	for i := range v.Rows {
		switch v.Rows[i].AccountID {
		case 10:
			cooled = &v.Rows[i]
		case 11:
			other = &v.Rows[i]
		}
	}
	if cooled == nil || other == nil {
		t.Fatalf("行不全：%+v", v.Rows)
	}
	if cooled.Gate != "block" || cooled.Included || cooled.Reason == nil || cooled.Reason.Code != ReasonModelUnavailable {
		t.Fatalf("404 冷却的账号应该不接（block）+ 原因 model_unavailable：%+v", cooled)
	}
	if other.Gate != "open" || other.Pct <= 0 {
		t.Fatalf("另一个账号应正常承接：%+v", other)
	}
}

// 不支持模型的账号也要有原因，且线路没有可用账号时标记 lane_dead
func TestExplainLaneNotSupportingAndDead(t *testing.T) {
	cat := testCatalog()
	now := time.Now()
	s := &Service{
		Config: restoreConfig{},
		Snap:   &Snapshotter{last: &Snapshot{At: now, Catalog: cat, Traffic: testTraffic(now)}},
		Detect: &DetectionLoader{last: &Detection{}, at: now},
		Rules:  &restoreRules{},
		Policy: NewPolicy(nil, NewLaneCooldown()),
	}
	// 分组 1 里只有账号 10 支持 b；把它停掉后线路就没人能接了
	cat.Accounts[10].Schedulable = false
	v, err := s.Explain(context.Background(), 0, 1, "b")
	if err != nil {
		t.Fatal(err)
	}
	if !v.LaneDead || v.Mode != "dead" {
		t.Fatalf("没人能接时应标记 lane_dead：mode=%s dead=%v", v.Mode, v.LaneDead)
	}
	for _, r := range v.Rows {
		if r.Reason == nil || (r.Reason.Code != ReasonNotServing && r.Reason.Code != ReasonNotSupporting) {
			t.Fatalf("每个账号都该有排除原因：%+v", r)
		}
	}
}

// 每一行都必须同时带 chain 和 steps 两个数组（可为空），否则前端按数组渲染会崩
func TestExplainRowsAlwaysEmitArrays(t *testing.T) {
	cat := testCatalog()
	now := time.Now()
	s := &Service{
		Config: restoreConfig{},
		Snap:   &Snapshotter{last: &Snapshot{At: now, Catalog: cat, Traffic: testTraffic(now)}},
		Detect: &DetectionLoader{last: &Detection{}, at: now},
		Rules:  &restoreRules{},
		Policy: NewPolicy(nil, NewLaneCooldown()),
	}
	cat.Accounts[11].Schedulable = false // 让同一线路同时出现「入选项」和「被排除项」
	v, err := s.Explain(context.Background(), 0, 1, "a")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"chain":null`) || strings.Contains(string(raw), `"steps":null`) {
		t.Fatalf("chain/steps 不能是 null：%s", raw)
	}
	for _, r := range v.Rows {
		if r.Chain == nil || r.Steps == nil {
			t.Fatalf("行 %d 的 chain/steps 必须是数组：%+v", r.AccountID, r)
		}
	}
}

// 只传账号：它的每个分组、每个声明/有流量的模型都要有解释
func TestExplainAccountListsDeclaredModels(t *testing.T) {
	v, err := explainService(NewLaneCooldown()).Explain(context.Background(), 10, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range v.Rows {
		seen[r.Model] = true
	}
	if !seen["a"] || !seen["b"] {
		t.Fatalf("model_mapping 里声明的模型也要解释（新账号没有流量）：%+v", seen)
	}
}
