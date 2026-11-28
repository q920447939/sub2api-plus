//go:build unit

package dispatch

import (
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// 「自动处置」页的「份额被压低的」：故障保护压低了份额、但还在接的账号 × 线路。
// 测试数据见 logic_test.go：分组 1 里账号 10、11；线路 a 两个账号都能接，线路 b 只有 10 能接。

func squeezeTestState(now time.Time) *state {
	return &state{now: now, cat: testCatalog(), tr: testTraffic(now, row(10, "a", 60), row(11, "a", 40), row(10, "b", 100))}
}

// squeezeFeed 给账号 acc 的模型 m 记 ok 次成功、bad 次失败
func squeezeFeed(g *runtime.Guard, acc int64, m string, ok, bad int) {
	for i := 0; i < ok; i++ {
		g.Record(acc, m, false, "")
	}
	for i := 0; i < bad; i++ {
		g.Record(acc, m, true, "上游 503")
	}
}

func TestSqueezedListsAccountWorseThanPeers(t *testing.T) {
	g := runtime.New()
	squeezeFeed(g, 10, "a", 4, 4) // 8 次里失败 4 次（50%），同线路的 11 全部成功
	squeezeFeed(g, 11, "a", 8, 0)
	s := &Service{Guard: g}
	rows := s.squeezed(squeezeTestState(time.Now()))
	if len(rows) != 1 {
		t.Fatalf("只有 10 在线路 a 上被压低，线路 b 只有它一个账号不动：%+v", rows)
	}
	r := rows[0]
	if r.AccountID != 10 || r.GroupID != 1 || r.Model != "a" || !near(r.BasePct, 50) || !near(r.Pct, 25) || r.Cap < 0.24 || r.Cap > 0.26 {
		t.Fatalf("份额应该从 50%% 压到 25%%：%+v", r)
	}
	if !strings.Contains(r.Why, "失败率") {
		t.Fatalf("要写明原因（只取故障保护这一层的）：%q", r.Why)
	}
}

func TestSqueezedTwoAccountLaneIsFloorNotPause(t *testing.T) {
	g := runtime.New()
	squeezeFeed(g, 10, "a", 0, 10) // 10 次全失败，到了暂停线；线路上只有两个账号，不暂停，只压到最低
	s := &Service{Guard: g}
	rows := s.squeezed(squeezeTestState(time.Now()))
	if len(rows) != 1 {
		t.Fatalf("应该只有 10 在线路 a 上被压到最低：%+v", rows)
	}
	r := rows[0]
	if r.AccountID != 10 || r.Model != "a" || !near(r.BasePct, 50) || !near(r.Pct, 1) || r.Cap > 0.011 {
		t.Fatalf("份额应该压到最低 1%%：%+v", r)
	}
	if !strings.Contains(r.Why, "不暂停分配") {
		t.Fatalf("原因要写明没有暂停：%q", r.Why)
	}
}

func TestSqueezedEmptyWhenNothingToShow(t *testing.T) {
	st := squeezeTestState(time.Now())

	g := runtime.New() // 没有任何失败记录
	if rows := (&Service{Guard: g}).squeezed(st); rows == nil || len(rows) != 0 {
		t.Fatalf("没有故障时应该是空数组，不是 nil：%+v", rows)
	}

	squeezeFeed(g, 10, "a", 4, 4)
	squeezeFeed(g, 11, "a", 8, 0)
	c := g.Config()
	c.Enabled = false
	g.SetConfig(c)
	if rows := (&Service{Guard: g}).squeezed(st); rows == nil || len(rows) != 0 {
		t.Fatalf("故障保护关闭时不该列任何账号：%+v", rows)
	}

	if rows := (&Service{}).squeezed(st); rows == nil || len(rows) != 0 {
		t.Fatalf("没有故障保护时不该 panic，也不该列任何账号：%+v", rows)
	}
}
