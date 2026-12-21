// Package channelstatus — [plus] 编排层：配置 + 分组目录 + 信号来源 + 评分 + 分类 → 用户端快照。
// 只依赖 ports.go 中的接口，具体实现由 Deps 注入。
package channelstatus

import (
	"context"
	"errors"
	"log"
	"math"
	"sort"
	"time"
)

const (
	minDisplayTTFTSamples   int64 = 10
	minCacheEffectiveTokens int64 = 10000
	minCacheableRequests    int64 = 10
)

var ErrDisabled = errors.New("channelstatus: disabled")

// Deps 依赖注入
type Deps struct {
	Config      ConfigStore
	Catalog     GroupCatalog
	Source      SignalSource   // 被动信号（通常是 CachedSource 包装的 PassiveSource）
	CacheReader CacheRateReader // 可选：分组缓存率统计
	Coverage    CoverageReader // 可选：聚合数据覆盖到的时间点
	Scorer      Scorer         // 为 nil 时用 DefaultScorer
	Classifier  Classifier     // 为 nil 时用 ThresholdClassifier
	Fallback    FallbackJudge  // 可选：被动样本不足时的兜底判定
	Location    *time.Location
	Now         func() time.Time
	OnSaved     func() // 配置保存后的回调（如清空缓存）
}

type Service struct{ d Deps }

func NewService(d Deps) *Service {
	if d.Scorer == nil {
		d.Scorer = DefaultScorer{}
	}
	if d.Classifier == nil {
		d.Classifier = ThresholdClassifier{}
	}
	if d.Location == nil {
		d.Location = time.Local
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// Meta 用户端轻量信息（侧边栏显隐、默认粒度）
type Meta struct {
	Enabled            bool        `json:"enabled"`
	RefreshSeconds     int         `json:"refresh_seconds"`
	DefaultGranularity Granularity `json:"default_granularity"`
}

func (s *Service) Meta(ctx context.Context) (Meta, error) {
	cfg, _, err := s.d.Config.Load(ctx)
	if err != nil {
		return Meta{}, err
	}
	return Meta{Enabled: cfg.Enabled, RefreshSeconds: cfg.RefreshSeconds, DefaultGranularity: cfg.DefaultGranularity}, nil
}

// visibleRow 一行待计算的分组
type visibleRow struct {
	platform int
	layout   GroupLayout
	info     GroupInfo
}

// Snapshot 用户端快照；granularity 为空时取配置默认值
func (s *Service) Snapshot(ctx context.Context, granularity string) (*Snapshot, error) {
	cfg, _, err := s.d.Config.Load(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return nil, ErrDisabled
	}
	gran := cfg.DefaultGranularity
	if g, ok := ParseGranularity(granularity); ok {
		gran = g
	}
	catalog, err := s.d.Catalog.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]GroupInfo, len(catalog))
	for _, g := range catalog {
		byID[g.ID] = g
	}
	merged := MergeLayout(cfg.Layout, catalog, cfg.AutoShowNewGroups)

	snap := &Snapshot{Granularity: gran, RefreshSeconds: cfg.RefreshSeconds, Platforms: []PlatformView{}}
	var rows []visibleRow
	for _, p := range merged.Layout {
		if !p.Visible {
			continue
		}
		pv := PlatformView{Platform: p.Platform, Name: p.TabName, Groups: []GroupView{}}
		if pv.Name == "" {
			pv.Name = PlatformDisplayName(p.Platform)
		}
		pi := -1
		for _, g := range p.Groups {
			if !g.Visible {
				continue
			}
			if pi < 0 {
				snap.Platforms = append(snap.Platforms, pv)
				pi = len(snap.Platforms) - 1
			}
			rows = append(rows, visibleRow{platform: pi, layout: g, info: byID[g.GroupID]})
		}
	}
	if len(rows) == 0 {
		return snap, nil
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.layout.GroupID
	}

	now := s.d.Now().Truncate(time.Minute) // 对齐到分钟，使缓存键在一分钟内稳定
	tl := BuildTimeline(gran, now, s.d.Location)
	history, err := s.d.Source.Fetch(ctx, ids, tl.Start, tl.End, tl.Bucket)
	if err != nil {
		return nil, err
	}
	snap.DataThrough = s.dataThrough(ctx)
	covered, coverageKnown := s.coveredBuckets(ctx, tl.Start, tl.End, tl.Bucket)
	current, err := s.currentVerdicts(ctx, cfg, ids, now)
	if err != nil {
		return nil, err
	}
	ttftByGroup, err := s.resolveDisplayTTFT(ctx, cfg, current, now)
	if err != nil {
		return nil, err
	}
	var cacheWindows map[int64]GroupCacheWindows
	if s.d.CacheReader != nil {
		var cacheIDs []int64
		for _, id := range ids {
			if current[id].windowMinutes > 0 {
				cacheIDs = append(cacheIDs, id)
			}
		}
		if len(cacheIDs) > 0 {
			cw, cerr := s.d.CacheReader.FetchGroupCacheWindows(ctx, cacheIDs, now)
			if cerr != nil {
				log.Printf("[plus.channelstatus] load cache rate: %v", cerr)
			} else {
				cacheWindows = cw
			}
		}
	}

	historyRules := cfg.Rules.ForHistory()
	for _, r := range rows {
		gv := GroupView{
			GroupID:        r.layout.GroupID,
			Name:           r.layout.DisplayName,
			Subtitle:       r.layout.Subtitle,
			RateMultiplier: r.info.RateMultiplier,
			Status:         StatusUnknown,
			History:        make([]Bucket, tl.Count),
		}
		if gv.Name == "" {
			gv.Name = r.info.Name
		}
		if v, ok := current[gv.GroupID]; ok {
			gv.Status, gv.Score = v.status, roundScore(v.score)
			gv.WindowMinutes, gv.Requests = v.windowMinutes, v.requests
			if v.windowMinutes > 0 {
				gv.TTFTP50Ms = ttftByGroup[gv.GroupID]
				if cw, hasCW := cacheWindows[gv.GroupID]; hasCW {
					gv.CacheRate = ComputeGroupCacheRateForWindow(cw, v.windowMinutes)
				}
			}
		}
		hist := history[gv.GroupID]
		for i := 0; i < tl.Count; i++ {
			start := tl.BucketStart(i)
			b := Bucket{Start: start, Status: StatusUnknown, Kind: BucketNoTraffic}
			elapsed := !start.Add(tl.Bucket).After(now) // 当前未结束的那一格不判缺失
			switch {
			case coverageKnown && elapsed && !covered[start.Unix()]:
				// 聚合表这一整段一行都没有：数据没生成（中途断档、回填没到），
				// 不是「没人调用」——如实标缺失，不要和空转混在一起
				b.Kind = BucketMissing
			default:
				// 历史条只用真实流量，不用探测补洞；每格的样本门槛单独配置（通常比当前状态低）
				if sig, ok := hist[start.Unix()]; ok {
					b.Requests = sig.Requests
					b.Score = roundScore(s.d.Scorer.Score(sig, historyRules))
					if b.Score == nil {
						b.Kind = BucketLowSample
					} else {
						b.Kind = BucketJudged
						b.Status = s.d.Classifier.Classify(b.Score, historyRules)
					}
				}
			}
			gv.History[i] = b
		}
		pv := &snap.Platforms[r.platform]
		pv.Groups = append(pv.Groups, gv)
	}
	return snap, nil
}

// dataThrough 聚合数据覆盖到的时间点；读取失败按未知处理，不阻塞页面
func (s *Service) dataThrough(ctx context.Context) *time.Time {
	if s.d.Coverage == nil {
		return nil
	}
	t, err := s.d.Coverage.DataThrough(ctx)
	if err != nil {
		return nil
	}
	return t
}

// coveredBuckets 聚合表里确实有数据的桶；第二个返回值表示覆盖信息是否可信，
// 读不到时不要据此标缺失（宁可显示成无请求，也不要凭空打上「数据缺失」）
func (s *Service) coveredBuckets(ctx context.Context, start, end time.Time, bucket time.Duration) (map[int64]bool, bool) {
	if s.d.Coverage == nil {
		return nil, false
	}
	m, err := s.d.Coverage.CoveredBuckets(ctx, start, end, bucket)
	if err != nil {
		return nil, false
	}
	return m, true
}

// currentResult 当前判定 + 实际使用的窗口与样本量
type currentResult struct {
	status        Status
	score         *float64
	windowMinutes int // 0 表示来自兜底探测
	requests      int64
	signal        Signal
}

// verdictWindows 当前状态的候选窗口：先按配置，样本不足再逐级放宽，
// 让低流量分组也能得到判定，而不是永远「暂无数据」。
func verdictWindows(base int) []int {
	seen := map[int]bool{}
	out := []int{}
	for _, m := range []int{base, 60, 360, 1440} {
		if m <= 0 || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	sort.Ints(out)
	return out
}

// currentVerdicts 判定窗口内的当前状态：被动样本足够则按健康分，否则放宽窗口；
// 仍无结论时交给兜底判定，再没有就是暂无数据
func (s *Service) currentVerdicts(ctx context.Context, cfg Config, ids []int64, now time.Time) (map[int64]currentResult, error) {
	out, lacking, err := s.passiveVerdictsOnly(ctx, cfg, ids, now)
	if err != nil {
		return nil, err
	}
	if len(lacking) > 0 && s.d.Fallback != nil {
		for id, v := range s.d.Fallback.Judge(ctx, cfg, lacking) {
			out[id] = currentResult{status: v.Status, score: v.Score}
		}
	}
	return out, nil
}

// passiveVerdictsOnly 仅运行被动窗口顺延判定，不触发兜底探测（零写副作用）
func (s *Service) passiveVerdictsOnly(ctx context.Context, cfg Config, ids []int64, now time.Time) (map[int64]currentResult, map[int64]int64, error) {
	out := make(map[int64]currentResult, len(ids))
	pending := make(map[int64]bool, len(ids))
	for _, id := range ids {
		pending[id] = true
	}
	lastRequests := map[int64]int64{}
	for _, minutes := range verdictWindows(cfg.JudgeWindowMinutes) {
		if len(pending) == 0 {
			break
		}
		window := time.Duration(minutes) * time.Minute
		start := now.Add(-window)
		sigs, err := s.d.Source.Fetch(ctx, pendingIDs(pending), start, now, window)
		if err != nil {
			return nil, nil, err
		}
		for id := range pending {
			sig := sigs[id][start.Unix()]
			lastRequests[id] = sig.Requests
			if score := s.d.Scorer.Score(sig, cfg.Rules); score != nil {
				out[id] = currentResult{
					status:        s.d.Classifier.Classify(score, cfg.Rules),
					score:         score,
					windowMinutes: minutes,
					requests:      sig.Requests,
					signal:        sig,
				}
				delete(pending, id)
			}
		}
	}
	lacking := make(map[int64]int64, len(pending))
	for id := range pending {
		lacking[id] = lastRequests[id]
	}
	return out, lacking, nil
}

// ActiveGroupVerdict 全量活跃分组的只读判定视图（无视 cfg.Enabled 与 layout Visible 过滤）
type ActiveGroupVerdict struct {
	GroupID        int64    `json:"group_id"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	RateMultiplier float64  `json:"rate_multiplier"`
	Status         Status   `json:"status"`
	Score          *float64 `json:"score"`
	WindowMinutes  int      `json:"window_minutes"`
	Requests       int64    `json:"requests"`
	TTFTP50Ms      *int64   `json:"ttft_p50_ms"`
	CacheRate      *float64 `json:"cache_rate"`
}

// ActiveVerdictsSnapshot 全量活跃分组的只读快照
type ActiveVerdictsSnapshot struct {
	DataThrough *time.Time           `json:"data_through"`
	MinSample   int64                `json:"min_sample"`
	Groups      []ActiveGroupVerdict `json:"groups"`
}

// AllActiveVerdicts 返回全量活跃分组的被动判定结果：绕过 cfg.Enabled 与 layout.Visible，且绝不调用 FallbackJudge。
func (s *Service) AllActiveVerdicts(ctx context.Context, windowMinutes int) (*ActiveVerdictsSnapshot, error) {
	cfg, _, err := s.d.Config.Load(ctx)
	if err != nil {
		return nil, err
	}
	if windowMinutes > 0 {
		cfg.JudgeWindowMinutes = windowMinutes
	}
	catalog, err := s.d.Catalog.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := &ActiveVerdictsSnapshot{
		DataThrough: s.dataThrough(ctx),
		MinSample:   cfg.Rules.MinSample,
		Groups:      make([]ActiveGroupVerdict, 0, len(catalog)),
	}
	if len(catalog) == 0 {
		return out, nil
	}
	ids := make([]int64, len(catalog))
	for i, g := range catalog {
		ids[i] = g.ID
	}
	now := s.d.Now().Truncate(time.Minute)
	current, _, err := s.passiveVerdictsOnly(ctx, cfg, ids, now)
	if err != nil {
		return nil, err
	}
	ttftByGroup, err := s.resolveDisplayTTFT(ctx, cfg, current, now)
	if err != nil {
		return nil, err
	}
	var cacheWindows map[int64]GroupCacheWindows
	if s.d.CacheReader != nil {
		var cacheIDs []int64
		for _, id := range ids {
			if current[id].windowMinutes > 0 {
				cacheIDs = append(cacheIDs, id)
			}
		}
		if len(cacheIDs) > 0 {
			cw, cerr := s.d.CacheReader.FetchGroupCacheWindows(ctx, cacheIDs, now)
			if cerr != nil {
				log.Printf("[plus.channelstatus] load cache rate: %v", cerr)
			} else {
				cacheWindows = cw
			}
		}
	}
	for _, g := range catalog {
		row := ActiveGroupVerdict{
			GroupID:        g.ID,
			Name:           g.Name,
			Platform:       g.Platform,
			RateMultiplier: g.RateMultiplier,
			Status:         StatusUnknown,
		}
		if v, ok := current[g.ID]; ok {
			row.Status, row.Score = v.status, roundScore(v.score)
			row.WindowMinutes, row.Requests = v.windowMinutes, v.requests
			if v.windowMinutes > 0 {
				row.TTFTP50Ms = ttftByGroup[g.ID]
				if cw, okCW := cacheWindows[g.ID]; okCW {
					row.CacheRate = ComputeGroupCacheRateForWindow(cw, v.windowMinutes)
				}
			}
		}
		out.Groups = append(out.Groups, row)
	}
	return out, nil
}

// resolveDisplayTTFT 为展示层首字耗时执行自适应窗口顺延（默认 15m -> 1h -> 6h -> 24h，样本 >= 10）；
// 兜底探测（windowMinutes == 0）或顺延至 24h 仍不足样本时返回 nil。
func (s *Service) resolveDisplayTTFT(ctx context.Context, cfg Config, current map[int64]currentResult, now time.Time) (map[int64]*int64, error) {
	out := make(map[int64]*int64, len(current))
	need := map[int64]int{}
	for id, res := range current {
		if res.windowMinutes <= 0 {
			continue
		}
		if res.signal.TTFTP50Ms != nil && res.signal.TTFTSamples >= minDisplayTTFTSamples {
			out[id] = res.signal.TTFTP50Ms
			continue
		}
		need[id] = res.windowMinutes
	}
	if len(need) == 0 {
		return out, nil
	}
	for _, minutes := range verdictWindows(cfg.JudgeWindowMinutes) {
		if len(need) == 0 {
			break
		}
		var batchIDs []int64
		for id, curWin := range need {
			if minutes > curWin {
				batchIDs = append(batchIDs, id)
			}
		}
		if len(batchIDs) == 0 {
			continue
		}
		sort.Slice(batchIDs, func(i, j int) bool { return batchIDs[i] < batchIDs[j] })
		window := time.Duration(minutes) * time.Minute
		start := now.Add(-window)
		sigs, err := s.d.Source.Fetch(ctx, batchIDs, start, now, window)
		if err != nil {
			return nil, err
		}
		for _, id := range batchIDs {
			sig := sigs[id][start.Unix()]
			if sig.TTFTP50Ms != nil && sig.TTFTSamples >= minDisplayTTFTSamples {
				out[id] = sig.TTFTP50Ms
				delete(need, id)
			}
		}
	}
	return out, nil
}

// ComputeGroupCacheRate 计算分组展示缓存命中率（默认起步窗口 1h）。
func ComputeGroupCacheRate(w GroupCacheWindows) *float64 {
	return ComputeGroupCacheRateForWindow(w, 60)
}

// ComputeGroupCacheRateForWindow 计算分组展示缓存命中率：
//   - 窗口下限对齐当前健康分判定窗口 max(1h, minWindowMinutes)，按 1h -> 6h -> 24h 顺延；
//   - 排除当前与 24h 基线中 cache_read_tokens 均为 0 的不可缓存模型；
//   - 要求有效输入 token >= 10,000，且（当数据源带有请求计数时）可缓存模型成功请求数 >= 10，
//     防止单笔大上下文首轮冷启动建缓存请求（cache_creation > 10k, cache_read = 0）在低频时段击穿 token 门槛误显 0%。
func ComputeGroupCacheRateForWindow(w GroupCacheWindows, minWindowMinutes int) *float64 {
	if minWindowMinutes < 60 {
		minWindowMinutes = 60
	}
	hasReqCounts := groupCacheHasRequests(w)
	type candidate struct {
		minutes int
		stats   map[string]ModelTokenStats
	}
	candidates := []candidate{
		{minutes: 60, stats: w.W1h},
		{minutes: 360, stats: w.W6h},
		{minutes: 1440, stats: w.W24h},
	}
	for _, cand := range candidates {
		if cand.minutes < minWindowMinutes {
			continue
		}
		var validRead, validTotal, validReqs int64
		for m, curStats := range cand.stats {
			if m == "" {
				continue
			}
			baseStats := w.W24h[m]
			if curStats.CacheReadTokens == 0 && baseStats.CacheReadTokens == 0 {
				continue
			}
			validRead += curStats.CacheReadTokens
			validTotal += curStats.EffectiveInputTokens()
			validReqs += curStats.SuccessRequests
		}
		if validTotal < minCacheEffectiveTokens {
			continue
		}
		if hasReqCounts && validReqs < minCacheableRequests {
			continue
		}
		pct := math.Round(float64(validRead)*1000/float64(validTotal)) / 10
		return &pct
	}
	return nil
}

func groupCacheHasRequests(w GroupCacheWindows) bool {
	for _, m := range []map[string]ModelTokenStats{w.W1h, w.W6h, w.W24h} {
		for _, st := range m {
			if st.SuccessRequests > 0 {
				return true
			}
		}
	}
	return false
}

func pendingIDs(pending map[int64]bool) []int64 {
	ids := make([]int64, 0, len(pending))
	for id := range pending {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ─── 管理端 ──────────────────────────────────────────────────────────────

// AdminConfig 管理端读取的配置：编排已与分组目录合并，并附带分组原始信息
type AdminConfig struct {
	Config      Config      `json:"config"`
	Version     int64       `json:"version"`
	Groups      []GroupInfo `json:"groups"`
	NewGroupIDs []int64     `json:"new_group_ids"`
	// ErrorCategories 可选的忽略错误分类（与上游 V2 分类一致）
	ErrorCategories []string `json:"error_categories"`
}

func (s *Service) AdminConfig(ctx context.Context) (*AdminConfig, error) {
	cfg, ver, err := s.d.Config.Load(ctx)
	if err != nil {
		return nil, err
	}
	catalog, err := s.d.Catalog.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	merged := MergeLayout(cfg.Layout, catalog, cfg.AutoShowNewGroups)
	cfg.Layout = merged.Layout
	if catalog == nil {
		catalog = []GroupInfo{}
	}
	return &AdminConfig{Config: cfg, Version: ver, Groups: catalog, NewGroupIDs: merged.NewGroupIDs, ErrorCategories: ErrorCategories}, nil
}

// SaveConfig 校验后乐观锁保存，返回新版本号
func (s *Service) SaveConfig(ctx context.Context, cfg Config, expectVer int64) (int64, error) {
	if err := cfg.Validate(); err != nil {
		return 0, err
	}
	ver, err := s.d.Config.Save(ctx, cfg, expectVer)
	if err != nil {
		return 0, err
	}
	if s.d.OnSaved != nil {
		s.d.OnSaved()
	}
	return ver, nil
}

func (s *Service) invalidate() {
	if s.d.OnSaved != nil {
		s.d.OnSaved()
	}
}

func roundScore(v *float64) *float64 {
	if v == nil {
		return nil
	}
	r := float64(int64(*v + 0.5))
	return &r
}
