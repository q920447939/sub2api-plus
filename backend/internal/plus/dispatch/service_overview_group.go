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

// GroupLane 一条线路（只列近 24 小时或当前窗口有流量的）
type GroupLane struct {
	Model          string         `json:"model"`
	OK             int64          `json:"ok"`
	Fail           int64          `json:"fail"`
	ClientFailRate float64        `json:"client_fail_rate"`
	TTFTMs         *float64       `json:"ttft_ms,omitempty"`
	TPS            *float64       `json:"tps,omitempty"`
	CacheRate      *float64       `json:"cache_rate"`
	Rows           []GroupLaneRow `json:"rows"`
	Idle           []int64        `json:"idle"`                // 零权重又没有流量的账号，不占一行
	IdleRows       []GroupLaneRow `json:"idle_rows"`           // 这些账号的明细（权重来源、状态），页面用来写「为什么没流量」
	OnlyZero       bool           `json:"only_zero"`           // 只有零权重的账号在接
	Dead           bool           `json:"dead"`                // 整条线路没有成功请求或无可用账号
	Failing        int            `json:"failing"`             // 调用失败多的账号数
	Guarded        int            `json:"guarded"`             // 被故障保护暂停或压低的账号数
	MaxDev         float64        `json:"max_dev"`             // 份额偏差最大的那个账号偏了多少（样本不够时为 0）
	Bad            bool           `json:"bad"`                 // 有问题的排前面
	NoRecent       bool           `json:"no_recent,omitempty"` // 最近窗口内没有请求：各账号 Actual 是没有数据，不是 0%；前端显示「—」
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

// SharedBadGroupRef 跨分组共享坏账号关联的其他异常分组
type SharedBadGroupRef struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Platform string  `json:"platform"`
	FailRate float64 `json:"fail_rate"`
	State    string  `json:"state"`
}

// SharedBadAccount 在当前分组异常、同时也在其他分组异常的共享账号
type SharedBadAccount struct {
	AccountID   int64               `json:"account_id"`
	AccountName string              `json:"account_name"`
	Reason      string              `json:"reason"`
	OtherGroups []SharedBadGroupRef `json:"other_groups"`
}

// TrendPoint 24h UTC 整点趋势单点
type TrendPoint struct {
	T              int64    `json:"t"`
	Requests       int64    `json:"requests"`
	Errors         int64    `json:"errors"`
	Limited        int64    `json:"limited"`
	ClientTotal    int64    `json:"client_total"`
	ClientFailRate float64  `json:"client_fail_rate"`
	TTFTMs         *float64 `json:"ttft_ms"`
	CacheRate      *float64 `json:"cache_rate"`
	CacheRead      int64    `json:"cache_read"`
	CacheTotal     int64    `json:"cache_total"`
	TPS            *float64 `json:"tps"`
	TPSN           int64    `json:"tps_n"`
}

// GroupTrend 24h UTC 整点趋势
type GroupTrend struct {
	BucketSec int          `json:"bucket_sec"`
	From      time.Time    `json:"from"`
	To        time.Time    `json:"to"`
	Points    []TrendPoint `json:"points"`
}

// FailureSlice 当前窗口失败构成切片
type FailureSlice struct {
	Category string  `json:"category"`
	Label    string  `json:"label"`
	Count    int64   `json:"count"`
	Share    float64 `json:"share"`
}

// CrossGroupSummary 账号跨分组健康摘要
type CrossGroupSummary struct {
	TotalGroups     int      `json:"total_groups"`
	FailingGroups   int      `json:"failing_groups"`
	OtherGroupNames []string `json:"other_group_names"`
}

// AccountAttributionRow 分组下账号诊断归因行
type AccountAttributionRow struct {
	AccountID       int64              `json:"account_id"`
	Name            string             `json:"name"`
	Platform        string             `json:"platform"`
	Status          string             `json:"status"`
	Schedulable     bool               `json:"schedulable"`
	Share           float64            `json:"share"`
	Requests        int64              `json:"requests"`
	AttemptFails    int64              `json:"attempt_fails"`
	AttemptFailRate float64            `json:"attempt_fail_rate"`
	TTFTMs          *float64           `json:"ttft_ms"`
	TPS             *float64           `json:"tps"`
	CacheRate       *float64           `json:"cache_rate"`
	TopModel        string             `json:"top_model"`
	TopReason       string             `json:"top_reason"`
	BlockReason     string             `json:"block_reason"`
	Concurrency     int                `json:"concurrency"`
	MaxConcurrency  int                `json:"max_concurrency"`
	Waiting         int                `json:"waiting"`
	ProbeItemID     int64              `json:"probe_item_id"`
	CrossGroup      *CrossGroupSummary `json:"cross_group,omitempty"`
}

// GroupDetail 分组页
type GroupDetail struct {
	Apply               bool                    `json:"apply"`
	AsOf                time.Time               `json:"as_of"`
	WindowSec           int                     `json:"window_sec"`
	Group               OverviewGroup           `json:"group"`
	SharedBadAccounts   []SharedBadAccount      `json:"shared_bad_accounts"`
	Trend               *GroupTrend             `json:"trend"`
	Failures            []FailureSlice          `json:"failures"`
	Accounts            []GroupAccount          `json:"accounts"`
	Lanes               []GroupLane             `json:"lanes"`
	AccountAttributions []AccountAttributionRow `json:"account_attributions"`
	RealtimeUsers       []RealtimeUserRow       `json:"realtime_users"`
	WindowUsers         []WindowUserRow         `json:"window_users"`
	Manual              []ActiveRule            `json:"manual"` // 这个分组里的人工设定（不含初始基线）
	Names               NameMap                 `json:"names"`
	// Strategy 这个分组生效的自动权重策略（balanced / quality / cost）；空 = 自动分配关着
	Strategy string `json:"strategy,omitempty"`
	// StrategyInherited true = 没单独设，用的是全局默认（页面上写「继承全局」）
	StrategyInherited bool `json:"strategy_inherited,omitempty"`
}

// GroupDetail 按指定时间窗（900 | 3600 | 86400）的分组页
func (s *Service) GroupDetail(ctx context.Context, groupID int64, windowSec int) (*GroupDetail, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	d, err := s.groupDetailWithWindow(ctx, st, groupID, windowSec)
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
	case isFailing(lane.Requests, lane.accountFailed()):
		return StateFailing, false
	case r.Weight > 0 && isFailing(day.Requests, day.accountFailed()):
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
	return s.groupDetailWithWindow(context.Background(), st, groupID, 86400)
}

func buildGroupTrend(tr *TrafficSet, now time.Time, groupID int64) *GroupTrend {
	ref := now
	if tr != nil && !tr.NowAt.IsZero() {
		ref = tr.NowAt
	}
	if ref.IsZero() {
		ref = time.Now()
	}
	curUTC := ref.UTC().Truncate(time.Hour)
	fromUTC := curUTC.Add(-23 * time.Hour)
	toUTC := curUTC.Add(time.Hour)

	byBucket := map[int64]Agg{}
	ttftByBucket := map[int64][]weightedSample{}
	modelCacheRead24h := map[string]int64{}
	type modelCache struct{ read, total int64 }
	bucketModelCache := map[int64]map[string]modelCache{}

	if tr != nil {
		tr.Each(TFilter{Group: groupID, From: fromUTC.Unix(), To: toUTC.Unix()}, func(r *TRow) {
			byBucket[r.Bucket] = byBucket[r.Bucket].Add(r.Agg)
			if r.P50N > 0 && r.TTFTP50 > 0 {
				ttftByBucket[r.Bucket] = append(ttftByBucket[r.Bucket], weightedSample{val: r.TTFTP50, weight: r.P50N})
			}
			if r.Model != "" {
				modelCacheRead24h[r.Model] += r.CacheRead
				bm := bucketModelCache[r.Bucket]
				if bm == nil {
					bm = map[string]modelCache{}
					bucketModelCache[r.Bucket] = bm
				}
				mc := bm[r.Model]
				mc.read += r.CacheRead
				mc.total += r.CacheTotal
				bm[r.Model] = mc
			}
		})
	}
	points := make([]TrendPoint, 24)
	for i := 0; i < 24; i++ {
		ts := fromUTC.Add(time.Duration(i) * time.Hour).Unix()
		a := byBucket[ts]
		var cacheRead, cacheTotal int64
		for m, mc := range bucketModelCache[ts] {
			if modelCacheRead24h[m] > 0 {
				cacheRead += mc.read
				cacheTotal += mc.total
			}
		}
		pt := TrendPoint{
			T:              ts,
			Requests:       a.Requests,
			Errors:         a.ClientErrors,
			Limited:        a.ClientLimited,
			ClientTotal:    a.ClientTotal(),
			ClientFailRate: ratePct(a.ClientFail(), a.ClientTotal()),
			TTFTMs:         weightedMedianMs(ttftByBucket[ts]),
			CacheRead:      cacheRead,
			CacheTotal:     cacheTotal,
			CacheRate:      ratePctPtr(cacheRead, cacheTotal),
			TPSN:           a.TPSN,
		}
		if a.TPSN > 0 && a.GenMs > 0 && a.OutTokens > 0 {
			v := round1(float64(a.OutTokens) / (float64(a.GenMs) / 1000.0))
			pt.TPS = &v
		}
		points[i] = pt
	}
	return &GroupTrend{
		BucketSec: 3600,
		From:      fromUTC,
		To:        toUTC,
		Points:    points,
	}
}

func buildFailureComposition(agg Agg) []FailureSlice {
	total := agg.ClientFail()
	if total <= 0 {
		return []FailureSlice{}
	}
	type rawSlice struct {
		cat   string
		label string
		count int64
	}
	known := agg.ClientLimited + agg.Upstream5xx + agg.TimeoutFail + agg.AuthFail + agg.NoAccountFail
	other := total - known
	if other < 0 {
		other = 0
	}
	candidates := []rawSlice{
		{"rate_limit", "限流 429", agg.ClientLimited},
		{"upstream_5xx", "上游 5xx", agg.Upstream5xx},
		{"timeout", "超时 / 断流", agg.TimeoutFail},
		{"auth", "鉴权 / 余额", agg.AuthFail},
		{"no_account", "无可用账号", agg.NoAccountFail},
		{"other", "其他上游错误", other},
	}
	out := make([]FailureSlice, 0, len(candidates))
	for _, c := range candidates {
		if c.count <= 0 {
			continue
		}
		out = append(out, FailureSlice{
			Category: c.cat,
			Label:    c.label,
			Count:    c.count,
			Share:    ratePct(c.count, total),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Category < out[j].Category
	})
	return out
}

func probeItemIDForAccount(st *state, a *CatAccount) int64 {
	if st == nil || st.det == nil || a == nil {
		return 0
	}
	items := slices.Clone(st.det.Items)
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })

	isJudging := func(it Item) bool {
		if !it.Enabled {
			return false
		}
		if st.det.reg == nil {
			return true
		}
		return st.det.reg.Spec(it.Type).Judges
	}

	// 1. 第一个正在失败的判定类检测项
	models := st.accountModels(a)
	for _, it := range items {
		if !isJudging(it) {
			continue
		}
		for _, m := range models {
			if st.modelProbe(it, a, m.Model).State == "fail" {
				return it.ID
			}
		}
	}

	// 2. 第一个匹配账号平台（含 composite 分组内账号自身平台）的启用计划所引用的启用检测项
	plans := slices.Clone(st.det.Plans)
	sort.Slice(plans, func(i, j int) bool { return plans[i].ID < plans[j].ID })
	for _, p := range plans {
		if !p.Enabled || p.Platform != a.Platform {
			continue
		}
		if len(p.AccountIDs) > 0 && !containsID(p.AccountIDs, a.ID) {
			continue
		}
		if it := st.det.Item(p.ItemID); it != nil && it.Enabled {
			return it.ID
		}
	}

	// 3. 第一个启用的判定类检测项 -> 第一个启用的检测项
	for _, it := range items {
		if isJudging(it) {
			return it.ID
		}
	}
	for _, it := range items {
		if it.Enabled {
			return it.ID
		}
	}
	return 0
}

func (s *Service) accountBadStateInGroup(st *state, al *AllocationView, groupID int64, a *CatAccount, accAgg Agg,
	gateCfg GateConfig, gateStates map[int64]GateState, hasGate bool) (bad bool, stateStr string) {
	if a == nil {
		return false, ""
	}
	req, fails := accAgg.Requests, accAgg.AttemptFails()
	failRate := ratePct(fails, req+fails)
	if (fails >= 5 && failRate >= 10) || isFailing(req, fails) {
		bad = true
		stateStr = "failing"
	}
	okServ, blockReason := s.groupAccountStatus(st, al, groupID, a, gateCfg, gateStates, hasGate)
	if !okServ {
		switch blockReason {
		case "guard_paused":
			bad = true
			stateStr = "paused"
		case "gate_balance", "gate_key":
			bad = true
			if stateStr == "" {
				stateStr = "blocked"
			}
		}
	} else if blockReason == "gate_balance_fallback" || blockReason == "gate_key_fallback" {
		bad = true
		if stateStr == "" {
			stateStr = "blocked"
		}
	}
	return bad, stateStr
}

func (s *Service) groupDetailWithWindow(ctx context.Context, st *state, groupID int64, windowSec int) (*GroupDetail, error) {
	if st == nil || st.cat == nil {
		return nil, ErrNotFound
	}
	g := st.cat.Groups[groupID]
	if g == nil {
		return nil, ErrNotFound
	}
	win := normalizeWindowSec(windowSec)
	now := effectiveNow(st)

	sys := s.systemLayers()
	l := NewLanes(st.cat, st.tr, st.rules, sys...).WithLocks(st.locks)
	al := s.allocationOf(st)

	var from, near int64
	if st.tr != nil {
		nb := st.tr.NowBucket()
		from = nb - 23*3600
		near = nb - 3600
	}
	_, byGroup := ruleCounts(st.rules)
	day := map[int64]Agg{}
	dayOf := func(id int64) Agg {
		if d, hit := day[id]; hit {
			return d
		}
		var d Agg
		if st.tr != nil {
			d = st.tr.Sum(TFilter{Account: id, From: from})
		}
		day[id] = d
		return d
	}

	var narrow *narrowWindowData
	if win != 86400 && s.DB != nil {
		var err error
		narrow, err = s.loadNarrowWindowCached(ctx, st, win, now)
		if err != nil {
			return nil, err
		}
	}

	conc := st.cat.Concurrency(ctx, s.DB, s.Ops, []int64{groupID}, true)

	var gateCfg GateConfig
	var gateStates map[int64]GateState
	hasGate := s.GateLayer != nil
	if hasGate {
		gateCfg = s.GateLayer.Config()
		gateStates = s.GateLayer.States()
	}

	out := &GroupDetail{
		Apply:               st.cfg.Apply,
		AsOf:                st.now,
		WindowSec:           win,
		SharedBadAccounts:   []SharedBadAccount{},
		Trend:               buildGroupTrend(st.tr, st.now, groupID),
		Failures:            []FailureSlice{},
		Accounts:            []GroupAccount{},
		Lanes:               []GroupLane{},
		AccountAttributions: []AccountAttributionRow{},
		RealtimeUsers:       []RealtimeUserRow{},
		WindowUsers:         []WindowUserRow{},
		Manual:              []ActiveRule{},
		Names:               st.names(),
	}
	if win != 86400 && s.DB != nil {
		out.AsOf = now
	}
	if list := conc.RealtimeUsers[groupID]; len(list) > 0 {
		out.RealtimeUsers = list
	}
	if s.DB != nil {
		wu, err := s.windowUsersCached(ctx, st, groupID, win, now)
		if err != nil {
			return nil, err
		}
		out.WindowUsers = wu
	}
	if st.cfg.Auto.Enabled {
		out.Strategy = st.cfg.Auto.StrategyFor(groupID)
		out.StrategyInherited = st.cfg.Auto.Strategies[groupID] == ""
	}

	// 计算窗口聚合数据（按分组、按账号、按模型）
	groupAgg := Agg{}
	byAccAgg := map[int64]Agg{}
	byModelAgg := map[string]Agg{}
	byAccModelN := map[int64]map[string]int64{}
	byAccModelAgg := map[int64]map[string]Agg{}
	byAccTTFT := map[int64][]weightedSample{}

	recordWindowAgg := func(gid, aid int64, model string, a Agg) {
		if gid != groupID {
			return
		}
		groupAgg = groupAgg.Add(a)
		if model != "" {
			byModelAgg[model] = byModelAgg[model].Add(a)
		}
		if aid > 0 {
			byAccAgg[aid] = byAccAgg[aid].Add(a)
			if a.P50N > 0 && a.TTFTP50 > 0 {
				byAccTTFT[aid] = append(byAccTTFT[aid], weightedSample{val: a.TTFTP50, weight: a.P50N})
			}
			if model != "" {
				mm := byAccModelN[aid]
				if mm == nil {
					mm = map[string]int64{}
					byAccModelN[aid] = mm
				}
				mm[model] += a.Requests + a.AttemptFails()
				ma := byAccModelAgg[aid]
				if ma == nil {
					ma = map[string]Agg{}
					byAccModelAgg[aid] = ma
				}
				ma[model] = ma[model].Add(a)
			}
		}
	}

	if win != 86400 && narrow != nil {
		for k, a := range narrow.ByKey {
			recordWindowAgg(k.Group, k.Account, k.Model, a)
		}
	} else if st.tr != nil {
		st.tr.Each(TFilter{Group: groupID, From: from}, func(r *TRow) {
			recordWindowAgg(r.Group, r.Account, r.Model, r.Agg)
		})
	}

	guarded := guardedByGroup(al)
	out.Group = OverviewGroup{
		ID:              groupID,
		Name:            g.Name,
		Platform:        g.Platform,
		Strategy:        out.Strategy,
		Accounts:        len(g.Accounts),
		Guarded:         len(guarded[groupID]),
		GuardedAccounts: guardedList(guarded[groupID]),
		Concurrency:     conc.GroupSlots[groupID],
		Users:           conc.GroupUsers[groupID],
		Keys:            conc.GroupKeys[groupID],
		TopModels:       []OverviewModelStat{},
		Reasons:         []string{},
	}
	populateGroupLanesSummary(&out.Group, al, groupID)
	for _, id := range g.Accounts {
		a := st.cat.Accounts[id]
		if a == nil || !a.Serving() {
			continue
		}
		okServ, _ := s.groupAccountStatus(st, al, groupID, a, gateCfg, gateStates, hasGate)
		if !okServ {
			out.Group.BlockedAccounts++
			continue
		}
		out.Group.Serving++
		if byGroup[groupAcc{groupID, id}].mostlyZero() {
			out.Group.ZeroAccounts++
		}
	}
	metricsIn := collectGroupMetricsInput(st, narrow, groupID, win)
	populateOverviewGroupMetrics(&out.Group, metricsIn)
	judgeOverviewGroup(&out.Group)
	out.Failures = buildFailureComposition(groupAgg)

	// 线路份额表与窗口指标（严格同步 windowSec：900 | 3600 | 86400）
	populateLaneWindowMetrics := func(lane *GroupLane, ma Agg, ttftSamples []weightedSample, baseAgg Agg) {
		lane.OK = ma.Requests
		lane.Fail = ma.ClientFail()
		lane.ClientFailRate = ratePct(ma.ClientFail(), ma.ClientTotal())
		lane.TTFTMs = weightedMedianMs(ttftSamples)
		if ma.TPSN > 0 && ma.GenMs > 0 && ma.OutTokens > 0 {
			lane.TPS = round1Ptr(float64(ma.OutTokens) / (float64(ma.GenMs) / 1000.0))
		}
		if ma.CacheTotal > 0 && !(ma.CacheRead == 0 && baseAgg.CacheRead == 0) {
			lane.CacheRate = ratePctPtr(ma.CacheRead, ma.CacheTotal)
		}
	}

	seenModel := map[string]bool{}
	groupModels := l.GroupModels(groupID)
	models := make([]laneModel, 0, len(groupModels)+len(byModelAgg))
	for _, lm := range groupModels {
		if lm.Model == "" || seenModel[lm.Model] {
			continue
		}
		seenModel[lm.Model] = true
		models = append(models, lm)
	}
	var extraModels []string
	for m := range byModelAgg {
		if m != "" && !seenModel[m] {
			seenModel[m] = true
			extraModels = append(extraModels, m)
		}
	}
	sort.Strings(extraModels)
	for _, m := range extraModels {
		models = append(models, laneModel{Model: m, N: byModelAgg[m].ClientTotal()})
	}

	sum := map[int64]*tally{}
	var sumTotal, sumWin int64
	for _, m := range models {
		ma := byModelAgg[m.Model]
		alLane, found := l.explain(groupID, m)
		if !found {
			if ma.ClientTotal() <= 0 {
				continue
			}
			lane := GroupLane{
				Model:    m.Model,
				Rows:     []GroupLaneRow{},
				Idle:     []int64{},
				IdleRows: []GroupLaneRow{},
				Dead:     true,
				Bad:      true,
			}
			populateLaneWindowMetrics(&lane, ma, metricsIn.CurTTFTByModel[m.Model], metricsIn.BaseByModel[m.Model])
			out.Lanes = append(out.Lanes, lane)
			continue
		}
		lane := GroupLane{Model: alLane.Model, Rows: []GroupLaneRow{}, Idle: []int64{}, IdleRows: []GroupLaneRow{}, OnlyZero: alLane.Mode == "fallback"}
		populateLaneWindowMetrics(&lane, ma, metricsIn.CurTTFTByModel[alLane.Model], metricsIn.BaseByModel[alLane.Model])

		per := make(map[int64]Agg, len(alLane.Rows))
		perWin := make(map[int64]int64, len(alLane.Rows))
		var ok24, fail24, winTotal int64
		for _, r := range alLane.Rows {
			var d Agg
			if st.tr != nil {
				d = st.tr.Sum(TFilter{Account: r.AccountID, Group: groupID, Model: alLane.Model, From: from})
			}
			var n int64
			switch {
			case win != 86400 && narrow != nil:
				ka := narrow.ByKey[TKey{Group: groupID, Account: r.AccountID, Model: alLane.Model}]
				n = ka.Requests + ka.AttemptFails()
			case win == 86400:
				n = d.Requests + d.accountFailed()
			case st.tr != nil:
				nearAgg := st.tr.Sum(TFilter{Account: r.AccountID, Group: groupID, Model: alLane.Model, From: near})
				n = nearAgg.Requests + nearAgg.accountFailed()
			}
			per[r.AccountID] = d
			ok24 += d.Requests
			fail24 += d.accountFailed()
			perWin[r.AccountID] = n
			winTotal += n
		}
		lane.NoRecent = winTotal == 0
		total24 := ok24 + fail24
		recent := false
		for _, r := range alLane.Rows {
			recent = recent || recentRule(st.rules, groupID, alLane.Model, r.AccountID, st.now)
		}
		sumTotal += total24
		sumWin += winTotal
		for _, r := range alLane.Rows {
			d := per[r.AccountID]
			rowOK, rowFail := d.Requests, d.accountFailed()
			if win != 86400 && narrow != nil {
				ka := narrow.ByKey[TKey{Group: groupID, Account: r.AccountID, Model: alLane.Model}]
				rowOK = ka.Requests
				rowFail = ka.AttemptFails()
			}
			row := GroupLaneRow{AccountID: r.AccountID, Weight: r.Weight, BaseSource: r.BaseSource, Auto: r.Auto, ExpiresAt: r.ExpiresAt, Locked: r.Locked, Hard: r.Weight <= 0 && r.Gate == "block",
				BasePct: r.BasePct, Target: r.Pct, OK: rowOK, Fail: rowFail}
			if total24 > 0 {
				row.Actual24 = round1(float64(d.Requests+d.accountFailed()) * 100 / float64(total24))
			}
			if winTotal > 0 {
				row.Actual = round1(float64(perWin[r.AccountID]) * 100 / float64(winTotal))
				row.Dev = round1(row.Actual - row.Target)
			}
			row.State, row.Inherited = rowState(st, r, d, dayOf(r.AccountID))
			row.Recent = recent

			t := sum[r.AccountID]
			if t == nil {
				t = &tally{states: map[string]int{}}
				sum[r.AccountID] = t
			}
			t.t += row.Target * float64(winTotal) / 100
			t.recentN += perWin[r.AccountID]
			t.ok += d.Requests
			t.fail += d.accountFailed()
			t.lanes++
			t.states[row.State]++
			if row.Recent {
				t.recent++
			}
			if winTotal > 0 && winTotal >= devMinReq && !row.Recent && math.Abs(row.Dev) >= devWarn {
				t.off++
			}

			if r.Weight <= 0 && d.Requests+d.accountFailed() == 0 {
				lane.Idle = append(lane.Idle, r.AccountID)
				lane.IdleRows = append(lane.IdleRows, row)
				continue
			}
			if winTotal > 0 && winTotal >= devMinReq && !row.Recent {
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
		lane.Dead = alLane.Mode == "dead" || (lane.OK == 0 && lane.OK+lane.Fail >= deadMin) || (ok24 == 0 && total24 >= deadMin)
		lane.OnlyZero = alLane.Mode == "fallback"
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
		if sumWin > 0 {
			ga.Target = round1(t.t * 100 / float64(sumWin))
			ga.Actual = round1(float64(t.recentN) * 100 / float64(sumWin))
			ga.Dev = round1(ga.Actual - ga.Target)
		} else {
			ga.NoRecent = true
		}
		for _, k := range []string{StatePaused, StateReduced, StateFailing} {
			if t.states[k] > 0 {
				ga.States = append(ga.States, k)
				break
			}
		}
		if byGroup[groupAcc{groupID, id}].mostlyZero() {
			ga.States = append(ga.States, StateZero)
		}
		if t.states[StateFresh] > 0 {
			ga.States = append(ga.States, StateFresh)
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

	// 账号 TopReason（窄窗口已带回；24h 有 DB 时仅查该分组索引）
	topReasons := map[int64]string{}
	if narrow != nil {
		for k, reason := range narrow.AccountReasons {
			if k.group == groupID {
				topReasons[k.account] = reason
			}
		}
	} else if s.DB != nil {
		var err error
		topReasons, err = s.groupAccountTopReasonsCached(ctx, st, groupID, now)
		if err != nil {
			return nil, err
		}
	}

	// 跨分组各账号在活跃分组里的窗口聚合（用于 cross_group 与 shared_bad_accounts）
	otherAccAgg := map[groupAcc]Agg{}
	if narrow != nil {
		for k, a := range narrow.ByKey {
			if k.Account > 0 {
				ga := groupAcc{group: k.Group, account: k.Account}
				otherAccAgg[ga] = otherAccAgg[ga].Add(a)
			}
		}
	} else if st.tr != nil {
		st.tr.Each(TFilter{From: from}, func(r *TRow) {
			if r.Account > 0 {
				ga := groupAcc{group: r.Group, account: r.Account}
				otherAccAgg[ga] = otherAccAgg[ga].Add(r.Agg)
			}
		})
	}

	// 构建账号归因明细 & 共享坏账号预警
	seenAcc := map[int64]bool{}
	accIDs := make([]int64, 0, len(g.Accounts))
	for _, id := range g.Accounts {
		if !seenAcc[id] {
			seenAcc[id] = true
			accIDs = append(accIDs, id)
		}
	}
	for id := range byAccAgg {
		if id > 0 && !seenAcc[id] && st.cat.Accounts[id] != nil {
			seenAcc[id] = true
			accIDs = append(accIDs, id)
		}
	}

	var sharedBad []SharedBadAccount
	for _, id := range accIDs {
		a := st.cat.Accounts[id]
		if a == nil {
			continue
		}
		aa := byAccAgg[id]
		attempts := aa.AttemptFails()
		var topModel string
		var topModelN int64
		for m, n := range byAccModelN[id] {
			if n > topModelN || (n == topModelN && m < topModel) {
				topModel, topModelN = m, n
			}
		}
		okServ, blockReason := s.groupAccountStatus(st, al, groupID, a, gateCfg, gateStates, hasGate)
		if okServ && blockReason == "" && byGroup[groupAcc{groupID, id}].mostlyZero() {
			blockReason = "zero_weight"
		}

		var accCacheRead, accCacheTotal int64
		for m, am := range byAccModelAgg[id] {
			if m != "" && metricsIn.CurByModel[m].CacheRead == 0 && metricsIn.BaseByModel[m].CacheRead == 0 {
				continue
			}
			accCacheRead += am.CacheRead
			accCacheTotal += am.CacheTotal
		}

		row := AccountAttributionRow{
			AccountID:       id,
			Name:            a.Name,
			Platform:        a.Platform,
			Status:          a.Status,
			Schedulable:     a.Schedulable,
			Share:           ratePct(aa.Requests, groupAgg.Requests),
			Requests:        aa.Requests,
			AttemptFails:    attempts,
			AttemptFailRate: ratePct(attempts, aa.Requests+attempts),
			TTFTMs:          weightedMedianMs(byAccTTFT[id]),
			CacheRate:       ratePctPtr(accCacheRead, accCacheTotal),
			TopModel:        topModel,
			TopReason:       topReasons[id],
			BlockReason:     blockReason,
			MaxConcurrency:  a.Concurrency,
			ProbeItemID:     probeItemIDForAccount(st, a),
		}
		if aa.TPSN > 0 && aa.GenMs > 0 && aa.OutTokens > 0 {
			v := round1(float64(aa.OutTokens) / (float64(aa.GenMs) / 1000.0))
			row.TPS = &v
		}
		if load := conc.AccountLoads[id]; load != nil {
			row.Concurrency = load.CurrentConcurrency
			row.Waiting = load.WaitingCount
		}

		// 计算跨分组状态（仅统计活跃分组）
		totalGroups := 0
		var otherNames []string
		var otherBadRefs []SharedBadGroupRef
		for _, ogid := range st.cat.GroupIDs {
			og := st.cat.Groups[ogid]
			if og == nil || !og.Active() || !slices.Contains(og.Accounts, id) {
				continue
			}
			totalGroups++
			if ogid == groupID {
				continue
			}
			oAgg := otherAccAgg[groupAcc{group: ogid, account: id}]
			badOther, badState := s.accountBadStateInGroup(st, al, ogid, a, oAgg, gateCfg, gateStates, hasGate)
			if badOther {
				otherNames = append(otherNames, og.Name)
				otherBadRefs = append(otherBadRefs, SharedBadGroupRef{
					ID:       og.ID,
					Name:     og.Name,
					Platform: og.Platform,
					FailRate: ratePct(oAgg.AttemptFails(), oAgg.Requests+oAgg.AttemptFails()),
					State:    badState,
				})
			}
		}
		if otherNames == nil {
			otherNames = []string{}
		}
		row.CrossGroup = &CrossGroupSummary{
			TotalGroups:     totalGroups,
			FailingGroups:   len(otherBadRefs),
			OtherGroupNames: otherNames,
		}

		badCur, _ := s.accountBadStateInGroup(st, al, groupID, a, aa, gateCfg, gateStates, hasGate)
		if badCur && len(otherBadRefs) >= 1 {
			sharedBad = append(sharedBad, SharedBadAccount{
				AccountID:   id,
				AccountName: a.Name,
				Reason:      firstNonEmptyStr(row.TopReason, row.BlockReason, "多分组同时异常"),
				OtherGroups: otherBadRefs,
			})
		}

		out.AccountAttributions = append(out.AccountAttributions, row)
	}

	sort.Slice(out.AccountAttributions, func(i, j int) bool {
		x, y := out.AccountAttributions[i], out.AccountAttributions[j]
		if x.AttemptFails != y.AttemptFails {
			return x.AttemptFails > y.AttemptFails
		}
		if x.Requests != y.Requests {
			return x.Requests > y.Requests
		}
		return x.AccountID < y.AccountID
	})

	sort.Slice(sharedBad, func(i, j int) bool {
		if len(sharedBad[i].OtherGroups) != len(sharedBad[j].OtherGroups) {
			return len(sharedBad[i].OtherGroups) > len(sharedBad[j].OtherGroups)
		}
		fi, fj := byAccAgg[sharedBad[i].AccountID].AttemptFails(), byAccAgg[sharedBad[j].AccountID].AttemptFails()
		if fi != fj {
			return fi > fj
		}
		return sharedBad[i].AccountID < sharedBad[j].AccountID
	})
	if len(sharedBad) > 10 {
		sharedBad = sharedBad[:10]
	}
	out.SharedBadAccounts = sharedBad
	return out, nil
}
