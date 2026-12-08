//go:build unit

package channelstatus

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// ─── fakes ───────────────────────────────────────────────────────────────

type fakeStore struct {
	cfg Config
	ver int64
}

func (f *fakeStore) Load(context.Context) (Config, int64, error) { return f.cfg, f.ver, nil }
func (f *fakeStore) Save(_ context.Context, c Config, v int64) (int64, error) {
	if v != f.ver {
		return 0, ErrVersionMismatch
	}
	f.cfg, f.ver = c, f.ver+1
	return f.ver, nil
}

type fakeCatalog []GroupInfo

func (f fakeCatalog) ListGroups(context.Context) ([]GroupInfo, error) { return f, nil }

// fakeSource 对任意窗口：current 窗口（bucket < 1h）返回 cur，历史返回 hist
type fakeSource struct {
	cur   map[int64]Signal
	hist  map[int64]Signal // 只放在最后一格
	calls int32
}

func (f *fakeSource) Fetch(_ context.Context, ids []int64, start, end time.Time, bucket time.Duration) (map[int64]map[int64]Signal, error) {
	atomic.AddInt32(&f.calls, 1)
	out := map[int64]map[int64]Signal{}
	if end.Sub(start) <= 24*time.Hour { // 当前窗口（15m/1h/6h/24h）：只回 cur
		for _, id := range ids {
			if s, ok := f.cur[id]; ok {
				out[id] = map[int64]Signal{start.Unix(): s}
			}
		}
		return out, nil
	}
	for _, id := range ids { // 历史条：只回最后一格
		if s, ok := f.hist[id]; ok {
			out[id] = map[int64]Signal{end.Add(-bucket).Unix(): s}
		}
	}
	return out, nil
}

type fakeJudge struct{ got map[int64]int64 }

func (f *fakeJudge) Judge(_ context.Context, _ Config, lacking map[int64]int64) map[int64]Verdict {
	f.got = lacking
	s := 100.0
	return map[int64]Verdict{2: {Status: StatusUp, Score: &s}}
}

var testNow = time.Date(2026, 11, 4, 10, 30, 15, 0, time.UTC)

func newTestService(cfg Config, src SignalSource, judge FallbackJudge) *Service {
	return NewService(Deps{
		Config: &fakeStore{cfg: cfg, ver: 1},
		Catalog: fakeCatalog{
			{ID: 1, Name: "Claude Max", Platform: "anthropic"},
			{ID: 2, Name: "Claude 特惠", Platform: "anthropic"},
			{ID: 3, Name: "GPT", Platform: "openai", RateMultiplier: 0.08},
		},
		Source:   src,
		Fallback: judge,
		Location: time.UTC,
		Now:      func() time.Time { return testNow },
	})
}

// ─── tests ───────────────────────────────────────────────────────────────

func TestSnapshot_DisabledReturnsErr(t *testing.T) {
	svc := newTestService(DefaultConfig(), &fakeSource{}, nil)
	if _, err := svc.Snapshot(context.Background(), "hour"); err != ErrDisabled {
		t.Fatalf("want ErrDisabled, got %v", err)
	}
}

func TestSnapshot_LayoutOrderVisibilityAndStatus(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.AutoShowNewGroups = false
	// OpenAI 排在 Claude 前；分组 2 排在 1 前；分组 1 隐藏
	cfg.Layout = []PlatformLayout{
		{Platform: "openai", Visible: true, Groups: []GroupLayout{{GroupID: 3, Visible: true, DisplayName: "GPT 官方", Subtitle: "Responses"}}},
		{Platform: "anthropic", Visible: true, TabName: "Claude 系列", Groups: []GroupLayout{{GroupID: 2, Visible: true}, {GroupID: 1, Visible: false}}},
	}
	src := &fakeSource{
		cur:  map[int64]Signal{3: {Requests: 100, Errors: 30}}, // 错误率 30% → 0 分 → 异常
		hist: map[int64]Signal{2: {Requests: 100}},             // 分组 2 只有历史最后一格有数据
	}
	snap, err := newTestService(cfg, src, nil).Snapshot(context.Background(), "day")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Platforms) != 2 || snap.Platforms[0].Platform != "openai" || snap.Platforms[1].Name != "Claude 系列" {
		t.Fatalf("平台顺序/名称不对: %+v", snap.Platforms)
	}
	gpt := snap.Platforms[0].Groups[0]
	if gpt.Name != "GPT 官方" || gpt.Subtitle != "Responses" || gpt.RateMultiplier != 0.08 || gpt.Status != StatusDown || gpt.Score == nil || *gpt.Score != 0 {
		t.Fatalf("GPT 行不对: %+v", gpt)
	}
	claude := snap.Platforms[1].Groups
	if len(claude) != 1 || claude[0].GroupID != 2 || claude[0].Name != "Claude 特惠" {
		t.Fatalf("隐藏分组不应展示，展示名为空应回退原名: %+v", claude)
	}
	if claude[0].Status != StatusUnknown || claude[0].Score != nil {
		t.Fatalf("当前窗口无流量应为暂无数据: %+v", claude[0])
	}
	h := claude[0].History
	if len(h) != 30 || h[29].Status != StatusUp || h[0].Status != StatusUnknown {
		t.Fatalf("历史条不对: len=%d last=%s first=%s", len(h), h[29].Status, h[0].Status)
	}
}

func TestSnapshot_NewGroupFollowsAutoShow(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.AutoShowNewGroups = true
	snap, err := newTestService(cfg, &fakeSource{}, nil).Snapshot(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Granularity != GranHour || len(snap.Platforms) != 2 || len(snap.Platforms[0].Groups) != 2 {
		t.Fatalf("自动展示新分组失败: %+v", snap)
	}
}

func TestSnapshot_FallbackOnlyForLackingGroups(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.AutoShowNewGroups = true
	judge := &fakeJudge{}
	src := &fakeSource{cur: map[int64]Signal{1: {Requests: 100}}}
	snap, err := newTestService(cfg, src, judge).Snapshot(context.Background(), "hour")
	if err != nil {
		t.Fatal(err)
	}
	if _, has1 := judge.got[1]; len(judge.got) != 2 || has1 {
		t.Fatalf("兜底只应收到样本不足的分组，got %v", judge.got)
	}
	if g := snap.Platforms[0].Groups[1]; g.GroupID != 2 || g.Status != StatusUp {
		t.Fatalf("兜底结论应计入当前状态: %+v", g)
	}
	if g := snap.Platforms[1].Groups[0]; g.Status != StatusUnknown {
		t.Fatalf("兜底无结论应为暂无数据: %+v", g)
	}
}

func TestSaveConfig_ValidatesAndCallsHook(t *testing.T) {
	var saved bool
	store := &fakeStore{cfg: DefaultConfig(), ver: 1}
	svc := NewService(Deps{Config: store, Catalog: fakeCatalog{}, Source: &fakeSource{}, OnSaved: func() { saved = true }})

	bad := DefaultConfig()
	bad.Rules.IgnoredCategories = []string{"nope"}
	if _, err := svc.SaveConfig(context.Background(), bad, 1); err == nil {
		t.Fatal("未知错误分类应校验失败")
	}
	if _, err := svc.SaveConfig(context.Background(), DefaultConfig(), 9); err != ErrVersionMismatch {
		t.Fatalf("版本冲突应报错, got %v", err)
	}
	if v, err := svc.SaveConfig(context.Background(), DefaultConfig(), 1); err != nil || v != 2 || !saved {
		t.Fatalf("保存失败 v=%d err=%v saved=%v", v, err, saved)
	}
}

func TestMergeLayout_DropsDeletedAndKeepsMovedGroup(t *testing.T) {
	saved := []PlatformLayout{
		{Platform: "openai", Visible: true, Groups: []GroupLayout{{GroupID: 1, Visible: true}, {GroupID: 99, Visible: true}}},
	}
	cat := []GroupInfo{{ID: 1, Platform: "anthropic"}, {ID: 2, Platform: "anthropic"}}
	m := MergeLayout(saved, cat, false)
	if len(m.Layout) != 2 || len(m.Layout[0].Groups) != 1 || m.Layout[0].Groups[0].GroupID != 1 {
		t.Fatalf("被移动的分组应留在 openai 下、已删除分组应剔除: %+v", m.Layout)
	}
	if m.Layout[1].Platform != "anthropic" || m.Layout[1].Groups[0].Visible || len(m.NewGroupIDs) != 1 || m.NewGroupIDs[0] != 2 {
		t.Fatalf("新分组应追加并默认隐藏: %+v %v", m.Layout, m.NewGroupIDs)
	}
}

func TestBuildTimeline(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 11, 4, 10, 30, 0, 0, loc) // 周三
	cases := []struct {
		g         Granularity
		lastStart time.Time
		count     int
	}{
		{GranHour, time.Date(2026, 11, 4, 10, 0, 0, 0, loc), 48},
		{GranDay, time.Date(2026, 11, 4, 0, 0, 0, 0, loc), 30},
		{GranWeek, time.Date(2026, 11, 2, 0, 0, 0, 0, loc), 12},
	}
	for _, c := range cases {
		tl := BuildTimeline(c.g, now, loc)
		if tl.Count != c.count || !tl.BucketStart(c.count-1).Equal(c.lastStart) || !tl.End.Equal(c.lastStart.Add(tl.Bucket)) {
			t.Errorf("%s: start=%v last=%v end=%v", c.g, tl.Start, tl.BucketStart(c.count-1), tl.End)
		}
	}
}

func TestCachedSource_HitsAndInvalidates(t *testing.T) {
	inner := &fakeSource{}
	c := NewCachedSource(inner, time.Minute)
	ctx := context.Background()
	start := testNow.Add(-time.Hour)
	for i := 0; i < 3; i++ {
		_, _ = c.Fetch(ctx, []int64{2, 1}, start, testNow, time.Hour)
	}
	_, _ = c.Fetch(ctx, []int64{1, 2}, start, testNow, time.Hour) // 顺序不同也命中
	if inner.calls != 1 {
		t.Fatalf("应只查询 1 次, got %d", inner.calls)
	}
	c.Invalidate()
	_, _ = c.Fetch(ctx, []int64{1, 2}, start, testNow, time.Hour)
	if inner.calls != 2 {
		t.Fatalf("失效后应重新查询, got %d", inner.calls)
	}
}

func TestHistPercentile(t *testing.T) {
	p, n := histPercentile(map[int64]int64{1000: 3, 3000: 3, 5000: 4}, 0.5)
	if p == nil || *p != 3000 || n != 10 {
		t.Fatalf("p50 want 3000/10, got %v/%d", p, n)
	}
	if p, n := histPercentile(nil, 0.5); p != nil || n != 0 {
		t.Fatal("空直方图应返回 nil")
	}
}

// ─── 历史条三态 / 覆盖缺失 ───────────────────────────────────────────────

type staticSource struct {
	// map[groupID]map[桶起点 unix]Signal
	sigs map[int64]map[int64]Signal
}

func (f *staticSource) Fetch(_ context.Context, ids []int64, start, end time.Time, bucket time.Duration) (map[int64]map[int64]Signal, error) {
	out := map[int64]map[int64]Signal{}
	for _, id := range ids {
		if m, ok := f.sigs[id]; ok {
			out[id] = m
		}
	}
	return out, nil
}

type fakeCoverage struct {
	t       *time.Time
	covered map[int64]bool
	trusted bool
}

func (f fakeCoverage) DataThrough(context.Context) (*time.Time, error) { return f.t, nil }

func (f fakeCoverage) CoveredBuckets(context.Context, time.Time, time.Time, time.Duration) (map[int64]bool, error) {
	if !f.trusted {
		return nil, nil
	}
	return f.covered, nil
}

func TestSnapshot_BucketKindsAndCoverage(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Layout = []PlatformLayout{{Platform: "anthropic", Visible: true, Groups: []GroupLayout{{GroupID: 1, Visible: true}}}}
	tl := BuildTimeline(GranHour, testNow, time.UTC)
	through := tl.BucketStart(5)
	// 前 5 格有聚合数据，之后整段没有；最后一格是进行中的当前周期
	covered := map[int64]bool{}
	for i := 0; i < 5; i++ {
		covered[tl.BucketStart(i).Unix()] = true
	}
	src := &staticSource{sigs: map[int64]map[int64]Signal{
		1: {
			tl.BucketStart(0).Unix(): {Requests: 100},
			tl.BucketStart(1).Unix(): {Requests: 3}, // 低于 HistoryMinSample=10
		},
	}}
	svc := NewService(Deps{
		Config:   &fakeStore{cfg: cfg, ver: 1},
		Catalog:  fakeCatalog{{ID: 1, Name: "Claude Max", Platform: "anthropic"}},
		Source:   src,
		Coverage: fakeCoverage{t: &through, covered: covered, trusted: true},
		Location: time.UTC,
		Now:      func() time.Time { return testNow },
	})
	snap, err := svc.Snapshot(context.Background(), "hour")
	if err != nil {
		t.Fatal(err)
	}
	if snap.DataThrough == nil || !snap.DataThrough.Equal(through) {
		t.Fatalf("应带出数据覆盖时间: %v", snap.DataThrough)
	}
	hist := snap.Platforms[0].Groups[0].History
	cases := []struct {
		i    int
		kind BucketKind
		req  int64
	}{
		{0, BucketJudged, 100},
		{1, BucketLowSample, 3},
		{2, BucketNoTraffic, 0},
		{4, BucketNoTraffic, 0},
		{5, BucketMissing, 0},
		{30, BucketMissing, 0},
		{47, BucketNoTraffic, 0}, // 进行中的当前周期不判缺失
	}
	for _, c := range cases {
		if hist[c.i].Kind != c.kind || hist[c.i].Requests != c.req {
			t.Errorf("桶 %d 应为 %s/%d, got %s/%d", c.i, c.kind, c.req, hist[c.i].Kind, hist[c.i].Requests)
		}
	}
	if hist[0].Status != StatusUp || hist[1].Score != nil {
		t.Errorf("已评分/未评分状态不对: %+v %+v", hist[0], hist[1])
	}
}

// 聚合器只补「最近 10 分钟」和向历史回填，中间断档不会向前追赶，水位却照样推进到当前。
// 所以中间的空洞必须靠表内实际行数识别，不能信水位。
func TestSnapshot_HoleInsideCoverageMarkedMissing(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Layout = []PlatformLayout{{Platform: "anthropic", Visible: true, Groups: []GroupLayout{{GroupID: 1, Visible: true}}}}
	tl := BuildTimeline(GranHour, testNow, time.UTC)
	now := testNow.Truncate(time.Minute)
	covered := map[int64]bool{}
	for i := 0; i < tl.Count; i++ {
		if i >= 10 && i <= 33 { // 中间 24 小时整段没有数据
			continue
		}
		covered[tl.BucketStart(i).Unix()] = true
	}
	svc := NewService(Deps{
		Config:   &fakeStore{cfg: cfg, ver: 1},
		Catalog:  fakeCatalog{{ID: 1, Name: "Claude Max", Platform: "anthropic"}},
		Source:   &staticSource{sigs: map[int64]map[int64]Signal{}},
		Coverage: fakeCoverage{t: &now, covered: covered, trusted: true},
		Location: time.UTC,
		Now:      func() time.Time { return testNow },
	})
	snap, err := svc.Snapshot(context.Background(), "hour")
	if err != nil {
		t.Fatal(err)
	}
	if snap.DataThrough == nil || !snap.DataThrough.Equal(now) {
		t.Fatalf("水位应是当前时间: %v", snap.DataThrough)
	}
	hist := snap.Platforms[0].Groups[0].History
	if hist[9].Kind != BucketNoTraffic {
		t.Errorf("空洞之前应是「无请求」, got %s", hist[9].Kind)
	}
	for _, i := range []int{10, 20, 33} {
		if hist[i].Kind != BucketMissing {
			t.Errorf("桶 %d 应标「数据缺失」, got %s", i, hist[i].Kind)
		}
	}
	if hist[34].Kind != BucketNoTraffic {
		t.Errorf("空洞之后应是「无请求」, got %s", hist[34].Kind)
	}
}

// ─── 低流量自动放宽窗口 ─────────────────────────────────────────────────

type windowSource struct {
	byMinutes map[int]Signal
	calls     []int
}

func (f *windowSource) Fetch(_ context.Context, ids []int64, start, end time.Time, bucket time.Duration) (map[int64]map[int64]Signal, error) {
	out := map[int64]map[int64]Signal{}
	m := int(bucket / time.Minute)
	f.calls = append(f.calls, m)
	sig, ok := f.byMinutes[m]
	if !ok {
		return out, nil
	}
	out[1] = map[int64]Signal{start.Unix(): sig}
	return out, nil
}

func TestSnapshot_CurrentWindowExtendsForLowTraffic(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.JudgeWindowMinutes = 15
	cfg.Rules.MinSample = 10 // 与生产配置一致
	cfg.Layout = []PlatformLayout{{Platform: "anthropic", Visible: true, Groups: []GroupLayout{{GroupID: 1, Visible: true}}}}
	// 15 分钟、1 小时样本都不够（低于 MinSample=10），6 小时窗口有 20 次请求
	src := &windowSource{byMinutes: map[int]Signal{
		15:  {Requests: 2},
		60:  {Requests: 5},
		360: {Requests: 20},
	}}
	svc := NewService(Deps{
		Config:   &fakeStore{cfg: cfg, ver: 1},
		Catalog:  fakeCatalog{{ID: 1, Name: "Claude Max", Platform: "anthropic"}},
		Source:   src,
		Location: time.UTC,
		Now:      func() time.Time { return testNow },
	})
	snap, err := svc.Snapshot(context.Background(), "hour")
	if err != nil {
		t.Fatal(err)
	}
	g := snap.Platforms[0].Groups[0]
	if g.WindowMinutes != 360 || g.Requests != 20 || g.Status != StatusUp {
		t.Fatalf("应放宽到 6 小时窗口并判定正常: window=%d req=%d status=%s calls=%v", g.WindowMinutes, g.Requests, g.Status, src.calls)
	}
}

func TestVerdictWindows(t *testing.T) {
	if got := verdictWindows(15); len(got) != 4 || got[0] != 15 || got[3] != 1440 {
		t.Fatalf("15 分钟起点: %v", got)
	}
	if got := verdictWindows(60); len(got) != 3 || got[0] != 60 {
		t.Fatalf("1 小时起点应去重: %v", got)
	}
}
