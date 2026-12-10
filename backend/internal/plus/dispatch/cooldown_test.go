//go:build unit

package dispatch

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

func TestLaneCooldownApply(t *testing.T) {
	cold := NewLaneCooldown()
	now := time.Now()
	cold.Now = func() time.Time { return now }
	cold.Put(CooldownEntry{AccountID: 10, Model: "a", Code: ReasonModelDenied, Status: 403,
		Until: now.Add(5 * time.Minute), ObservedAt: now})
	es := []alloc.Entry{{AccountID: 10}, {AccountID: 11}}
	cold.Apply(alloc.Lane{GroupID: 1, Model: "a"}, es, nil)
	if es[0].Gate != alloc.Block {
		t.Fatalf("能力缺失（403 / 404）应该不接（block）：%+v", es[0])
	}
	if es[1].Gate != alloc.Open {
		t.Fatalf("别的账号不受影响：%+v", es[1])
	}
	// 容量缺失（503）：排到最后，单账号时仍放行去试
	cold.Put(CooldownEntry{AccountID: 12, Model: "a", Code: ReasonNoChannel, Status: 503,
		Until: now.Add(5 * time.Minute), ObservedAt: now})
	es3 := []alloc.Entry{{AccountID: 12}}
	cold.Apply(alloc.Lane{GroupID: 1, Model: "a"}, es3, nil)
	if es3[0].Gate != alloc.Fallback {
		t.Fatalf("容量缺失应该只排最后（fallback）：%+v", es3[0])
	}
	// 别的模型不吃这条冷却
	es2 := []alloc.Entry{{AccountID: 10}}
	cold.Apply(alloc.Lane{GroupID: 1, Model: "b"}, es2, nil)
	if es2[0].Gate != alloc.Open {
		t.Fatalf("冷却按请求模型命中，不该跨模型：%+v", es2[0])
	}
}

func TestLaneCooldownExpired(t *testing.T) {
	cold := NewLaneCooldown()
	now := time.Now()
	cold.Now = func() time.Time { return now }
	cold.Put(CooldownEntry{AccountID: 10, Model: "a", Code: ReasonModelUnavailable,
		Until: now.Add(-time.Second), ObservedAt: now.Add(-time.Minute)})
	if _, ok := cold.Entry(10, "a"); ok {
		t.Fatal("到期后不该再生效")
	}
	cold.Set([]CooldownEntry{{AccountID: 10, Model: "a", Until: now.Add(-time.Second)}})
	if _, ok := cold.Entry(10, "a"); ok {
		t.Fatal("Set 应该丢掉已到期的")
	}
}

func TestLaneCooldownDeleteAndReason(t *testing.T) {
	cold := NewLaneCooldown()
	now := time.Now()
	cold.Now = func() time.Time { return now }
	e := CooldownEntry{AccountID: 10, Model: "a", UpstreamModel: "up-a", Code: ReasonNoChannel, Status: 503,
		Until: now.Add(time.Minute), ObservedAt: now}
	cold.Put(e)
	r := cold.Reason(alloc.Lane{GroupID: 1, Model: "a"}, 10)
	if r == nil || r.Code != ReasonNoChannel || r.Evidence.Source != "upstream_503" {
		t.Fatalf("原因和证据不对：%+v", r)
	}
	cold.Delete(10, "a")
	if _, ok := cold.Entry(10, "a"); ok {
		t.Fatal("删除后不该还在")
	}
}
