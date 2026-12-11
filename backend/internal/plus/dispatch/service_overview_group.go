package dispatch

import (
	"context"
	"math"
	"slices"
	"sort"
	"time"
)

// 分组页：每个账号在这个分组承接多少（摘要），以及每条线路（分组 × 模型）上各账号的目标份额 / 实际份额 / 份额偏差。
// 目标份额来自分配表（和线上执行同一份），实际份额来自近 24 小时的真实请求；两者差得多，说明分配没有落地
// （粘性会话、失败后换号重试都会造成偏差）。

const (
	devWarn   = 10.0 // 份额偏差达到这么多个百分点算「偏差大」
	devMinReq = 20   // 线路最近（上一整点起）请求不到这么多次，不判偏差（样本太少）
	deadMin   = 20   // 整条线路没有一次成功、且请求不少于这么多次，算「整条线路没有成功请求」
)

// GroupLaneRow 一个账号在一条线路上
type GroupLaneRow struct {
	AccountID  int64       `json:"account_id"`
	Weight     float64     `json:"weight"`
	BaseSource string      `json:"base_source"`          // manual 人工设定 | auto 自动权重 | 空 = 没设（默认权重）
	Auto       *AutoDetail `json:"auto,omitempty"`       // 自动权重是怎么算出来的
	ExpiresAt  *time.Time  `json:"expires_at,omitempty"` // 人工设定什么时候到期
	State      string      `json:"state"`                // 见 State* 常量
	Inherited  bool        `json:"inherited,omitempty"`  // 这条线路上没有自己的证据，状态随账号整体
	Locked     bool        `json:"locked,omitempty"`
	Hard       bool        `json:"hard,omitempty"`   // 权重 0 且勾了「一起停掉」：不接任何请求
	Recent     bool        `json:"recent,omitempty"` // 这条线路上有人工设定刚调整过（不足 24 小时），实际份额还含调整前的流量，偏差先不判断
	BasePct    float64     `json:"base_pct"`         // 只看基准权重时的份额（%）
	Target     float64     `json:"target"`           // 目标份额（%）
	Actual     float64     `json:"actual"`           // 实际份额（%）：最近，上一个整点到现在（和此刻的目标比才有意义）
	Actual24   float64     `json:"actual_24h"`       // 近 24 小时的实际份额（%）
	Dev        float64     `json:"dev"`              // 最近的实际 − 目标（百分点）
	OK         int64       `json:"ok"`
	Fail       int64       `json:"fail"`
}

// GroupLane 一条线路（只列近 24 小时有流量的）
type GroupLane struct {
	Model    string         `json:"model"`
	OK       int64          `json:"ok"`
	Fail     int64          `json:"fail"`
	Rows     []GroupLaneRow `json:"rows"`
	Idle     []int64        `json:"idle"`                // 零权重又没有流量的账号，不占一行
	IdleRows []GroupLaneRow `json:"idle_rows"`           // 这些账号的明细（权重来源、状态），页面用来写「为什么没流量」
	OnlyZero bool           `json:"only_zero"`           // 只有零权重的账号在接
	Dead     bool           `json:"dead"`                // 整条线路没有成功请求
	Failing  int            `json:"failing"`             // 调用失败多的账号数
	Guarded  int            `json:"guarded"`             // 被故障保护暂停或压低的账号数
	MaxDev   float64        `json:"max_dev"`             // 份额偏差最大的那个账号偏了多少（样本不够时为 0）
	Bad      bool           `json:"bad"`                 // 有问题的排前面
	NoRecent bool           `json:"no_recent,omitempty"` // 最近窗口内没有请求：各账号 Actual 是没有数据，不是 0%；前端显示「—」
}

// GroupAccount 一个账号在这个分组里承接多少（各线路的份额按线路请求量折算）
type GroupAccount struct {
	AccountID int64    `json:"account_id"`
	States    []string `json:"states"`
	Target    float64  `json:"target"`
	Actual    float64  `json:"actual"`     // 最近（上一个整点到现在）
	Actual24  float64  `json:"actual_24h"` // 近 24 小时
	Dev       float64  `json:"dev"`
	NoRecent  bool     `json:"no_recent,omitempty"` // 最近窗口内整条分组都没有请求：份额不是 0，是没有数据；前端显示「—」而不是「0%」
	OK        int64    `json:"ok"`
	Fail      int64    `json:"fail"`
	Lanes     int      `json:"lanes"`            // 它在几条线路上
	OffLanes  int      `json:"off_lanes"`        // 其中份额偏差大的线路数
	Recent    bool     `json:"recent,omitempty"` // 有线路的权重刚调整过（不足 24 小时），偏差先不判断
}

// GroupDetail 分组页
type GroupDetail struct {
	Apply    bool           `json:"apply"`
	AsOf     time.Time      `json:"as_of"`
	Group    OverviewGroup  `json:"group"`
	Accounts []GroupAccount `json:"accounts"`
	Lanes    []GroupLane    `json:"lanes"`
	Manual   []ActiveRule   `json:"manual"` // 这个分组里的人工设定（不含初始基线）
	Names    NameMap        `json:"names"`
	// Strategy 这个分组生效的自动权重策略（balanced / quality / cost）；空 = 自动分配关着
	Strategy string `json:"strategy,omitempty"`
	// StrategyInherited true = 没单独设，用的是全局默认（页面上写「继承全局」）
	StrategyInherited bool `json:"strategy_inherited,omitempty"`
}

// GroupDetail 近 24 小时的分组页
func (s *Service) GroupDetail(ctx context.Context, groupID int64) (*GroupDetail, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.groupDetailOf(st, groupID)
	if err != nil {
		return nil, err
	}
	d.Manual = s.manualRulesOf(ctx, st, groupID)
	return d, nil
}

// rowState 一个账号在一条线路上的调度状态：先看故障保护，再看这条线路上自己的失败，
// 然后是账号整体（线路上没有自己的证据时随账号整体），最后是零权重 / 新接入
func rowState(st *state, r AllocRow, lane, day Agg) (string, bool) {
	if g := guardState(r); g != "" {
		return g, false
	}
	switch {
	case isFailing(lane.Requests, lane.Failed()):
		return StateFailing, false
	case r.Weight > 0 && isFailing(day.Requests, day.Failed()):
		return StateFailing, true
	case r.Weight <= 0:
		return StateZero, false
	}
	if isNewcomerRamp(r) { // 这条线路上正在放量验证（新账号、新加的模型、很久没流量又回来的）
		return StateFresh, false
	}
	return StateNormal, false
}

type tally struct {
	t        float64 // 按线路最近的请求量折算的目标份额之和
	ok, fail int64
	recentN  int64 // 最近（上一个整点起）的请求
	lanes    int
	off      int
	recent   int
	states   map[string]int
}

func (s *Service) groupDetailOf(st *state, groupID int64) (*GroupDetail, error) {
	g := st.cat.Groups[groupID]
	if g == nil {
		return nil, ErrNotFound
	}
	sys := s.systemLayers()
	l := NewLanes(st.cat, st.tr, st.rules, sys...).WithLocks(st.locks)
	from := st.tr.NowBucket() - 23*3600
	near := st.tr.NowBucket() - 3600 // 「最近」：上一个整点到现在（小时桶的粒度，60 到 120 分钟）
	_, byGroup := ruleCounts(st.rules)
	day := map[int64]Agg{}
	dayOf := func(id int64) Agg {
		if d, hit := day[id]; hit {
			return d
		}
		d := st.tr.Sum(TFilter{Account: id, From: from})
		day[id] = d
		return d
	}

	out := &GroupDetail{Apply: st.cfg.Apply, AsOf: st.now, Accounts: []GroupAccount{}, Lanes: []GroupLane{}, Names: st.names()}
	if st.cfg.Auto.Enabled {
		out.Strategy = st.cfg.Auto.StrategyFor(groupID)
		out.StrategyInherited = st.cfg.Auto.Strategies[groupID] == ""
	}
	out.Group = OverviewGroup{ID: groupID, Name: g.Name, Platform: g.Platform}
	for _, id := range g.Accounts {
		if a := st.cat.Accounts[id]; a != nil && a.Serving() {
			out.Group.Serving++
		}
	}
	st.tr.Each(TFilter{Group: groupID, From: from}, func(r *TRow) {
		if a := st.cat.Accounts[r.Account]; a != nil && a.Serving() {
			out.Group.OK += r.Requests
			out.Group.Fail += r.Failed()
		}
	})

	sum := map[int64]*tally{}
	var sumTotal, sumNear int64
	for _, m := range l.GroupModels(groupID) {
		al, found := l.explain(groupID, m)
		if !found {
			continue
		}
		lane := GroupLane{Model: al.Model, Rows: []GroupLaneRow{}, Idle: []int64{}, IdleRows: []GroupLaneRow{}, OnlyZero: al.Mode == "fallback"}
		per := make(map[int64]Agg, len(al.Rows))
		perNear := make(map[int64]int64, len(al.Rows))
		var nearTotal int64
		for _, r := range al.Rows {
			d := st.tr.Sum(TFilter{Account: r.AccountID, Group: groupID, Model: al.Model, From: from})
			per[r.AccountID] = d
			lane.OK += d.Requests
			lane.Fail += d.Failed()
			n := st.tr.Sum(TFilter{Account: r.AccountID, Group: groupID, Model: al.Model, From: near}).Total()
			perNear[r.AccountID] = n
			nearTotal += n
		}
		lane.NoRecent = nearTotal == 0
		total := lane.OK + lane.Fail
		// 线路上任何一个账号的人工设定刚调整过，整条线路各账号的份额都在重新分配，实际份额还含调整前的流量
		recent := false
		for _, r := range al.Rows {
			recent = recent || recentRule(st.rules, groupID, al.Model, r.AccountID, st.now)
		}
		sumTotal += total
		sumNear += nearTotal
		for _, r := range al.Rows {
			d := per[r.AccountID]
			row := GroupLaneRow{AccountID: r.AccountID, Weight: r.Weight, BaseSource: r.BaseSource, Auto: r.Auto, ExpiresAt: r.ExpiresAt, Locked: r.Locked, Hard: r.Weight <= 0 && r.Gate == "block",
				BasePct: r.BasePct, Target: r.Pct, OK: d.Requests, Fail: d.Failed()}
			if total > 0 {
				row.Actual24 = round1(float64(d.Total()) * 100 / float64(total))
			}
			if nearTotal > 0 {
				row.Actual = round1(float64(perNear[r.AccountID]) * 100 / float64(nearTotal))
			}
			row.Dev = round1(row.Actual - row.Target)
			row.State, row.Inherited = rowState(st, r, d, dayOf(r.AccountID))
			row.Recent = recent

			t := sum[r.AccountID]
			if t == nil {
				t = &tally{states: map[string]int{}}
				sum[r.AccountID] = t
			}
			t.t += row.Target * float64(nearTotal) / 100
			t.recentN += perNear[r.AccountID]
			t.ok += d.Requests
			t.fail += d.Failed()
			t.lanes++
			t.states[row.State]++
			if row.Recent {
				t.recent++
			}
			if nearTotal >= devMinReq && !row.Recent && math.Abs(row.Dev) >= devWarn {
				t.off++
			}

			if r.Weight <= 0 && d.Total() == 0 {
				lane.Idle = append(lane.Idle, r.AccountID)
				lane.IdleRows = append(lane.IdleRows, row)
				continue
			}
			if nearTotal >= devMinReq && !row.Recent {
				lane.MaxDev = math.Max(lane.MaxDev, math.Abs(row.Dev))
			}
			switch row.State {
			case StateFailing:
				lane.Failing++
			case StatePaused, StateReduced:
				lane.Guarded++
			}
			lane.Rows = append(lane.Rows, row)
		}
		lane.Dead = lane.OK == 0 && total >= deadMin
		// 没有 Open 的账号：剩下的只有人工零权重的在接（OnlyZero，人有意为之）；整条线路都没有成功请求另算 Dead
		lane.OnlyZero = al.Mode == "fallback"
		lane.Bad = lane.Dead || lane.Failing > 0 || lane.MaxDev >= devWarn
		out.Lanes = append(out.Lanes, lane)
	}
	sort.SliceStable(out.Lanes, func(i, j int) bool {
		x, y := out.Lanes[i], out.Lanes[j]
		if x.Bad != y.Bad {
			return x.Bad
		}
		if tx, ty := x.OK+x.Fail, y.OK+y.Fail; tx != ty {
			return tx > ty
		}
		return x.Model < y.Model
	})

	for id, t := range sum {
		ga := GroupAccount{AccountID: id, States: []string{}, OK: t.ok, Fail: t.fail, Lanes: t.lanes, OffLanes: t.off, Recent: t.recent > 0}
		if sumTotal > 0 {
			ga.Actual24 = round1(float64(t.ok+t.fail) * 100 / float64(sumTotal))
		}
		if sumNear > 0 {
			ga.Target = round1(t.t * 100 / float64(sumNear))
			ga.Actual = round1(float64(t.recentN) * 100 / float64(sumNear))
			ga.Dev = round1(ga.Actual - ga.Target)
		} else {
			ga.NoRecent = true // 最近窗口无请求：Target/Actual 保持零，前端用「—」而不是「0%」
		}
		// 一个账号在分组里只亮最重的一个故障状态；零权重要多数线路都是 0 才算，个别线路为 0 只在那条线路里标
		for _, k := range []string{StatePaused, StateReduced, StateFailing} {
			if t.states[k] > 0 {
				ga.States = append(ga.States, k)
				break
			}
		}
		if byGroup[groupAcc{groupID, id}].mostlyZero() {
			ga.States = append(ga.States, StateZero)
			out.Group.ZeroAccounts++
		}
		if t.states[StateFresh] > 0 {
			ga.States = append(ga.States, StateFresh)
		}
		if slices.Contains(ga.States, StatePaused) || slices.Contains(ga.States, StateReduced) {
			out.Group.Guarded++
		}
		if len(ga.States) == 0 {
			ga.States = append(ga.States, StateNormal)
		}
		out.Accounts = append(out.Accounts, ga)
	}
	sort.SliceStable(out.Accounts, func(i, j int) bool {
		x, y := out.Accounts[i], out.Accounts[j]
		if tx, ty := x.OK+x.Fail, y.OK+y.Fail; tx != ty {
			return tx > ty
		}
		return x.AccountID < y.AccountID
	})
	return out, nil
}
