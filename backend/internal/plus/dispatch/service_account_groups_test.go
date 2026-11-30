//go:build unit

package dispatch

import (
	"slices"
	"testing"
	"time"
)

// 账号详情的「所在分组」：数字是这个账号自己在这个分组的，不是整个分组的。
// 线上摸鱼free账号 24 小时 0 成功、278 失败，分组整体成功率九成，旧页面每个分组都是绿的。
func TestAccountGroupsAreAccountOwn(t *testing.T) {
	st := boardState(time.Now()) // 账号 10：60 次成功；账号 11：30 次全失败（同一个分组 1、同一条线路 a）
	s := &Service{}
	bad := s.accountGroups(st, st.cat.Accounts[11])
	if len(bad) != 1 {
		t.Fatalf("账号 11 只在分组 1：%+v", bad)
	}
	g := bad[0]
	if g.OK != 0 || g.Fail != 30 {
		t.Fatalf("应该是账号 11 自己的 0 成功、30 失败，不能混进账号 10 的 60 次成功：%+v", g)
	}
	if !slices.Contains(g.States, StateFailing) {
		t.Fatalf("账号 11 在这个分组是调用失败多：%+v", g.States)
	}
	if len(g.Lanes) != 1 || g.Lanes[0].Model != "a" || g.Lanes[0].AccountID != 11 || g.Lanes[0].State != StateFailing {
		t.Fatalf("线路明细只列它自己那一行，带上模型：%+v", g.Lanes)
	}
	good := s.accountGroups(st, st.cat.Accounts[10])[0]
	if good.OK != 60 || good.Fail != 0 || !slices.Contains(good.States, StateNormal) {
		t.Fatalf("账号 10 自己的 60 次成功：%+v", good)
	}
	if good.Target+g.Target < 99 || good.Actual+g.Actual < 99 {
		t.Fatalf("两个账号的目标、实际份额加起来是 100%%（和分组页同一个口径）：%+v %+v", good, g)
	}
}

// 「故障保护中」写出是哪几个账号、哪些模型；暂停分配的排前面
func TestGuardedByGroupListsAccountsAndModels(t *testing.T) {
	al := &AllocationView{Lanes: []AllocLane{
		{GroupID: 1, Model: "a", Rows: []AllocRow{
			{AccountID: 11, Weight: 1, Gate: "open", Cap: 0.01, Pct: 1, BasePct: 50},
			{AccountID: 10, Weight: 1, Gate: "open", Cap: 1, Pct: 99, BasePct: 50},
		}},
		{GroupID: 1, Model: "b", Rows: []AllocRow{
			{AccountID: 12, Weight: 1, Gate: "block", BasePct: 50},
			{AccountID: 11, Weight: 1, Gate: "open", Cap: 0.05, Pct: 5, BasePct: 50},
		}},
		{GroupID: 2, Model: "a", Rows: []AllocRow{
			{AccountID: 11, Weight: 1, Gate: "open", Cap: 0.01, Pct: 1, BasePct: 30},
			{AccountID: 13, Weight: 0, Gate: "fallback", Pct: 0, BasePct: 0}, // 零权重不算故障保护
		}},
	}}
	m := guardedByGroup(al)
	g1 := guardedList(m[1])
	if len(g1) != 2 || g1[0].AccountID != 12 || !g1[0].Paused || g1[1].AccountID != 11 || !slices.Equal(g1[1].Models, []string{"a", "b"}) {
		t.Fatalf("分组 1：暂停分配的 12 在前，11 带上 a、b 两个模型：%+v", g1)
	}
	if g2 := guardedList(m[2]); len(g2) != 1 || g2[0].AccountID != 11 || g2[0].Paused {
		t.Fatalf("分组 2 只有 11（份额被压低），零权重的 13 不算：%+v", g2)
	}
}
