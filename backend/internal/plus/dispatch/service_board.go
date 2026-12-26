package dispatch

import (
	"context"
	"log"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
)

// Cols 一排数字（账号列表、模型列表、同模型账号对比共用）
type Cols struct {
	Score     *int     `json:"score"`
	Status    Status   `json:"status"`
	Hours     int      `json:"hours"`      // 健康分看的是最近几小时
	N24       int64    `json:"n24"`        // 近 24 小时请求
	Failed    int64    `json:"failed"`     // 近 24 小时失败（报错 + 限流）
	ErrPct    *float64 `json:"err_pct"`    // 近 24 小时失败率 %
	TTFT      *float64 `json:"ttft"`       // 首字耗时中位数（秒）
	TPS       *float64 `json:"tps"`        // 输出速度 tok/s
	Cache     *float64 `json:"cache"`      // 缓存命中率 %
	CacheRead int64    `json:"cache_read"` // 命中的 token
}

func (st *state) cols(f TFilter) Cols {
	cur := st.health.Current(st.tr, f)
	f.From = st.tr.NowBucket() - 23*3600
	var d Agg
	var ttftSamples []weightedSample
	modelCacheRead := map[string]int64{}
	modelCacheTotal := map[string]int64{}
	st.tr.Each(f, func(r *TRow) {
		d = d.Add(r.Agg)
		if r.P50N > 0 && r.TTFTP50 > 0 {
			ttftSamples = append(ttftSamples, weightedSample{val: r.TTFTP50, weight: r.P50N})
		}
		modelCacheRead[r.Model] += r.CacheRead
		modelCacheTotal[r.Model] += r.CacheTotal
	})
	failed := d.accountFailed()
	total := d.Requests + failed
	var effectiveCacheRead, effectiveCacheTotal int64
	for m, cr := range modelCacheRead {
		if cr > 0 {
			effectiveCacheRead += cr
			effectiveCacheTotal += modelCacheTotal[m]
		}
	}
	c := Cols{Score: cur.Score, Status: cur.Status, Hours: cur.Hours, N24: total, Failed: failed, CacheRead: effectiveCacheRead}
	if total > 0 {
		v := round1(float64(failed) * 100 / float64(total))
		c.ErrPct = &v
	}
	if medMs := weightedMedianMs(ttftSamples); medMs != nil {
		v := round1(*medMs / 1000.0)
		c.TTFT = &v
	}
	if v, ok := metricVal("tps", d); ok {
		v = round1(v)
		c.TPS = &v
	}
	if effectiveCacheTotal > 0 && effectiveCacheRead > 0 {
		v := round1(float64(effectiveCacheRead) * 100 / float64(effectiveCacheTotal))
		c.Cache = &v
	}
	return c
}

// ProbeTag 一个检测项在账号（或它的某个模型）上的状态
type ProbeTag struct {
	ItemID int64    `json:"item_id"`
	Name   string   `json:"name"`
	State  string   `json:"state"` // fail | pass | ignored | fault | few | none
	Models []string `json:"models,omitempty"`
	Short  string   `json:"short,omitempty"`
	// Identity 这个检测项判的是模型身份：未通过显示「模型异常」
	Identity bool `json:"identity,omitempty"`
	// Untested 账号上还没测过的模型（整体是通过 / 未通过等时也写出来，避免「通过」让人以为全测过了）
	Untested []string `json:"untested,omitempty"`
}

// FailModel 调用失败多的模型（只看最近，已经恢复的不算），写出依据
type FailModel struct {
	Model  string `json:"model"`
	Failed int64  `json:"failed"`
	Total  int64  `json:"total"`
	Hours  int    `json:"hours"`
}

// failWindowHours 「调用失败多」看最近几个小时
const failWindowHours = 6

// failModel 最近 6 小时请求够数、健康分到了「异常」，并且最近一个有请求的小时里还在失败，才算调用失败多
func (st *state) failModel(a *CatAccount, model string) *FailModel {
	per := map[int64]Agg{}
	st.tr.Each(TFilter{Account: a.ID, Model: model, From: st.tr.NowBucket() - (failWindowHours-1)*3600}, func(x *TRow) {
		per[x.Bucket] = per[x.Bucket].Add(x.Agg)
	})
	var sum Agg
	var last int64
	for b, x := range per {
		sum = sum.Add(x)
		if x.Requests+x.accountFailed() > 0 && b > last {
			last = b
		}
	}
	if last == 0 || per[last].accountFailed() == 0 {
		return nil
	}
	if st.health.StatusOf(st.health.ScoreAccount(sum, st.health.Rules.MinSample)) != channelstatus.StatusDown {
		return nil
	}
	return &FailModel{Model: model, Failed: sum.accountFailed(), Total: sum.Requests + sum.accountFailed(), Hours: failWindowHours}
}

// accountModels 账号近 24 小时有流量的模型 + 测过的模型（按请求数从多到少）
func (st *state) accountModels(a *CatAccount) []laneModel {
	per := map[string]int64{}
	st.tr.Each(TFilter{Account: a.ID, From: st.tr.NowBucket() - 23*3600}, func(r *TRow) { per[r.Model] += r.Requests + r.accountFailed() })
	for _, it := range st.det.Items {
		for _, m := range a.ModelsSeenIn(st.det, it.ID) {
			if _, ok := per[m]; !ok {
				per[m] = 0
			}
		}
	}
	// 新账号还没有流量：映射里声明的模型、启用计划里选的模型也要列出来（0 次），才能手动检测
	for _, m := range a.Models {
		if a.Supports(m) {
			if _, ok := per[m]; !ok {
				per[m] = 0
			}
		}
	}
	for _, p := range st.det.Plans {
		if !p.Enabled || p.Platform != a.Platform || (len(p.AccountIDs) > 0 && !containsID(p.AccountIDs, a.ID)) {
			continue
		}
		for _, m := range p.Models {
			if a.Supports(m) {
				if _, ok := per[m]; !ok {
					per[m] = 0
				}
			}
		}
	}
	out := make([]laneModel, 0, len(per))
	for m, n := range per {
		out = append(out, laneModel{m, n})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].N > out[j].N || (out[i].N == out[j].N && out[i].Model < out[j].Model)
	})
	return out
}

// modelProbe 一个模型在一个检测项上的标签
func (st *state) modelProbe(it Item, a *CatAccount, model string) ProbeTag {
	t := ProbeTag{ItemID: it.ID, Name: it.Name, State: "none", Identity: st.det.reg.Spec(it.Type).Identity}
	v := st.det.Verdict(it, a, model)
	switch {
	case v == nil:
	case v.Level == LevelBad:
		t.State, t.Short = "fail", v.Short
	case v.Level == LevelFault:
		t.State, t.Short = "fault", v.Short
	case v.Level == LevelOK && v.Ignored && v.Bad == 0:
		t.State, t.Short = "ignored", v.Short
	case v.Level == LevelOK:
		t.State = "pass"
	default:
		t.State, t.Short = "few", v.Short
		if v.Ignored {
			t.State = "ignored"
		}
	}
	return t
}

// accountProbes 每个判定类检测项在整个账号上的汇总：有模型没通过 → 未通过（写出模型）；否则有通过的 → 通过
func (st *state) accountProbes(a *CatAccount, models []laneModel) []ProbeTag {
	var out []ProbeTag
	for _, it := range st.det.Judging() {
		by := map[string][]string{}
		for _, m := range models {
			t := st.modelProbe(it, a, m.Model)
			by[t.State] = append(by[t.State], m.Model)
		}
		t := ProbeTag{ItemID: it.ID, Name: it.Name, Identity: st.det.reg.Spec(it.Type).Identity}
		for _, s := range []string{"fail", "pass", "ignored", "fault", "few", "none"} {
			if len(by[s]) > 0 {
				t.State = s
				if s != "pass" {
					t.Models = by[s]
				}
				break
			}
		}
		if t.State == "" {
			t.State = "none"
		}
		if t.State != "none" {
			t.Untested = by["none"]
		}
		out = append(out, t)
	}
	return out
}

// AccountRow 账号列表的一行（一份运营摘要）
type AccountRow struct {
	ID            int64          `json:"id"`
	Name          string         `json:"name"`
	Platform      string         `json:"platform"`
	Serving       bool           `json:"serving"`
	Schedulable   bool           `json:"schedulable"`
	AccountStatus string         `json:"account_status"`
	Groups        []int64        `json:"group_ids"`
	CreatedAt     time.Time      `json:"created_at"`
	IsNew         bool           `json:"is_new"`
	LastAt        *time.Time     `json:"last_at"`   // 最近一次请求（近 2 小时内才有精确时间）
	LastHour      *int64         `json:"last_hour"` // 否则给最近有请求的小时
	Cols          Cols           `json:"cols"`
	Bars          []Slot         `json:"bars"`
	WeekOK        int64          `json:"week_ok"`
	WeekFail      int64          `json:"week_fail"`
	FailModels    []FailModel    `json:"fail_models"` // 调用失败多（真实流量）；「模型异常」只来自身份类检测（见 Probes）
	Probes        []ProbeTag     `json:"probes"`
	Rules         []Rule         `json:"rules"`
	Marks         []time.Time    `json:"marks"` // 调整发生的时间（状态条上标出来）
	LockUntil     *time.Time     `json:"lock_until,omitempty"`
	Needs         bool           `json:"needs"`
	Incidents     []IncidentHint `json:"incidents"`
	Guard         []GuardTag     `json:"guard"` // 故障保护现在的状态（暂停分配中、恢复期久未升档、建议转入受限）
	SnoozeUntil   *time.Time     `json:"-"`     // Go-only compatibility, never a state source
	// State 调度状态（和调度总览同一个口径）；FailReason 近 24 小时最多的失败原因（认不出时是「上游报错」）
	State      string `json:"state"`
	FailReason string `json:"fail_reason,omitempty"`
	// Billing 上游余额快用完（或已用完）时才有：列表上亮「余额不足」
	Billing *BillingBrief `json:"billing,omitempty"`
	// Gate 余额 / Key 闸门：明确读到用完或 Key 失效时才有，列表上亮「已停分配」
	Gate *GateBrief `json:"gate,omitempty"`
}

// GateBrief 列表上「余额用完 · 已停分配」标签要的几个数
type GateBrief struct {
	Blocked    bool       `json:"blocked"`
	Kind       string     `json:"kind"`  // balance | key
	State      string     `json:"state"` // empty | ok
	Acked      bool       `json:"acked,omitempty"`
	Source     string     `json:"source,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
	AckUntil   *time.Time `json:"ack_until,omitempty"`
}

// BillingBrief 列表上「余额不足」标签要的几个数
type BillingBrief struct {
	Balance   *float64 `json:"balance,omitempty"`
	HoursLeft *float64 `json:"hours_left,omitempty"`
	Empty     bool     `json:"empty,omitempty"`
}

const newAccountDays = 3

func (s *Service) accountRow(ctx context.Context, st *state, a *CatAccount, g Gran, slots int, marks []time.Time) AccountRow {
	models := st.accountModels(a)
	r := AccountRow{ID: a.ID, Name: a.Name, Platform: a.Platform,
		Serving: a.Serving(), Schedulable: a.Schedulable, AccountStatus: a.Status,
		Groups: a.Groups, CreatedAt: a.CreatedAt,
		IsNew: a.IsNew(newAccountDays, st.now), Cols: st.cols(TFilter{Account: a.ID}),
		Bars: st.health.Timeline(st.tr, TFilter{Account: a.ID}, g, slots), Probes: st.accountProbes(a, models),
		FailModels: []FailModel{}, Rules: []Rule{}, Marks: marks}
	if r.Groups == nil {
		r.Groups = []int64{}
	}
	if r.Marks == nil {
		r.Marks = []time.Time{}
	}
	if t, ok := s.lastSeen(ctx)[a.ID]; ok {
		r.LastAt = &t
	}
	var weekAgg Agg
	var lastB int64
	st.tr.Each(TFilter{Account: a.ID, From: st.tr.NowBucket() - 7*24*3600}, func(x *TRow) {
		weekAgg = weekAgg.Add(x.Agg)
		if (x.Requests+x.accountFailed()) > 0 && x.Bucket > lastB {
			lastB = x.Bucket
		}
	})
	r.WeekOK = weekAgg.Requests
	r.WeekFail = weekAgg.accountFailed()
	if lastB > 0 {
		r.LastHour = &lastB
	}
	for _, m := range models {
		if m.N <= 0 {
			continue
		}
		if f := st.failModel(a, m.Model); f != nil {
			r.FailModels = append(r.FailModels, *f)
		}
	}
	for _, x := range st.rules {
		if x.AccountID == a.ID && !x.Auto() { // 标签和按钮只看人工设置：迁移写的初始值和切换前一样
			r.Rules = append(r.Rules, x)
		}
	}
	attend(&r, st.guardOf(a.ID))
	if u, locked := st.locks[a.ID]; locked {
		r.LockUntil = &u
	}
	return r
}

// PlatformSum 平台 Tab 和上方一排大数字
type PlatformSum struct {
	Platform string `json:"platform"`
	Accounts int    `json:"accounts"`
	Worst    Status `json:"worst"`
	Bad      int    `json:"bad"` // 整体状态是「异常」的账号数（Tab 颜色取最差的那个，旁边写出有几个）
	Cols     Cols   `json:"cols"`
}

// Board 上游账号列表
type Board struct {
	Now       time.Time     `json:"now"`
	Apply     bool          `json:"apply"` // 权重设置是否生效
	Platforms []PlatformSum `json:"platforms"`
	Groups    []*CatGroup   `json:"groups"`
	Accounts  []AccountRow  `json:"accounts"`
}

func (s *Service) marksByAccount(ctx context.Context, since time.Time) map[int64][]time.Time {
	out := map[int64][]time.Time{}
	recs, err := s.Rules.ListRecords(ctx, 0, 300)
	if err != nil {
		return out
	}
	for _, r := range recs {
		if r.CreatedAt.After(since) {
			out[r.AccountID] = append(out[r.AccountID], r.CreatedAt)
		}
	}
	return out
}

func slotsFor(g Gran, hourly int) int {
	if g == GranDay {
		return 30
	}
	return hourly
}

// allAccounts 所有未删除账号（按 id 升序）
func (st *state) allAccounts() []*CatAccount {
	out := make([]*CatAccount, 0, len(st.cat.Accounts))
	for _, a := range st.cat.Accounts {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Board 上游账号列表：含未启用调度/已停用账号（由前端默认折叠显示）
func (s *Service) Board(ctx context.Context, g Gran) (*Board, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	n := slotsFor(g, 24)
	marks := s.marksByAccount(ctx, st.now.Add(-time.Duration(n)*time.Hour*map[Gran]time.Duration{GranHour: 1, GranDay: 24}[g]))
	// 切片都初始化：没有账号 / 分组时也要是 []，前端按数组取值，null 会直接白屏
	b := &Board{Now: st.now, Apply: st.cfg.Apply, Platforms: []PlatformSum{}, Accounts: []AccountRow{}, Groups: []*CatGroup{}}
	plat := map[string]*PlatformSum{}
	platAcc := map[string]map[int64]bool{}
	used := map[int64]bool{}
	for _, a := range st.allAccounts() {
		row := s.accountRow(ctx, st, a, g, n, marks[a.ID])
		b.Accounts = append(b.Accounts, row)
		p := plat[a.Platform]
		if p == nil {
			p = &PlatformSum{Platform: a.Platform, Worst: channelstatus.StatusUnknown}
			plat[a.Platform] = p
			platAcc[a.Platform] = map[int64]bool{}
		}
		if a.Serving() {
			p.Accounts++
			platAcc[a.Platform][a.ID] = true
			if row.Cols.Status == channelstatus.StatusDown {
				p.Bad++
			}
			if statusRank(row.Cols.Status) > statusRank(p.Worst) {
				p.Worst = row.Cols.Status
			}
		}
		for _, gid := range a.Groups {
			used[gid] = true
		}
	}
	s.attachStates(ctx, st, b.Accounts)
	s.attachBilling(ctx, b.Accounts)
	s.attachGate(b.Accounts)
	items, err := s.activeIncidents(ctx, 0)
	if err != nil {
		return nil, err
	}
	attachIncidents(b.Accounts, items)
	for k, p := range plat {
		p.Cols = st.cols(TFilter{Accounts: platAcc[k]})
		b.Platforms = append(b.Platforms, *p)
	}
	sort.Slice(b.Platforms, func(i, j int) bool {
		if b.Platforms[i].Cols.N24 != b.Platforms[j].Cols.N24 {
			return b.Platforms[i].Cols.N24 > b.Platforms[j].Cols.N24
		}
		return b.Platforms[i].Platform < b.Platforms[j].Platform
	})
	for _, gid := range st.cat.GroupIDs {
		if used[gid] {
			b.Groups = append(b.Groups, st.cat.Groups[gid])
		}
	}
	return b, nil
}

// ---------- 账号详情 ----------

// ModelRow 账号的一个模型
type ModelRow struct {
	Model  string     `json:"model"`
	Cols   Cols       `json:"cols"`
	Bars   []Slot     `json:"bars"`
	Probes []ProbeTag `json:"probes"`
	Rules  []Rule     `json:"rules"`
	Fail   *FailModel `json:"fail,omitempty"` // 调用失败多
}

// GroupRow 账号在它所在的一个分组里。都是这个账号自己的数据（不是整个分组的）：分组整体好不好看分组页
type GroupRow struct {
	GroupID  int64   `json:"group_id"`
	Name     string  `json:"name"`
	Bars     []Slot  `json:"bars"`       // 它在这个分组近 24 小时（按小时）
	Score    *int    `json:"score"`      // 它在这个分组的健康分
	Status   Status  `json:"status"`     //
	OK       int64   `json:"ok"`         // 它在这个分组近 24 小时成功
	Fail     int64   `json:"fail"`       // 失败
	Target   float64 `json:"target"`     // 目标份额：各线路按请求量折算，和分组页账号表同一个口径
	Actual   float64 `json:"actual"`     // 实际份额：最近（上一个整点起）
	Actual24 float64 `json:"actual_24h"` // 近 24 小时
	Recent   bool    `json:"recent,omitempty"`
	// Strategy 这个分组生效的自动权重策略；空 = 自动分配关着
	Strategy string `json:"strategy,omitempty"`
	// StrategyInherited true = 继承全局默认（没单独设）
	StrategyInherited bool `json:"strategy_inherited,omitempty"`
	// States 和分组页账号表同一套：最重的一个故障状态 + 零权重 / 新接入；没有流量时为空
	States []string `json:"states"`
	// Lanes 它在这个分组每条线路上：权重来源、状态、目标 / 实际、为什么（零权重又没流量的也列）
	Lanes []AccountLane `json:"lanes"`
}

// AccountLane 账号在一个分组里的一条线路（分组页线路明细里它那一行，带上模型）
type AccountLane struct {
	Model string `json:"model"`
	GroupLaneRow
}

// AccountDetail 账号详情
type AccountDetail struct {
	IncidentActivity []IncidentActivity `json:"incident_activity"`
	Incidents        []Incident         `json:"incidents"`
	Account          AccountRow         `json:"account"`
	Models           []ModelRow         `json:"models"`
	Quiet            int                `json:"quiet"` // 另有几个模型请求很少（不列出）
	Groups           []GroupRow         `json:"groups"`
	Records          []RecordView       `json:"records"`
	Names            NameMap            `json:"names"`
	Platform         string             `json:"platform"`
	// Billing 上游余额和实际倍率（不是 API Key 账号、或还没读过时只有 account_id）
	Billing *BillingSummary `json:"billing,omitempty"`
	// Gate 余额 / Key 闸门（账号页余额卡上的那一行）
	Gate *GateView `json:"gate,omitempty"`
}

// NameMap 页面上出现的账号 / 分组名字
type NameMap struct {
	Accounts map[int64]string `json:"accounts"`
	Groups   map[int64]string `json:"groups"`
}

func (st *state) names() NameMap {
	n := NameMap{Accounts: map[int64]string{}, Groups: map[int64]string{}}
	for id, name := range st.cat.ArchivedAccounts {
		n.Accounts[id] = name
	}
	for id, a := range st.cat.Accounts {
		n.Accounts[id] = a.Name
	}
	for id, name := range st.cat.ArchivedGroups {
		n.Groups[id] = name
	}
	for id, g := range st.cat.Groups {
		n.Groups[id] = g.Name
	}
	return n
}

func (s *Service) Account(ctx context.Context, id int64, g Gran) (*AccountDetail, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	a := st.cat.Accounts[id]
	if a == nil {
		return nil, ErrNotFound
	}
	n := slotsFor(g, 48)
	recs, err := s.records(ctx, st, id, "auto")
	if err != nil {
		return nil, err
	}
	var marks []time.Time
	for _, r := range recs {
		marks = append(marks, r.CreatedAt)
	}
	d := &AccountDetail{Account: s.accountRow(ctx, st, a, g, n, marks), Models: []ModelRow{}, Groups: []GroupRow{}, Records: recs,
		Names: st.names(), Platform: a.Platform}
	one := []AccountRow{d.Account}
	s.attachStates(ctx, st, one)
	s.attachBilling(ctx, one)
	s.attachGate(one)
	items, err := s.activeIncidents(ctx, id)
	if err != nil {
		return nil, err
	}
	attachIncidents(one, items)
	d.Incidents = items
	d.IncidentActivity = []IncidentActivity{}
	if s.DB != nil {
		d.IncidentActivity, err = NewRepository(s.DB).incidentActivity(ctx, id)
		if err != nil {
			return nil, err
		}
	}
	d.Account = one[0]
	d.Gate = s.gateViewAt(id, st.cfg.Gate)
	if s.Billing != nil && a.Type == "apikey" { // 只读 API Key 账号的上游
		if bs, err := s.Billing.Summary(ctx, id); err != nil {
			log.Printf("[plus.dispatch] billing summary account=%d: %v", id, err)
		} else {
			d.Billing = &bs
		}
	}
	for i, m := range st.accountModels(a) {
		if i >= 12 || (m.N < 10 && !st.testedAny(a, m.Model)) {
			d.Quiet++
			continue
		}
		row := ModelRow{Model: m.Model, Cols: st.cols(TFilter{Account: id, Model: m.Model}),
			Bars: st.health.Timeline(st.tr, TFilter{Account: id, Model: m.Model}, g, n), Probes: []ProbeTag{}, Rules: []Rule{}, Fail: st.failModel(a, m.Model)}
		for _, it := range st.det.Items {
			if it.Enabled && s.Registry.Spec(it.Type).Judges {
				row.Probes = append(row.Probes, st.modelProbe(it, a, m.Model))
			}
		}
		for _, x := range st.rules {
			if x.AccountID == id && x.Model == m.Model && !x.Auto() {
				row.Rules = append(row.Rules, x)
			}
		}
		d.Models = append(d.Models, row)
	}
	d.Groups = s.accountGroups(st, a)
	return d, nil
}

// accountGroups 账号所在的各个分组：它自己在这个分组的成败、份额、状态和每条线路
func (s *Service) accountGroups(st *state, a *CatAccount) []GroupRow {
	id := a.ID
	out := []GroupRow{}
	from := st.tr.NowBucket() - 23*3600
	for _, gid := range a.Groups {
		if st.cat.Groups[gid] == nil {
			continue
		}
		f := TFilter{Account: id, Group: gid}
		cur := st.health.Current(st.tr, f)
		day := st.tr.Sum(TFilter{Account: id, Group: gid, From: from})
		row := GroupRow{GroupID: gid, Name: st.groupName(gid), Bars: st.health.Timeline(st.tr, f, GranHour, 24),
			Score: cur.Score, Status: cur.Status, OK: day.Requests, Fail: day.accountFailed(), States: []string{}, Lanes: []AccountLane{}}
		if st.cfg.Auto.Enabled {
			row.Strategy = st.cfg.Auto.StrategyFor(gid)
			row.StrategyInherited = st.cfg.Auto.Strategies[gid] == ""
		}
		// 目标 / 实际 / 状态 / 每条线路：和分组页同一份计算，两边对得上
		if gd, err := s.groupDetailOf(st, gid); err == nil {
			for _, ga := range gd.Accounts {
				if ga.AccountID == id {
					row.Target, row.Actual, row.Actual24, row.Recent, row.States = ga.Target, ga.Actual, ga.Actual24, ga.Recent, ga.States
				}
			}
			for _, ln := range gd.Lanes {
				for _, r := range append(append([]GroupLaneRow{}, ln.Rows...), ln.IdleRows...) {
					if r.AccountID == id {
						row.Lanes = append(row.Lanes, AccountLane{Model: ln.Model, GroupLaneRow: r})
					}
				}
			}
		}
		out = append(out, row)
	}
	// 它自己在哪个分组接得多，排前面
	sort.SliceStable(out, func(i, j int) bool { return out[i].OK+out[i].Fail > out[j].OK+out[j].Fail })
	return out
}

func (st *state) testedAny(a *CatAccount, model string) bool {
	for _, it := range st.det.Items {
		if len(st.det.Runs(it.ID, a, model)) > 0 {
			return true
		}
	}
	return false
}

// ---------- 账号的一个模型：指标和同类比、检测、趋势、跑这个模型的账号 ----------

// MetricRow 一项指标
type MetricRow struct {
	Key   string   `json:"key"`
	Name  string   `json:"name"`
	Unit  string   `json:"unit"`
	Value *float64 `json:"value"`
	Peer  *float64 `json:"peer"`  // 同平台跑同一个模型的其他账号，现在的中位数
	Worse bool     `json:"worse"` // 明显比同类差
}

// RunDot 一次检测（小方块）
type RunDot struct {
	ID      int64     `json:"id"`
	Outcome string    `json:"outcome"`
	Summary string    `json:"summary"`
	At      time.Time `json:"at"`
}

// ModelProbe 模型详情里的一个检测项
type ModelProbe struct {
	ProbeTag
	Long string   `json:"long"`
	Dots []RunDot `json:"dots"`
}

// Series 趋势（每小时一个点）
type Series struct {
	Labels []int64               `json:"labels"`
	Mine   map[string][]*float64 `json:"mine"`
	Peers  map[string][]*float64 `json:"peers"`
}

// PeerRow 跑同一个模型的账号
type PeerRow struct {
	AccountID int64      `json:"account_id"`
	Name      string     `json:"name"`
	Me        bool       `json:"me"`
	Cols      Cols       `json:"cols"`
	Bars      []Slot     `json:"bars"`
	Probes    []ProbeTag `json:"probes"`
}

// ModelDetail 账号的一个模型
type ModelDetail struct {
	Hours   int          `json:"hours"`
	Metrics []MetricRow  `json:"metrics"`
	Probes  []ModelProbe `json:"probes"`
	Trend   Series       `json:"trend"`
	Peers   []PeerRow    `json:"peers"`
}

func dots(rs []Run, n int) []RunDot {
	if len(rs) > n {
		rs = rs[:n]
	}
	out := make([]RunDot, 0, len(rs))
	for i := len(rs) - 1; i >= 0; i-- { // 旧 → 新
		r := rs[i]
		msg := r.Summary
		if r.Outcome == OutcomeError && r.Error != "" {
			msg = r.Error
		}
		out = append(out, RunDot{ID: r.ID, Outcome: r.Outcome, Summary: truncateRunes(msg, 160), At: r.QueuedAt})
	}
	return out
}

func median(vs []float64) (float64, bool) {
	if len(vs) == 0 {
		return 0, false
	}
	s := append([]float64(nil), vs...)
	sort.Float64s(s)
	m := len(s) / 2
	if len(s)%2 == 1 {
		return s[m], true
	}
	return (s[m-1] + s[m]) / 2, true
}

func worseThanPeer(m Metric, v, ref float64) bool {
	if m.Unit == "%" {
		if m.Better == "low" {
			return v-ref >= 5
		}
		return ref-v >= 30
	}
	if m.Better == "low" {
		return v >= ref*2 && v >= 3
	}
	return v <= ref*0.5
}

func (s *Service) ModelDetail(ctx context.Context, id int64, model string) (*ModelDetail, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	a := st.cat.Accounts[id]
	if a == nil {
		return nil, ErrNotFound
	}
	cur := st.health.Current(st.tr, TFilter{Account: id, Model: model})
	out := &ModelDetail{Hours: cur.Hours, Metrics: []MetricRow{}, Probes: []ModelProbe{}, Peers: []PeerRow{}}
	// 同类：同平台、跑这个模型的其他账号（调度开着的）
	var peers []*CatAccount
	for _, o := range st.serving(a.Platform) {
		if o.ID != id && (o.Supports(model) || st.tr.Sum(TFilter{Account: o.ID, Model: model, From: st.tr.NowBucket() - 23*3600}).Total() > 0) {
			peers = append(peers, o)
		}
	}
	for _, m := range metrics {
		row := MetricRow{Key: m.Key, Name: m.Name, Unit: m.Unit}
		if v, ok := m.Value(cur.Agg); ok {
			v = round1(v)
			row.Value = &v
		}
		var vs []float64
		for _, o := range peers {
			c := st.health.Current(st.tr, TFilter{Account: o.ID, Model: model})
			if c.Agg.Total() < st.health.Rules.MinSample {
				continue
			}
			if v, ok := m.Value(c.Agg); ok {
				vs = append(vs, v)
			}
		}
		if med, ok := median(vs); ok {
			med = round1(med)
			row.Peer = &med
			row.Worse = row.Value != nil && worseThanPeer(m, *row.Value, med)
		}
		out.Metrics = append(out.Metrics, row)
	}
	for _, it := range st.det.Items {
		if !it.Enabled {
			continue
		}
		mp := ModelProbe{ProbeTag: st.modelProbe(it, a, model), Dots: dots(st.det.Runs(it.ID, a, model), 12)}
		if v := st.det.Verdict(it, a, model); v != nil {
			mp.Long = v.Long
		}
		if !s.Registry.Spec(it.Type).Judges {
			mp.State = "info"
		}
		out.Probes = append(out.Probes, mp)
	}
	// 趋势：这个账号一条线，同模型其他账号的中位数一条线
	starts := slotStarts(st.now, GranHour, 48)
	out.Trend = Series{Labels: starts, Mine: map[string][]*float64{}, Peers: map[string][]*float64{}}
	keys := []string{"score", "err", "r429", "ttft", "tps"}
	series := func(acc int64) map[string][]*float64 {
		sums := make([]Agg, len(starts))
		st.tr.Each(TFilter{Account: acc, Model: model, From: starts[0]}, func(r *TRow) {
			if i := slotIndex(starts, r.Bucket); i >= 0 {
				sums[i] = sums[i].Add(r.Agg)
			}
		})
		res := map[string][]*float64{}
		for _, k := range keys {
			vals := make([]*float64, len(starts))
			for i, x := range sums {
				if k == "score" {
					if sc := st.health.Score(x, st.health.Rules.HistoryMinSample); sc != nil {
						f := float64(*sc)
						vals[i] = &f
					}
				} else if x.Total() >= 5 {
					if v, ok := metricVal(k, x); ok {
						v = round1(v)
						vals[i] = &v
					}
				}
			}
			res[k] = vals
		}
		return res
	}
	out.Trend.Mine = series(id)
	peerSeries := make([]map[string][]*float64, 0, len(peers))
	for _, o := range peers {
		peerSeries = append(peerSeries, series(o.ID))
	}
	for _, k := range keys {
		vals := make([]*float64, len(starts))
		for i := range starts {
			var vs []float64
			for _, ps := range peerSeries {
				if v := ps[k][i]; v != nil {
					vs = append(vs, *v)
				}
			}
			if med, ok := median(vs); ok {
				med = round1(med)
				vals[i] = &med
			}
		}
		out.Trend.Peers[k] = vals
	}
	// 跑这个模型的账号：自己排第一，其余按近 24 小时请求数
	for _, o := range append([]*CatAccount{a}, peers...) {
		pr := PeerRow{AccountID: o.ID, Name: o.Name, Me: o.ID == id, Cols: st.cols(TFilter{Account: o.ID, Model: model}),
			Bars: st.health.Timeline(st.tr, TFilter{Account: o.ID, Model: model}, GranHour, 48), Probes: []ProbeTag{}}
		if pr.Cols.N24 == 0 && !pr.Me && !st.testedAny(o, model) {
			continue
		}
		for _, it := range st.det.Judging() {
			pr.Probes = append(pr.Probes, st.modelProbe(it, o, model))
		}
		out.Peers = append(out.Peers, pr)
	}
	sort.SliceStable(out.Peers, func(i, j int) bool {
		if out.Peers[i].Me != out.Peers[j].Me {
			return out.Peers[i].Me
		}
		return out.Peers[i].Cols.N24 > out.Peers[j].Cols.N24
	})
	return out, nil
}
