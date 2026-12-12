package dispatch

import (
	"context"
	"fmt"
	"slices"
	"sort"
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

// isFailing 调用失败多：近 24 小时几乎没有成功。总览、分组页、待处理事项共用这一个口径
func isFailing(ok, fail int64) bool { return fail >= failingMin && ok*failingRatio < fail }

// isLowRate 成功率偏低：还有成功，但失败不少于 30 次、占到五分之一以上（没到「调用失败多」）
func isLowRate(ok, fail int64) bool { return ok > 0 && fail >= 30 && fail*5 >= ok+fail }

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
		case isFailing(d.Requests, d.Failed()):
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

// OverviewGroup 一个分组（含 0 流量异常分组与 composite 复合分组）
type OverviewGroup struct {
	ID              int64        `json:"id"`
	Name            string       `json:"name"`
	Platform        string       `json:"platform"`
	Serving         int          `json:"serving"`          // 真正在岗账号数（排除未启用、Gate Block、Hard Block、StatePaused）
	Accounts        int          `json:"accounts"`         // 绑定账号总数
	ZeroAccounts    int          `json:"zero_accounts"`    // 多数线路权重为 0 的账号数（不含 Hard Block）
	BlockedAccounts int          `json:"blocked_accounts"` // 被 Gate Block / Hard Block / StatePaused 拦截的账号数
	Guarded         int          `json:"guarded"`          // 被故障保护暂停或压低的账号数
	GuardedAccounts []GuardedAcc `json:"guarded_accounts"`
	Capacity        int          `json:"capacity"` // 真正在岗账号并发上限之和
	Concurrency     int          `json:"concurrency"`
	Users           int          `json:"users"`
	Keys            int          `json:"keys"`
	OK              int64        `json:"ok"`
	Fail            int64        `json:"fail"`
	Requests        int64        `json:"requests"`
	Errors          int64        `json:"errors"`
	Limited         int64        `json:"limited"`
	NoAccount503    int64        `json:"no_account_503"`
	ClientTotal     int64        `json:"client_total"`
	ClientFail      int64        `json:"client_fail"`
	ClientFailRate  float64      `json:"client_fail_rate"`
	Rescued         int64        `json:"rescued"`
	RescueRate      float64      `json:"rescue_rate"`
	TTFTP90Ms       *float64     `json:"ttft_p90_ms"`
	TTFTSamples     int64        `json:"ttft_samples"`
	TPS             *float64     `json:"tps"`
	TPSSamples      int64        `json:"tps_samples"`
	CacheRate       float64      `json:"cache_rate"`
	CacheRead       int64        `json:"cache_read"`
	CacheTotal      int64        `json:"cache_total"`
	CacheDelta      *float64     `json:"cache_delta"`
	CacheAlert      bool         `json:"cache_alert"`
	Level           string       `json:"level"`   // bad | warn | good | idle
	Verdict         string       `json:"verdict"` // 简洁短标签
	Summary         string       `json:"summary"`
	Reasons         []string     `json:"reasons"`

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
	Guarded []GuardedAcc `json:"guarded"`
	Todo    []TodoItem   `json:"todo"`
	Snoozed int          `json:"snoozed"` // 标了「已知」、暂时不列出的账号数
	Names   NameMap      `json:"names"`
}

func normalizeWindowSec(windowSec int) int {
	switch windowSec {
	case 3600, 86400:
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
	var fallbackReason string
	if hasGate {
		if gs, ok := gateStates[a.ID]; ok && gs.Blocked(st.now, gateCfg) {
			reason := "gate_balance"
			if gs.Kind == GateKindKey {
				reason = "gate_key"
			}
			if gateCfg.Mode == GateModeBlock {
				return false, reason
			}
			fallbackReason = reason + "_fallback"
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
	return true, fallbackReason
}

func populateOverviewGroupMetrics(row *OverviewGroup, cur Agg, prevCacheRead, prevCacheTotal int64) {
	row.OK = cur.Requests
	row.Requests = cur.Requests
	row.Errors = cur.ClientErrors
	row.Limited = cur.ClientLimited
	row.Fail = cur.ClientFail()
	row.ClientFail = cur.ClientFail()
	row.ClientTotal = cur.ClientTotal()
	row.ClientFailRate = ratePct(row.ClientFail, row.ClientTotal)
	row.NoAccount503 = cur.NoAccountFail
	row.Rescued = cur.Rescued
	row.RescueRate = ratePct(row.Rescued, row.ClientFail+row.Rescued)
	row.TTFTSamples = cur.TTFTN
	if cur.TTFTN > 0 {
		v := round1(cur.TTFTP90)
		row.TTFTP90Ms = &v
	}
	row.TPSSamples = cur.TPSN
	if cur.GenMs > 0 && cur.OutTokens > 0 {
		v := round1(float64(cur.OutTokens) / (float64(cur.GenMs) / 1000.0))
		row.TPS = &v
	}
	row.CacheRead = cur.CacheRead
	row.CacheTotal = cur.CacheTotal
	row.CacheRate = ratePct(cur.CacheRead, cur.CacheTotal)
	row.CacheDelta = nil
	row.CacheAlert = false
	if cur.CacheTotal >= cacheBaselineMinTokens && prevCacheTotal >= cacheBaselineMinTokens {
		prevRate := ratePct(prevCacheRead, prevCacheTotal)
		delta := round1(row.CacheRate - prevRate)
		row.CacheDelta = &delta
		row.CacheAlert = delta <= -10
	}
	row.authFail = cur.AuthFail
	row.upstream5xx = cur.Upstream5xx
	row.timeoutFail = cur.TimeoutFail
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
	reasons := make([]string, 0, 4)
	if r.NoAccount503 > 0 {
		reasons = append(reasons, fmt.Sprintf("503 无可用账号 %d 次", r.NoAccount503))
	}
	if r.Serving == 0 && (r.Keys > 0 || r.Users > 0 || r.ClientTotal > 0) {
		reasons = append(reasons, fmt.Sprintf("可用账号 0 / %d（暂停或受限 %d）", r.Accounts, r.BlockedAccounts))
	}
	if r.ClientTotal >= diagMinSamples && r.ClientFail > 0 {
		reasons = append(reasons, fmt.Sprintf("失败率 %.1f%%（%d/%d）", r.ClientFailRate, r.ClientFail, r.ClientTotal))
	}
	if r.TTFTP90Ms != nil && *r.TTFTP90Ms >= 6000 {
		reasons = append(reasons, fmt.Sprintf("首字 P90 %.1fs", *r.TTFTP90Ms/1000))
	}
	if r.CacheDelta != nil && *r.CacheDelta <= -10 {
		reasons = append(reasons, fmt.Sprintf("缓存命中率变化 %.1f%%", *r.CacheDelta))
	}
	if r.Rescued >= 5 && r.ClientTotal+r.Rescued > 0 && float64(r.Rescued)*100/float64(r.ClientTotal+r.Rescued) >= 5 {
		reasons = append(reasons, fmt.Sprintf("自动重试成功 %d 次（%.1f%%）", r.Rescued, r.RescueRate))
	}
	if r.Capacity > 0 && float64(r.Concurrency)/float64(r.Capacity) >= 0.85 {
		reasons = append(reasons, fmt.Sprintf("并发 %d/%d", r.Concurrency, r.Capacity))
	}
	if r.ZeroAccounts > 0 {
		reasons = append(reasons, fmt.Sprintf("零权重账号 %d 个", r.ZeroAccounts))
	}
	r.Reasons = reasons

	switch {
	case r.NoAccount503 > 0:
		r.Level = "bad"
		r.Verdict = "无可用账号"
		r.Summary = "出现 503 无可用账号报错，当前分组可用容量不足"
	case r.Serving == 0 && (r.Keys > 0 || r.Users > 0 || r.ClientTotal > 0):
		r.Level = "bad"
		r.Verdict = "无可用账号"
		r.Summary = "当前分组没有可用账号"
	case r.ClientTotal < diagMinSamples:
		r.Level = "idle"
		r.Verdict = "样本少"
		r.Summary = "当前时间段请求不足 20 次"
	case r.ClientFailRate >= 10:
		r.Level = "bad"
		r.Verdict = dominantFailVerdict(r, "失败率过高")
		r.Summary = fmt.Sprintf("失败率 %.1f%%（%d/%d）", r.ClientFailRate, r.ClientFail, r.ClientTotal)
	case r.TTFTP90Ms != nil && *r.TTFTP90Ms >= 12000:
		r.Level = "bad"
		r.Verdict = "首字响应过慢"
		r.Summary = fmt.Sprintf("首字耗时 P90 达到 %.1fs，响应明显偏慢", *r.TTFTP90Ms/1000)
	case r.CacheDelta != nil && *r.CacheDelta <= -20:
		r.Level = "bad"
		r.Verdict = "缓存率下降"
		r.Summary = fmt.Sprintf("缓存命中率较前 1 小时下降 %.1f 个百分点", -*r.CacheDelta)
	case r.ClientFailRate >= 3:
		r.Level = "warn"
		r.Verdict = dominantFailVerdict(r, "失败率偏高")
		r.Summary = fmt.Sprintf("失败率 %.1f%%（%d/%d）", r.ClientFailRate, r.ClientFail, r.ClientTotal)
	case r.TTFTP90Ms != nil && *r.TTFTP90Ms >= 6000:
		r.Level = "warn"
		r.Verdict = "首字偏慢"
		r.Summary = fmt.Sprintf("首字耗时 P90 达到 %.1fs", *r.TTFTP90Ms/1000)
	case r.CacheDelta != nil && *r.CacheDelta <= -10:
		r.Level = "warn"
		r.Verdict = "缓存率下降"
		r.Summary = fmt.Sprintf("缓存命中率较前 1 小时下降 %.1f 个百分点", -*r.CacheDelta)
	case r.Rescued >= 5 && r.ClientTotal+r.Rescued > 0 && float64(r.Rescued)*100/float64(r.ClientTotal+r.Rescued) >= 5:
		r.Level = "warn"
		r.Verdict = "重试偏多"
		r.Summary = fmt.Sprintf("自动换号重试成功 %d 次（占比 %.1f%%）", r.Rescued, r.RescueRate)
	case r.Capacity > 0 && float64(r.Concurrency)/float64(r.Capacity) >= 0.85:
		r.Level = "warn"
		r.Verdict = "并发接近上限"
		r.Summary = fmt.Sprintf("当前并发 %d / %d（%.0f%%）", r.Concurrency, r.Capacity, float64(r.Concurrency)*100/float64(r.Capacity))
	default:
		r.Level = "good"
		r.Verdict = "运行正常"
		r.Summary = fmt.Sprintf("失败率 %.1f%%，可用账号 %d 个", r.ClientFailRate, r.Serving)
	}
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

	var from, prevFrom, prevTo int64
	if st.tr != nil {
		nb := st.tr.NowBucket()
		from = nb - 23*3600
		prevFrom = nb - 47*3600
		prevTo = nb - 23*3600
	}

	out := &Overview{
		Apply:     st.cfg.Apply,
		AsOf:      st.now,
		WindowSec: win,
		Platforms: []OverviewPlatform{},
		Groups:    []OverviewGroup{},
		Guarded:   []GuardedAcc{},
		Names:     st.names(),
	}
	if win != 86400 && s.DB != nil {
		out.AsOf = now
	}
	out.Todo, out.Snoozed = s.todo(ctx, st, byAcc, states)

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
		var (
			curAgg         Agg
			prevCacheRead  int64
			prevCacheTotal int64
		)
		if narrow != nil {
			for k, a := range narrow.ByKey {
				if k.Group == gid {
					curAgg = curAgg.Add(a)
				}
			}
			if pc, ok := narrow.PrevCache[gid]; ok {
				prevCacheRead, prevCacheTotal = pc[0], pc[1]
			}
		} else if st.tr != nil {
			st.tr.Each(TFilter{Group: gid, From: from}, func(r *TRow) {
				curAgg = curAgg.Add(r.Agg)
			})
			st.tr.Each(TFilter{Group: gid, From: prevFrom, To: prevTo}, func(r *TRow) {
				prevCacheRead += r.CacheRead
				prevCacheTotal += r.CacheTotal
			})
		}

		row := OverviewGroup{
			ID:              gid,
			Name:            g.Name,
			Platform:        g.Platform,
			Accounts:        len(g.Accounts),
			Guarded:         len(guarded[gid]),
			GuardedAccounts: guardedList(guarded[gid]),
			Concurrency:     conc.GroupSlots[gid],
			Users:           conc.GroupUsers[gid],
			Keys:            conc.GroupKeys[gid],
		}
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
		for _, id := range g.Accounts {
			a := st.cat.Accounts[id]
			if a == nil || !a.Serving() {
				continue
			}
			okServ, _ := s.groupAccountStatus(st, al, gid, a, gateCfg, gateStates, hasGate)
			if !okServ {
				row.BlockedAccounts++
				continue
			}
			row.Serving++
			if a.Concurrency > 0 {
				row.Capacity += a.Concurrency
			}
			if byGroup[groupAcc{gid, id}].mostlyZero() {
				row.ZeroAccounts++
			}
		}
		populateOverviewGroupMetrics(&row, curAgg, prevCacheRead, prevCacheTotal)
		judgeOverviewGroup(&row)
		out.Groups = append(out.Groups, row)
	}
	sortOverviewGroups(out.Groups)

	plats := map[string]*OverviewPlatform{}
	for _, a := range st.serving("") {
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
