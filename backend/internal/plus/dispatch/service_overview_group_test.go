//go:build unit

package dispatch

import (
	"slices"
	"testing"
	"time"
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

// 实际份额看最近（上一个整点起），近 24 小时的另给：昨天全是 10 号在接、最近全是 11 号，偏差按最近算
func TestGroupDetailActualIsRecent(t *testing.T) {
	now := time.Now()
	old := row(10, "a", 1000)
	old.Bucket = now.Truncate(time.Hour).Add(-10 * time.Hour).Unix()
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now, old, row(11, "a", 50))}
	d, err := (&Service{}).groupDetailOf(st, 1)
	if err != nil {
		t.Fatal(err)
	}
	a := laneOf(d, "a")
	var r10, r11 *GroupLaneRow
	for i := range a.Rows {
		switch a.Rows[i].AccountID {
		case 10:
			r10 = &a.Rows[i]
		case 11:
			r11 = &a.Rows[i]
		}
	}
	if r10 == nil || r11 == nil || !near(r10.Actual, 0) || !near(r11.Actual, 100) {
		t.Fatalf("最近全是 11 号在接：10 号 0%%、11 号 100%%：%+v %+v", r10, r11)
	}
	if r10.Actual24 < 90 || r11.Actual24 > 10 {
		t.Fatalf("近 24 小时的份额另给（10 号约 95%%）：%+v %+v", r10, r11)
	}
	if !near(r11.Dev, r11.Actual-r11.Target) {
		t.Fatalf("偏差按最近的实际份额算：%+v", r11)
	}
}
