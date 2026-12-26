package dispatch

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// FailureStore 账号近 24 小时最多的失败原因（调度总览的「待处理事项」用）
type FailureStore interface {
	TopFailures(ctx context.Context, since time.Time) (map[int64]TopFailure, error)
}

var _ FailureStore = (*Repository)(nil)

// 调度状态：一个账号（或线路上的一个账号）只算一个，同时满足几个时取最重的
const (
	StatePaused  = "paused"  // 暂停分配：故障保护暂停了它
	StateReduced = "reduced" // 故障降权：故障保护压低了它的份额上限
	StateFailing = "failing" // 调用失败多：近 24 小时几乎没有成功
	StateZero    = "zero"    // 零权重：多数线路的基准权重为 0
	StateFresh   = "fresh"   // 新接入
	StateNormal  = "normal"  // 常规调度
)

var stateRank = map[string]int{StatePaused: 6, StateReduced: 5, StateFailing: 4, StateZero: 2, StateFresh: 1, StateNormal: 0}

const (
	failingMin   = 20 // 近 24 小时失败至少这么多次
	failingRatio = 10 // 并且成功不到失败的 1/10
)

// isFailing 调用失败多：近 24 小时几乎没有成功。总览、分组页共用这一个口径
func isFailing(ok, fail int64) bool { return fail >= failingMin && ok*failingRatio < fail }

// ruleCount 一个账号（或它在一个分组里）的基准规则：一共几条、几条权重为 0
type ruleCount struct{ total, zero int }

// mostlyZero 多数规则的权重为 0 才算「零权重」；个别线路为 0 只在那条线路里标
func (c ruleCount) mostlyZero() bool { return c.total > 0 && c.zero*2 >= c.total }

type groupAcc struct{ group, account int64 }

func ruleCounts(rules []Rule) (map[int64]ruleCount, map[groupAcc]ruleCount) {
	byAcc, byGroup := map[int64]ruleCount{}, map[groupAcc]ruleCount{}
	// 人在分组上设了「全部模型」：同一分组里它的初始基线都被盖住（见 effectiveRule），不再算数
	wholeManual := map[groupAcc]bool{}
	for _, r := range rules {
		if r.Model == "" && !r.Auto() {
			wholeManual[groupAcc{r.GroupID, r.AccountID}] = true
		}
	}
	for _, r := range rules {
		k := groupAcc{r.GroupID, r.AccountID}
		if r.Auto() && wholeManual[k] {
			continue
		}
		a, g := byAcc[r.AccountID], byGroup[k]
		a.total++
		g.total++
		if r.Weight <= 0 {
			a.zero++
			g.zero++
		}
		byAcc[r.AccountID], byGroup[k] = a, g
	}
	return byAcc, byGroup
}

// guardState 分配结果里这一行是不是被故障保护动过：暂停分配 / 故障降权（和调度记录「故障处置」里的「故障降权」同一个口径）
func guardState(r AllocRow) string {
	switch {
	case r.Weight > 0 && r.Gate == "block":
		return StatePaused
	case r.Gate == "open" && r.Cap < 1 && r.Pct < r.BasePct && !isNewcomerRamp(r): // 新接入放量不是故障降权
		return StateReduced
	}
	return ""
}

// accountStates 每个在岗账号现在的调度状态。暂停分配、故障降权来自分配结果，和线上执行用的是同一份
func accountStates(st *state, al *AllocationView, rc map[int64]ruleCount) map[int64]string {
	from := st.tr.NowBucket() - 23*3600
	out := map[int64]string{}
	set := func(id int64, v string) {
		if cur, has := out[id]; !has || stateRank[v] > stateRank[cur] {
			out[id] = v
		}
	}
	for _, lane := range al.Lanes {
		for _, r := range lane.Rows {
			if v := guardState(r); v != "" {
				set(r.AccountID, v)
			}
		}
	}
	for _, a := range st.serving("") {
		d := st.tr.Sum(TFilter{Account: a.ID, From: from})
		switch {
		case isFailing(d.Requests, d.accountFailed()):
			set(a.ID, StateFailing)
		case rc[a.ID].mostlyZero():
			set(a.ID, StateZero)
		case a.IsNew(newAccountDays, st.now):
			set(a.ID, StateFresh)
		default:
			set(a.ID, StateNormal)
		}
	}
	return out
}

// GuardedAcc 一个被故障保护暂停或压低的账号，以及是哪些模型。故障保护按「账号 × 模型」记，不分分组：
// 同一个账号会出现在它所在、又有这个模型的每个分组里，总览另外按账号去重列一份
type GuardedAcc struct {
	AccountID int64    `json:"account_id"`
	Platform  string   `json:"platform,omitempty"`
	Models    []string `json:"models"`
	Paused    bool     `json:"paused,omitempty"` // 有模型在暂停分配（否则是份额被压低）
	Groups    int      `json:"groups,omitempty"` // 去重列表里：涉及几个分组
}

// guardedByGroup 每个分组里被故障保护暂停或压低的账号，带上是哪些模型
func guardedByGroup(al *AllocationView) map[int64]map[int64]*GuardedAcc {
	out := map[int64]map[int64]*GuardedAcc{}
	for _, lane := range al.Lanes {
		for _, r := range lane.Rows {
			g := guardState(r)
			if g == "" {
				continue
			}
			m := out[lane.GroupID]
			if m == nil {
				m = map[int64]*GuardedAcc{}
				out[lane.GroupID] = m
			}
			x := m[r.AccountID]
			if x == nil {
				x = &GuardedAcc{AccountID: r.AccountID, Models: []string{}}
				m[r.AccountID] = x
			}
			if !slices.Contains(x.Models, lane.Model) {
				x.Models = append(x.Models, lane.Model)
			}
			x.Paused = x.Paused || g == StatePaused
		}
	}
	return out
}

// guardedList 按账号排好（暂停分配的在前，其次模型多的）
func guardedList(m map[int64]*GuardedAcc) []GuardedAcc {
	out := make([]GuardedAcc, 0, len(m))
	for _, x := range m {
		y := *x
		y.Models = slices.Clone(x.Models)
		slices.Sort(y.Models)
		out = append(out, y)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Paused != out[j].Paused {
			return out[i].Paused
		}
		if out[i].Groups != out[j].Groups {
			return out[i].Groups > out[j].Groups
		}
		if len(out[i].Models) != len(out[j].Models) {
			return len(out[i].Models) > len(out[j].Models)
		}
		return out[i].AccountID < out[j].AccountID
	})
	return out
}

const (
	diagMinSamples         = 20
	cacheBaselineMinTokens = 50000
	cacheDropThresholdPP   = 15.0
	cacheMixMinBaseTokens  = 10000
	cacheSpreadThresholdPP = 25.0
	ttftMultiplier         = 2.0
	ttftAddMs              = 3000.0
	tpsDropRatio           = 0.35
)

// OverviewPlatform 一个平台：近窗口成败、各调度状态账号数、以及分组告警统计
type OverviewPlatform struct {
	Platform    string         `json:"platform"`
	Accounts    int            `json:"accounts"`
	OK          int64          `json:"ok"`
	Fail        int64          `json:"fail"`
	States      map[string]int `json:"states"`
	GroupsCount int            `json:"groups_count"`
	BadGroups   int            `json:"bad_groups"`
	WarnGroups  int            `json:"warn_groups"`
}

// OverviewModelStat 分组当前窗口按流量排名的模型摘要（用于 hover 浮层）
type OverviewModelStat struct {
	Model     string   `json:"model"`
	Requests  int64    `json:"requests"`
	Share     float64  `json:"share"`
	TTFTMs    *float64 `json:"ttft_ms"`
	TPS       *float64 `json:"tps"`
	CacheRate *float64 `json:"cache_rate"`
}

// OverviewGroup 一个分组（含 0 流量异常分组与 composite 复合分组）
type OverviewGroup struct {
	ID              int64               `json:"id"`
	Name            string              `json:"name"`
	Platform        string              `json:"platform"`
	Strategy        string              `json:"strategy,omitempty"`
	Serving         int                 `json:"serving"`          // 真正在岗账号数（排除未启用、Gate Block/Fallback 耗尽、Hard Block、StatePaused、零权重）
	Accounts        int                 `json:"accounts"`         // 绑定且处于服务状态（a.Serving()）的账号数 = Serving + BlockedAccounts + ZeroAccounts
	ZeroAccounts    int                 `json:"zero_accounts"`    // 多数线路权重为 0 的在岗账号数（不含受阻账号）
	BlockedAccounts int                 `json:"blocked_accounts"` // 被 Gate Block/Fallback 耗尽 / Hard Block / StatePaused 拦截的账号数
	DeadLanes       int                 `json:"dead_lanes"`
	DeadModels      []string            `json:"dead_models,omitempty"`
	FallbackLanes   int                 `json:"fallback_lanes"`
	Guarded         int                 `json:"guarded"` // 被故障保护暂停或压低的账号数
	GuardedAccounts []GuardedAcc        `json:"guarded_accounts"`
	Concurrency     int                 `json:"concurrency"`
	Users           int                 `json:"users"`
	Keys            int                 `json:"keys"`
	OK              int64               `json:"ok"`
	Fail            int64               `json:"fail"`
	Requests        int64               `json:"requests"`
	Errors          int64               `json:"errors"`
	Limited         int64               `json:"limited"`
	NoAccount503    int64               `json:"no_account_503"`
	ClientTotal     int64               `json:"client_total"`
	ClientFail      int64               `json:"client_fail"`
	ClientFailRate  float64             `json:"client_fail_rate"`
	TTFTMs          *float64            `json:"ttft_ms"`
	TTFTSamples     int64               `json:"ttft_samples"`
	TTFTAlert       bool                `json:"ttft_alert"`
	TTFTAlertModel  string              `json:"ttft_alert_model,omitempty"`
	TTFTAlertText   string              `json:"ttft_alert_text,omitempty"`
	TPS             *float64            `json:"tps"`
	TPSSamples      int64               `json:"tps_samples"`
	TPSAlert        bool                `json:"tps_alert"`
	TPSAlertModel   string              `json:"tps_alert_model,omitempty"`
	TPSAlertText    string              `json:"tps_alert_text,omitempty"`
	CacheRate       *float64            `json:"cache_rate"`
	CacheRead       int64               `json:"cache_read"`
	CacheTotal      int64               `json:"cache_total"`
	CacheDelta      *float64            `json:"cache_delta"`
	CacheAlert      bool                `json:"cache_alert"`
	CacheAlertModel string              `json:"cache_alert_model,omitempty"`
	CacheAlertText  string              `json:"cache_alert_text,omitempty"`
	CacheSpreadText string              `json:"cache_spread_text,omitempty"`
	TopModels       []OverviewModelStat `json:"top_models"`
	Level           string              `json:"level"`   // bad | warn | good | idle
	Verdict         string              `json:"verdict"` // 简洁短标签
	Summary         string              `json:"summary"`
	Reasons         []string            `json:"reasons"`

	authFail    int64
	upstream5xx int64
	timeoutFail int64
}

// Overview 调度总览：平台 → 分组，加上待处理事项
type Overview struct {
	Apply     bool               `json:"apply"`
	AsOf      time.Time          `json:"as_of"`
	WindowSec int                `json:"window_sec"`
	Platforms []OverviewPlatform `json:"platforms"`
	Groups    []OverviewGroup    `json:"groups"`
	// Guarded 故障保护中的账号，按账号去重（各分组里的「故障保护中」是同一批账号重复出现）
	Guarded           []GuardedAcc `json:"guarded"`
	Incidents         []Incident   `json:"incidents"`
	Todo              []TodoItem   `json:"-"`
	Snoozed           int          `json:"-"`
	ServingAccountIDs []int64      `json:"serving_account_ids"`
	Names             NameMap      `json:"names"`
}

func normalizeWindowSec(windowSec int) int {
	switch windowSec {
	case 300, 3600, 86400:
		return windowSec
	default:
		return 900
	}
}

func effectiveNow(st *state) time.Time {
	now := time.Now().UTC()
	if st != nil && !st.now.IsZero() {
		if now.Sub(st.now) > 5*time.Minute || st.now.After(now.Add(time.Minute)) {
			return st.now.UTC()
		}
	}
	return now
}

func (s *Service) groupAccountStatus(st *state, al *AllocationView, groupID int64, a *CatAccount, gateCfg GateConfig, gateStates map[int64]GateState, hasGate bool) (bool, string) {
	if a == nil || !a.Serving() {
		return false, "not_serving"
	}
	if hasGate {
		if gs, ok := gateStates[a.ID]; ok && gs.Blocked(st.now, gateCfg) {
			reason := "gate_balance"
			if gs.Kind == GateKindKey {
				reason = "gate_key"
			}
			if gateCfg.Mode == GateModeBlock {
				return false, reason
			}
			return false, reason + "_fallback"
		}
	}
	if r := effectiveRule(st.rules, a.ID, groupID, ""); r != nil && r.Weight <= 0 && r.Hard {
		return false, "hard_block"
	}
	var laneCount, hardBlockedLanes, pausedLanes int
	if al != nil {
		for _, lane := range al.Lanes {
			if lane.GroupID != groupID {
				continue
			}
			for _, r := range lane.Rows {
				if r.AccountID != a.ID {
					continue
				}
				laneCount++
				if r.Weight <= 0 && r.Gate == "block" {
					hardBlockedLanes++
				}
				if guardState(r) == StatePaused {
					pausedLanes++
				}
			}
		}
	}
	if laneCount > 0 && hardBlockedLanes == laneCount {
		return false, "hard_block"
	}
	if pausedLanes > 0 {
		return false, "guard_paused"
	}
	for _, tag := range st.guardOf(a.ID) {
		if tag.Kind == "avoid" && (tag.Until == nil || tag.Until.After(st.now)) && (tag.Model == "" || a.Supports(tag.Model)) {
			return false, "guard_paused"
		}
	}
	return true, ""
}

type weightedSample struct {
	val    float64
	weight int64
}

type overviewMetricsInput struct {
	Cur             Agg
	CurByModel      map[string]Agg
	BaseByModel     map[string]Agg
	CurTTFTAll      []weightedSample
	CurTTFTByModel  map[string][]weightedSample
	BaseTTFTByModel map[string][]weightedSample
}

func round1Ptr(v float64) *float64 {
	r := round1(v)
	return &r
}

func ratePctPtr(n, d int64) *float64 {
	if d <= 0 {
		return nil
	}
	v := ratePct(n, d)
	return &v
}

func formatMsLabel(ms float64) string {
	if ms >= 1000 {
		return fmt.Sprintf("%.1fs", ms/1000.0)
	}
	return fmt.Sprintf("%.0fms", ms)
}

func limitStrings(ss []string, n int) []string {
	if len(ss) <= n {
		return ss
	}
	return ss[:n]
}

func sumSampleWeights(samples []weightedSample) int64 {
	var sum int64
	for _, s := range samples {
		if s.weight > 0 && s.val >= 0 && !math.IsNaN(s.val) {
			sum += s.weight
		}
	}
	return sum
}

func weightedMedianMs(samples []weightedSample) *float64 {
	filtered := make([]weightedSample, 0, len(samples))
	var totalWeight int64
	for _, s := range samples {
		if s.weight > 0 && s.val >= 0 && !math.IsNaN(s.val) {
			filtered = append(filtered, s)
			totalWeight += s.weight
		}
	}
	if len(filtered) == 0 || totalWeight <= 0 {
		return nil
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].val != filtered[j].val {
			return filtered[i].val < filtered[j].val
		}
		return filtered[i].weight > filtered[j].weight
	})
	half := float64(totalWeight) / 2.0
	var cum int64
	for i, s := range filtered {
		cum += s.weight
		if float64(cum) > half {
			return round1Ptr(s.val)
		}
		if float64(cum) == half {
			if i+1 < len(filtered) {
				return round1Ptr((s.val + filtered[i+1].val) / 2.0)
			}
			return round1Ptr(s.val)
		}
	}
	return nil
}

func collectGroupMetricsInput(st *state, narrow *narrowWindowData, groupID int64, win int) overviewMetricsInput {
	in := overviewMetricsInput{
		CurByModel:      map[string]Agg{},
		BaseByModel:     map[string]Agg{},
		CurTTFTByModel:  map[string][]weightedSample{},
		BaseTTFTByModel: map[string][]weightedSample{},
	}
	recordCur := func(model string, a Agg) {
		in.Cur = in.Cur.Add(a)
		if model != "" {
			in.CurByModel[model] = in.CurByModel[model].Add(a)
		}
		if a.P50N > 0 && a.TTFTP50 > 0 {
			ws := weightedSample{val: a.TTFTP50, weight: a.P50N}
			in.CurTTFTAll = append(in.CurTTFTAll, ws)
			if model != "" {
				in.CurTTFTByModel[model] = append(in.CurTTFTByModel[model], ws)
			}
		}
	}
	if win != 86400 && narrow != nil {
		for k, a := range narrow.ByKey {
			if k.Group == groupID {
				recordCur(k.Model, a)
			}
		}
	} else if st != nil && st.tr != nil {
		nb := st.tr.NowBucket()
		from := nb - 23*3600
		st.tr.Each(TFilter{Group: groupID, From: from}, func(r *TRow) {
			recordCur(r.Model, r.Agg)
		})
	}
	if st != nil && st.tr != nil {
		nb := st.tr.NowBucket()
		baseFrom := nb - 24*3600
		baseTo := nb
		if win == 86400 {
			baseFrom = nb - 47*3600
			baseTo = nb - 23*3600
		}
		st.tr.Each(TFilter{Group: groupID, From: baseFrom, To: baseTo}, func(r *TRow) {
			if r.Model == "" {
				return
			}
			in.BaseByModel[r.Model] = in.BaseByModel[r.Model].Add(r.Agg)
			if r.P50N > 0 && r.TTFTP50 > 0 {
				in.BaseTTFTByModel[r.Model] = append(in.BaseTTFTByModel[r.Model], weightedSample{val: r.TTFTP50, weight: r.P50N})
			}
		})
	}
	return in
}

func populateGroupLanesSummary(row *OverviewGroup, al *AllocationView, groupID int64) {
	row.DeadLanes = 0
	row.DeadModels = nil
	row.FallbackLanes = 0
	if al == nil {
		return
	}
	for _, lane := range al.Lanes {
		if lane.GroupID != groupID {
			continue
		}
		switch lane.Mode {
		case "dead":
			row.DeadLanes++
			row.DeadModels = append(row.DeadModels, lane.Model)
		case "fallback":
			row.FallbackLanes++
		}
	}
}

func populateOverviewGroupMetrics(row *OverviewGroup, in overviewMetricsInput) {
	cur := in.Cur
	row.OK = cur.Requests
	row.Requests = cur.Requests
	row.Errors = cur.ClientErrors
	row.Limited = cur.ClientLimited
	row.Fail = cur.ClientFail()
	row.ClientFail = cur.ClientFail()
	row.ClientTotal = cur.ClientTotal()
	row.ClientFailRate = ratePct(row.ClientFail, row.ClientTotal)
	row.NoAccount503 = cur.NoAccountFail
	row.authFail = cur.AuthFail
	row.upstream5xx = cur.Upstream5xx
	row.timeoutFail = cur.TimeoutFail

	row.TTFTMs = weightedMedianMs(in.CurTTFTAll)
	row.TTFTSamples = cur.P50N
	if row.TTFTSamples == 0 {
		row.TTFTSamples = cur.TTFTN
	}
	row.TTFTAlert = false
	row.TTFTAlertModel = ""
	row.TTFTAlertText = ""

	var (
		ttftCulprit   string
		ttftBestDiff  float64
		ttftBestN     int64
		ttftBestCurMs float64
	)
	for m, curSamples := range in.CurTTFTByModel {
		if m == "" {
			continue
		}
		curN := sumSampleWeights(curSamples)
		baseSamples := in.BaseTTFTByModel[m]
		baseN := sumSampleWeights(baseSamples)
		if curN < diagMinSamples || baseN < diagMinSamples {
			continue
		}
		curMed := weightedMedianMs(curSamples)
		baseMed := weightedMedianMs(baseSamples)
		if curMed == nil || baseMed == nil || *baseMed <= 0 {
			continue
		}
		if *curMed >= *baseMed*ttftMultiplier && *curMed >= *baseMed+ttftAddMs {
			diff := *curMed - *baseMed
			if ttftCulprit == "" || diff > ttftBestDiff ||
				(diff == ttftBestDiff && curN > ttftBestN) ||
				(diff == ttftBestDiff && curN == ttftBestN && m < ttftCulprit) {
				ttftCulprit = m
				ttftBestDiff = diff
				ttftBestN = curN
				ttftBestCurMs = *curMed
			}
		}
	}
	if ttftCulprit != "" {
		row.TTFTAlert = true
		row.TTFTAlertModel = ttftCulprit
		row.TTFTAlertText = fmt.Sprintf("%s 慢至 %s", ttftCulprit, formatMsLabel(ttftBestCurMs))
	}

	row.TPSSamples = cur.TPSN
	row.TPS = nil
	if cur.TPSN > 0 && cur.GenMs > 0 && cur.OutTokens > 0 {
		v := round1(float64(cur.OutTokens) / (float64(cur.GenMs) / 1000.0))
		row.TPS = &v
	}
	row.TPSAlert = false
	row.TPSAlertModel = ""
	row.TPSAlertText = ""

	var (
		tpsCulprit    string
		tpsBestDrop   float64
		tpsBestN      int64
		tpsBestCurTPS float64
	)
	for m, curM := range in.CurByModel {
		if m == "" {
			continue
		}
		baseM := in.BaseByModel[m]
		if curM.TPSN < diagMinSamples || baseM.TPSN < diagMinSamples ||
			curM.GenMs <= 0 || curM.OutTokens <= 0 || baseM.GenMs <= 0 || baseM.OutTokens <= 0 {
			continue
		}
		curTPS := float64(curM.OutTokens) / (float64(curM.GenMs) / 1000.0)
		baseTPS := float64(baseM.OutTokens) / (float64(baseM.GenMs) / 1000.0)
		if baseTPS <= 0 {
			continue
		}
		dropRatio := (baseTPS - curTPS) / baseTPS
		if dropRatio > tpsDropRatio {
			if tpsCulprit == "" || dropRatio > tpsBestDrop ||
				(dropRatio == tpsBestDrop && curM.TPSN > tpsBestN) ||
				(dropRatio == tpsBestDrop && curM.TPSN == tpsBestN && m < tpsCulprit) {
				tpsCulprit = m
				tpsBestDrop = dropRatio
				tpsBestN = curM.TPSN
				tpsBestCurTPS = curTPS
			}
		}
	}
	if tpsCulprit != "" {
		row.TPSAlert = true
		row.TPSAlertModel = tpsCulprit
		row.TPSAlertText = fmt.Sprintf("%s 降至 %.1f tok/s", tpsCulprit, round1(tpsBestCurTPS))
	}

	// 缓存命中率：排除 24h 基线和当前窗口 CacheRead 均为 0 的不可缓存模型
	var validRead, validTotal int64
	excluded := map[string]bool{}
	for m, curM := range in.CurByModel {
		if m == "" {
			continue
		}
		baseM := in.BaseByModel[m]
		if curM.CacheRead == 0 && baseM.CacheRead == 0 {
			excluded[m] = true
			continue
		}
		validRead += curM.CacheRead
		validTotal += curM.CacheTotal
	}
	row.CacheRead = validRead
	row.CacheTotal = validTotal
	row.CacheRate = ratePctPtr(validRead, validTotal)
	row.CacheDelta = nil
	row.CacheAlert = false
	row.CacheAlertModel = ""
	row.CacheAlertText = ""
	row.CacheSpreadText = ""

	var (
		cacheCulprit      string
		cacheBestDrop     float64
		cacheBestTokens   int64
		cacheBestCurRate  float64
		cacheBestBaseRate float64
	)
	for m, curM := range in.CurByModel {
		if m == "" || excluded[m] {
			continue
		}
		baseM := in.BaseByModel[m]
		if curM.CacheTotal < cacheBaselineMinTokens || baseM.CacheTotal < cacheBaselineMinTokens {
			continue
		}
		curRate := float64(curM.CacheRead) * 100 / float64(curM.CacheTotal)
		baseRate := float64(baseM.CacheRead) * 100 / float64(baseM.CacheTotal)
		drop := baseRate - curRate
		if drop > cacheDropThresholdPP {
			if cacheCulprit == "" || drop > cacheBestDrop ||
				(drop == cacheBestDrop && curM.CacheTotal > cacheBestTokens) ||
				(drop == cacheBestDrop && curM.CacheTotal == cacheBestTokens && m < cacheCulprit) {
				cacheCulprit = m
				cacheBestDrop = drop
				cacheBestTokens = curM.CacheTotal
				cacheBestCurRate = curRate
				cacheBestBaseRate = baseRate
			}
		}
	}
	if cacheCulprit != "" {
		row.CacheAlert = true
		delta := round1(-cacheBestDrop)
		row.CacheDelta = &delta
		row.CacheAlertModel = cacheCulprit
		row.CacheAlertText = fmt.Sprintf("%s 跌至 %.1f%%（平时 %.1f%%）", cacheCulprit, cacheBestCurRate, cacheBestBaseRate)
	}

	// Step B: Mix-adjusted group fallback
	var (
		mixCurRead      int64
		mixCurTotal     int64
		mixExpectedRead float64
	)
	for m, curM := range in.CurByModel {
		if m == "" || excluded[m] {
			continue
		}
		baseM := in.BaseByModel[m]
		if curM.CacheTotal > 0 && baseM.CacheTotal >= cacheMixMinBaseTokens {
			mixCurRead += curM.CacheRead
			mixCurTotal += curM.CacheTotal
			mixExpectedRead += float64(curM.CacheTotal) * (float64(baseM.CacheRead) / float64(baseM.CacheTotal))
		}
	}
	if mixCurTotal >= cacheBaselineMinTokens {
		mixActualRate := float64(mixCurRead) * 100 / float64(mixCurTotal)
		mixExpectedRate := mixExpectedRead * 100 / float64(mixCurTotal)
		mixDelta := round1(mixActualRate - mixExpectedRate)
		if !row.CacheAlert {
			row.CacheDelta = &mixDelta
		}
		if !row.CacheAlert && validTotal >= cacheBaselineMinTokens && mixExpectedRate-mixActualRate > cacheDropThresholdPP {
			row.CacheAlert = true
			row.CacheAlertText = fmt.Sprintf("整组较平时跌 %.1f%%", mixExpectedRate-mixActualRate)
		}
	}

	// Intra-group spread callout (> 25pp) when no cache alert
	if !row.CacheAlert && row.CacheRate != nil {
		var (
			eligibleCount int
			minRate       float64
			maxRate       float64
			topModel      string
			topCur        Agg
		)
		for m, curM := range in.CurByModel {
			if m == "" || excluded[m] || curM.CacheTotal <= 0 {
				continue
			}
			eligible := curM.CacheTotal >= cacheMixMinBaseTokens || (validTotal > 0 && float64(curM.CacheTotal)*100/float64(validTotal) >= 5.0)
			if !eligible {
				continue
			}
			r := float64(curM.CacheRead) * 100 / float64(curM.CacheTotal)
			if eligibleCount == 0 {
				minRate, maxRate = r, r
			} else {
				if r < minRate {
					minRate = r
				}
				if r > maxRate {
					maxRate = r
				}
			}
			eligibleCount++
			if topModel == "" || curM.CacheTotal > topCur.CacheTotal || (curM.CacheTotal == topCur.CacheTotal && m < topModel) {
				topModel = m
				topCur = curM
			}
		}
		if eligibleCount >= 2 && maxRate-minRate > cacheSpreadThresholdPP && topModel != "" {
			topPct := ratePct(topCur.CacheRead, topCur.CacheTotal)
			row.CacheSpreadText = fmt.Sprintf("主力 %s %.1f%%", topModel, topPct)
		}
	}

	// Top 3 models by current-window traffic
	type modelEntry struct {
		model string
		reqs  int64
		agg   Agg
	}
	var entries []modelEntry
	var totalModelReqs int64
	for m, curM := range in.CurByModel {
		if m == "" {
			continue
		}
		reqs := curM.ClientTotal()
		if reqs == 0 {
			reqs = curM.Requests + curM.AttemptFails()
		}
		if reqs <= 0 {
			continue
		}
		totalModelReqs += reqs
		entries = append(entries, modelEntry{model: m, reqs: reqs, agg: curM})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].reqs != entries[j].reqs {
			return entries[i].reqs > entries[j].reqs
		}
		return entries[i].model < entries[j].model
	})
	if len(entries) > 3 {
		entries = entries[:3]
	}
	row.TopModels = make([]OverviewModelStat, 0, len(entries))
	for _, e := range entries {
		stat := OverviewModelStat{
			Model:    e.model,
			Requests: e.reqs,
			Share:    ratePct(e.reqs, totalModelReqs),
			TTFTMs:   weightedMedianMs(in.CurTTFTByModel[e.model]),
		}
		if e.agg.TPSN > 0 && e.agg.GenMs > 0 && e.agg.OutTokens > 0 {
			stat.TPS = round1Ptr(float64(e.agg.OutTokens) / (float64(e.agg.GenMs) / 1000.0))
		}
		if !excluded[e.model] && e.agg.CacheTotal > 0 {
			stat.CacheRate = ratePctPtr(e.agg.CacheRead, e.agg.CacheTotal)
		}
		row.TopModels = append(row.TopModels, stat)
	}
}

func dominantFailVerdict(r *OverviewGroup, fallback string) string {
	switch {
	case r.Limited*2 >= r.ClientFail:
		return "429 限流集中"
	case r.authFail*2 >= r.ClientFail:
		return "鉴权/余额异常"
	case r.upstream5xx*2 >= r.ClientFail:
		return "上游 5xx 集中"
	case r.timeoutFail*2 >= r.ClientFail:
		return "超时/断流集中"
	default:
		return fallback
	}
}

func judgeOverviewGroup(r *OverviewGroup) {
	switch {
	case r.NoAccount503 > 0:
		r.Level = "bad"
		r.Verdict = "无可用账号"
		r.Summary = "出现 503 无可用账号报错，当前分组可用容量不足"
	case r.Serving == 0 && r.ZeroAccounts == 0 && (r.Keys > 0 || r.Users > 0 || r.ClientTotal > 0):
		r.Level = "bad"
		r.Verdict = "无可用账号"
		r.Summary = "当前分组没有可用账号"
	case r.DeadLanes > 0:
		r.Level = "bad"
		r.Verdict = "线路无可用账号"
		if len(r.DeadModels) > 0 {
			r.Summary = fmt.Sprintf("%d 条模型线路无可用账号（%s）", r.DeadLanes, strings.Join(limitStrings(r.DeadModels, 3), "、"))
		} else {
			r.Summary = fmt.Sprintf("%d 条模型线路无可用账号", r.DeadLanes)
		}
	case r.ClientTotal >= diagMinSamples && r.ClientFailRate >= 10:
		r.Level = "bad"
		r.Verdict = dominantFailVerdict(r, "失败率过高")
		r.Summary = fmt.Sprintf("失败率 %.1f%%（%d/%d）", r.ClientFailRate, r.ClientFail, r.ClientTotal)
	case r.ClientTotal >= diagMinSamples && r.ClientFailRate >= 3:
		r.Level = "warn"
		r.Verdict = dominantFailVerdict(r, "失败率偏高")
		r.Summary = fmt.Sprintf("失败率 %.1f%%（%d/%d）", r.ClientFailRate, r.ClientFail, r.ClientTotal)
	case r.FallbackLanes > 0:
		r.Level = "warn"
		r.Verdict = "仅零权重兜底"
		r.Summary = fmt.Sprintf("%d 条模型线路仅剩零权重账号兜底", r.FallbackLanes)
	case r.Serving == 0 && r.ZeroAccounts > 0 && (r.Keys > 0 || r.Users > 0 || r.ClientTotal > 0):
		r.Level = "warn"
		r.Verdict = "仅零权重兜底"
		r.Summary = fmt.Sprintf("绑定 %d 个在岗账号，当前均为零权重兜底", r.Accounts)
	case r.Serving == 1 && r.Accounts > 1 && (r.Keys > 0 || r.Users > 0 || r.ClientTotal > 0):
		r.Level = "warn"
		r.Verdict = "仅单账号可用"
		r.Summary = fmt.Sprintf("绑定 %d 个账号，当前仅剩 1 个可用", r.Accounts)
	case r.TTFTAlert:
		r.Level = "warn"
		r.Verdict = "首字耗时变慢"
		r.Summary = r.TTFTAlertText
	case r.TPSAlert:
		r.Level = "warn"
		r.Verdict = "输出速度变慢"
		r.Summary = r.TPSAlertText
	case r.CacheAlert:
		r.Level = "warn"
		r.Verdict = "缓存率下降"
		r.Summary = r.CacheAlertText
	case r.ClientTotal < diagMinSamples:
		r.Level = "idle"
		r.Verdict = "样本少"
		r.Summary = "当前时间段请求不足 20 次"
	default:
		r.Level = "good"
		r.Verdict = "运行正常"
		r.Summary = fmt.Sprintf("失败率 %.1f%%，可用账号 %d 个", r.ClientFailRate, r.Serving)
	}

	reasons := make([]string, 0, 6)
	appendReason := func(cand string) {
		if cand == "" || cand == r.Summary || strings.Contains(r.Summary, cand) {
			return
		}
		if !slices.Contains(reasons, cand) {
			reasons = append(reasons, cand)
		}
	}
	if r.NoAccount503 > 0 {
		appendReason(fmt.Sprintf("503 无可用账号 %d 次", r.NoAccount503))
	}
	if r.Serving == 0 && r.ZeroAccounts == 0 && (r.Keys > 0 || r.Users > 0 || r.ClientTotal > 0) {
		appendReason(fmt.Sprintf("可用账号 0 / %d（暂停或受限 %d）", r.Accounts, r.BlockedAccounts))
	}
	if r.DeadLanes > 0 {
		if len(r.DeadModels) > 0 {
			appendReason(fmt.Sprintf("%d 条模型线路无可用账号（%s）", r.DeadLanes, strings.Join(limitStrings(r.DeadModels, 3), "、")))
		} else {
			appendReason(fmt.Sprintf("%d 条模型线路无可用账号", r.DeadLanes))
		}
	}
	if r.ClientTotal >= diagMinSamples && r.ClientFail > 0 {
		appendReason(fmt.Sprintf("失败率 %.1f%%（%d/%d）", r.ClientFailRate, r.ClientFail, r.ClientTotal))
	}
	if r.FallbackLanes > 0 {
		appendReason(fmt.Sprintf("%d 条模型线路仅剩零权重账号兜底", r.FallbackLanes))
	}
	if r.Serving == 1 && r.Accounts > 1 && (r.Keys > 0 || r.Users > 0 || r.ClientTotal > 0) {
		appendReason(fmt.Sprintf("绑定 %d 个账号，当前仅剩 1 个可用", r.Accounts))
	}
	if r.TTFTAlert {
		appendReason(r.TTFTAlertText)
	}
	if r.TPSAlert {
		appendReason(r.TPSAlertText)
	}
	if r.CacheAlert {
		appendReason(r.CacheAlertText)
	}
	if r.ZeroAccounts > 0 {
		appendReason(fmt.Sprintf("零权重账号 %d 个", r.ZeroAccounts))
	}
	r.Reasons = reasons
}

func tierRank(level string) int {
	switch level {
	case "bad":
		return 0
	case "warn":
		return 1
	case "good":
		return 2
	default:
		return 3
	}
}

func sortOverviewGroups(groups []OverviewGroup) {
	sort.SliceStable(groups, func(i, j int) bool {
		x, y := groups[i], groups[j]
		rx, ry := tierRank(x.Level), tierRank(y.Level)
		if rx != ry {
			return rx < ry
		}
		if x.ClientFail != y.ClientFail {
			return x.ClientFail > y.ClientFail
		}
		if x.ClientFailRate != y.ClientFailRate {
			return x.ClientFailRate > y.ClientFailRate
		}
		if x.ClientTotal != y.ClientTotal {
			return x.ClientTotal > y.ClientTotal
		}
		return x.ID < y.ID
	})
}

// Overview 按指定时间窗（900 | 3600 | 86400）的调度总览
func (s *Service) Overview(ctx context.Context, windowSec int) (*Overview, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	return s.overviewOf(ctx, st, windowSec)
}

func (s *Service) overviewOf(ctx context.Context, st *state, windowSec int) (*Overview, error) {
	win := normalizeWindowSec(windowSec)
	al := s.allocationOf(st)
	byAcc, byGroup := ruleCounts(st.rules)
	states := accountStates(st, al, byAcc)
	now := effectiveNow(st)

	out := &Overview{
		Apply:             st.cfg.Apply,
		AsOf:              st.now,
		WindowSec:         win,
		Platforms:         []OverviewPlatform{},
		Groups:            []OverviewGroup{},
		Guarded:           []GuardedAcc{},
		ServingAccountIDs: []int64{},
		Names:             st.names(),
	}
	if win != 86400 && s.DB != nil {
		out.AsOf = now
	}
	items, err := s.activeIncidents(ctx, 0)
	if err != nil {
		return nil, err
	}
	out.Incidents = items
	out.projectLegacy(st.cat)

	activeGroupIDs := make([]int64, 0, len(st.cat.GroupIDs))
	for _, gid := range st.cat.GroupIDs {
		if g := st.cat.Groups[gid]; g != nil && g.Active() {
			activeGroupIDs = append(activeGroupIDs, gid)
		}
	}

	var narrow *narrowWindowData
	if win != 86400 && s.DB != nil {
		var err error
		narrow, err = s.loadNarrowWindowCached(ctx, st, win, now)
		if err != nil {
			return nil, err
		}
	}
	conc := st.cat.Concurrency(ctx, s.DB, s.Ops, activeGroupIDs, false)

	var gateCfg GateConfig
	var gateStates map[int64]GateState
	hasGate := s.GateLayer != nil
	if hasGate {
		gateCfg = s.GateLayer.Config()
		gateStates = s.GateLayer.States()
	}

	guarded := guardedByGroup(al)
	all := map[int64]*GuardedAcc{}

	for _, gid := range activeGroupIDs {
		g := st.cat.Groups[gid]
		row := OverviewGroup{
			ID:              gid,
			Name:            g.Name,
			Platform:        g.Platform,
			Guarded:         len(guarded[gid]),
			GuardedAccounts: guardedList(guarded[gid]),
			Concurrency:     conc.GroupSlots[gid],
			Users:           conc.GroupUsers[gid],
			Keys:            conc.GroupKeys[gid],
			TopModels:       []OverviewModelStat{},
			Reasons:         []string{},
		}
		if st.cfg.Auto.Enabled {
			row.Strategy = st.cfg.Auto.StrategyFor(gid)
		}
		populateGroupLanesSummary(&row, al, gid)
		for id, x := range guarded[gid] {
			y := all[id]
			if y == nil {
				y = &GuardedAcc{AccountID: id, Models: []string{}}
				if a := st.cat.Accounts[id]; a != nil {
					y.Platform = a.Platform
				}
				all[id] = y
			}
			y.Groups++
			y.Paused = y.Paused || x.Paused
			for _, m := range x.Models {
				if !slices.Contains(y.Models, m) {
					y.Models = append(y.Models, m)
				}
			}
		}
		servingTotal := 0
		for _, id := range g.Accounts {
			a := st.cat.Accounts[id]
			if a == nil || !a.Serving() {
				continue
			}
			servingTotal++
			okServ, _ := s.groupAccountStatus(st, al, gid, a, gateCfg, gateStates, hasGate)
			if !okServ {
				row.BlockedAccounts++
				continue
			}
			if byGroup[groupAcc{gid, id}].mostlyZero() {
				row.ZeroAccounts++
				continue
			}
			row.Serving++
		}
		row.Accounts = servingTotal
		metricsIn := collectGroupMetricsInput(st, narrow, gid, win)
		populateOverviewGroupMetrics(&row, metricsIn)
		judgeOverviewGroup(&row)
		out.Groups = append(out.Groups, row)
	}
	sortOverviewGroups(out.Groups)

	plats := map[string]*OverviewPlatform{}
	for _, a := range st.serving("") {
		out.ServingAccountIDs = append(out.ServingAccountIDs, a.ID)
		p := plats[a.Platform]
		if p == nil {
			p = &OverviewPlatform{Platform: a.Platform, States: map[string]int{}}
			plats[a.Platform] = p
		}
		p.Accounts++
		p.States[states[a.ID]]++
	}
	for _, g := range out.Groups {
		p := plats[g.Platform]
		if p == nil {
			p = &OverviewPlatform{Platform: g.Platform, States: map[string]int{}}
			plats[g.Platform] = p
		}
		p.GroupsCount++
		switch g.Level {
		case "bad":
			p.BadGroups++
		case "warn":
			p.WarnGroups++
		}
		p.OK += g.OK
		p.Fail += g.Fail
	}
	for _, p := range plats {
		out.Platforms = append(out.Platforms, *p)
	}
	sort.Slice(out.Platforms, func(i, j int) bool {
		if out.Platforms[i].BadGroups != out.Platforms[j].BadGroups {
			return out.Platforms[i].BadGroups > out.Platforms[j].BadGroups
		}
		if out.Platforms[i].WarnGroups != out.Platforms[j].WarnGroups {
			return out.Platforms[i].WarnGroups > out.Platforms[j].WarnGroups
		}
		ti := out.Platforms[i].OK + out.Platforms[i].Fail
		tj := out.Platforms[j].OK + out.Platforms[j].Fail
		if ti != tj {
			return ti > tj
		}
		return out.Platforms[i].Platform < out.Platforms[j].Platform
	})
	out.Guarded = guardedList(all)
	return out, nil
}
