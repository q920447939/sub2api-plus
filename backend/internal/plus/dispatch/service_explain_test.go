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

// 线路查询（account_id=0）剔除不生效和不支持模型的账号；没人能接时仍标记 lane_dead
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
	if len(v.Rows) != 0 {
		t.Fatalf("线路查询应剔除不生效与不支持模型账号：got %+v", v.Rows)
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
	cat.Accounts[11].Schedulable = false // 线路查询会剔除不生效账号 11，但仍应保留入选项 10 并输出空数组
	v, err := s.Explain(context.Background(), 0, 1, "a")
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Rows) != 1 || v.Rows[0].AccountID != 10 {
		t.Fatalf("线路查询只应返回生效账号 10：%+v", v.Rows)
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

	// 指定目标账号（targetAccountID > 0）查看被排除的账号，同样必须输出数组而非 null
	vTarget, err := s.Explain(context.Background(), 11, 1, "a")
	if err != nil {
		t.Fatal(err)
	}
	if len(vTarget.Rows) != 1 || vTarget.Rows[0].AccountID != 11 {
		t.Fatalf("指定目标账号 11 应返回其排除解释：%+v", vTarget.Rows)
	}
	rawTarget, err := json.Marshal(vTarget)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawTarget), `"chain":null`) || strings.Contains(string(rawTarget), `"steps":null`) {
		t.Fatalf("指定账号查询 chain/steps 不能是 null：%s", rawTarget)
	}
}

// 指定 account_id > 0（含组合 group_id + model 或 Silence 自诊）时仍返回非生效 / 不支持模型账号的排除原因
func TestExplainTargetAccountAndSilenceKeepSelfDiagnosis(t *testing.T) {
	cat := testCatalog()
	now := time.Now()
	cat.Accounts[10].Schedulable = false // 非生效（停调度）
	tr := testTraffic(now, row(10, "b", 3), row(11, "b", 2))
	s := &Service{
		Config: restoreConfig{},
		Snap:   &Snapshotter{last: &Snapshot{At: now, Catalog: cat, Traffic: tr}},
		Detect: &DetectionLoader{last: &Detection{}, at: now},
		Rules:  &restoreRules{},
		Policy: NewPolicy(nil, NewLaneCooldown()),
	}

	// 1. 组合查询 account_id=10, group_id=1, model="b"：账号 10 非生效仍返回 ReasonNotServing，且线路无人可接标 dead
	vNotServ, err := s.Explain(context.Background(), 10, 1, "b")
	if err != nil {
		t.Fatal(err)
	}
	if !vNotServ.LaneDead || vNotServ.Mode != "dead" || len(vNotServ.Rows) != 1 {
		t.Fatalf("非生效目标账号自诊应返回 1 行并标 dead：%v", vNotServ)
	}
	if vNotServ.Rows[0].Gate != "block" || vNotServ.Rows[0].Reason == nil || vNotServ.Rows[0].Reason.Code != ReasonNotServing {
		t.Fatalf("应返回 not_serving 原因：%+v", vNotServ.Rows[0])
	}

	// 2. 组合查询 account_id=11, group_id=1, model="b"：账号 11 不支持 b 仍返回 ReasonNotSupporting
	vNoModel, err := s.Explain(context.Background(), 11, 1, "b")
	if err != nil {
		t.Fatal(err)
	}
	if len(vNoModel.Rows) != 1 || vNoModel.Rows[0].Gate != "block" || vNoModel.Rows[0].Reason == nil || vNoModel.Rows[0].Reason.Code != ReasonNotSupporting {
		t.Fatalf("不支持模型的目标账号自诊应返回 not_supporting：%+v", vNoModel.Rows)
	}

	// 3. Silence 自诊：停用账号和有历史流量但不再支持的模型均能给出原因
	sv10, err := s.Silence(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if sv10.Note != "调度已关闭" || len(sv10.Lanes) == 0 {
		t.Fatalf("Silence 应保留停用账号说明与线路：%+v", sv10)
	}
	for _, l := range sv10.Lanes {
		if l.Gate != "block" || l.Reason == nil || l.Reason.Code != ReasonNotServing {
			t.Fatalf("Silence 停用账号每条线路应标 not_serving：%+v", l)
		}
	}
	sv11, err := s.Silence(context.Background(), 11)
	if err != nil {
		t.Fatal(err)
	}
	var foundB bool
	for _, l := range sv11.Lanes {
		if l.Model == "b" {
			foundB = true
			if l.Gate != "block" || l.Reason == nil || l.Reason.Code != ReasonNotSupporting {
				t.Fatalf("Silence 不支持模型应标 not_supporting：%+v", l)
			}
		}
	}
	if !foundB {
		t.Fatalf("Silence 应列出有流量的不支持模型 b：%+v", sv11.Lanes)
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
