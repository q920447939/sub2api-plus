//go:build unit

package channelstatus

import (
	"context"
	"testing"
	"time"
)

// ─── acceptance fakes ────────────────────────────────────────────────────

type accConfigStore struct{ cfg Config }

func (s *accConfigStore) Load(context.Context) (Config, int64, error) { return s.cfg, 1, nil }
func (s *accConfigStore) Save(context.Context, Config, int64) (int64, error) {
	return 2, nil
}

type accCatalog []GroupInfo

func (c accCatalog) ListGroups(context.Context) ([]GroupInfo, error) { return c, nil }

type accWindowSource struct {
	byWin map[time.Duration]map[int64]Signal
}

func (s *accWindowSource) Fetch(_ context.Context, ids []int64, start, end time.Time, _ time.Duration) (map[int64]map[int64]Signal, error) {
	out := map[int64]map[int64]Signal{}
	win := end.Sub(start)
	m := s.byWin[win]
	if m == nil {
		return out, nil
	}
	for _, id := range ids {
		if sig, ok := m[id]; ok {
			out[id] = map[int64]Signal{start.Unix(): sig}
		}
	}
	return out, nil
}

type accCacheReader struct {
	data map[int64]GroupCacheWindows
}

func (r *accCacheReader) FetchGroupCacheWindows(_ context.Context, ids []int64, _ time.Time) (map[int64]GroupCacheWindows, error) {
	out := make(map[int64]GroupCacheWindows, len(ids))
	for _, id := range ids {
		if w, ok := r.data[id]; ok {
			out[id] = w
		}
	}
	return out, nil
}

type accFallbackJudge struct {
	verdicts map[int64]Verdict
}

func (j *accFallbackJudge) Judge(_ context.Context, _ Config, lacking map[int64]int64) map[int64]Verdict {
	out := map[int64]Verdict{}
	for id := range lacking {
		if v, ok := j.verdicts[id]; ok {
			out[id] = v
		}
	}
	return out
}

type accInnerSignal map[int64]map[int64]Signal

func (f accInnerSignal) Fetch(context.Context, []int64, time.Time, time.Time, time.Duration) (map[int64]map[int64]Signal, error) {
	out := make(map[int64]map[int64]Signal, len(f))
	for g, bm := range f {
		cp := make(map[int64]Signal, len(bm))
		for b, s := range bm {
			cp[b] = s
		}
		out[g] = cp
	}
	return out, nil
}

type accDetailedCounter struct {
	data map[int64]map[int64]ExcludedCounts
}

func (c accDetailedCounter) Count(context.Context, []int64, time.Time, time.Time, time.Duration) (map[int64]map[int64]int64, error) {
	return nil, nil
}

func (c accDetailedCounter) CountDetailed(context.Context, []int64, time.Time, time.Time, time.Duration, []string) (map[int64]map[int64]ExcludedCounts, error) {
	return c.data, nil
}

func accInt64Ptr(v int64) *int64 { return &v }

func accBaseConfig(groups ...GroupLayout) Config {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.AutoShowNewGroups = false
	cfg.JudgeWindowMinutes = 15
	cfg.Layout = []PlatformLayout{{
		Platform: "anthropic",
		Visible:  true,
		Groups:   groups,
	}}
	return cfg
}

// ─── R1: TTFT 线性插值与自适应窗口 ──────────────────────────────────────

func TestAcceptance_R1_HistPercentile(t *testing.T) {
	cases := []struct {
		name      string
		hist      map[int64]int64
		wantNil   bool
		wantVal   int64
		wantTotal int64
	}{
		{
			name:      "sparse fixed buckets interpolate linearly instead of upper bound",
			hist:      map[int64]int64{1000: 3, 3000: 3, 5000: 4},
			wantVal:   2667, // N=10, target=5, bucket [2000,3000] prev=3 C=3 -> 2000 + 1000*(2/3)
			wantTotal: 10,
		},
		{
			name:      "first bucket [0, 50] interpolates from 0",
			hist:      map[int64]int64{50: 10},
			wantVal:   25,
			wantTotal: 10,
		},
		{
			name:      "prev == 0.5*N stops at exact upper bound of lower bucket",
			hist:      map[int64]int64{1000: 5, 3000: 5},
			wantVal:   1000,
			wantTotal: 10,
		},
		{
			name:      "zero-count bucket skipped safely without div-by-zero",
			hist:      map[int64]int64{1000: 3, 2000: 0, 3000: 3, 5000: 4},
			wantVal:   2667,
			wantTotal: 10,
		},
		{
			name:      "overflow bucket 2147483647 clamps to 600000ms (10m) not days",
			hist:      map[int64]int64{2147483647: 10},
			wantVal:   600000,
			wantTotal: 10,
		},
		{
			name:    "empty histogram returns nil",
			hist:    map[int64]int64{},
			wantNil: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, total := histPercentile(tc.hist, 0.5)
			if tc.wantNil {
				if got != nil || total != 0 {
					t.Fatalf("got (%v, %d), want (nil, 0)", got, total)
				}
				return
			}
			if got == nil || *got != tc.wantVal || total != tc.wantTotal {
				t.Fatalf("got (%v, %d), want (%d, %d)", got, total, tc.wantVal, tc.wantTotal)
			}
		})
	}
}

func TestAcceptance_R1_DisplayTTFTAdaptiveFallback(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	cfg := accBaseConfig(
		GroupLayout{GroupID: 1, Visible: true},
		GroupLayout{GroupID: 2, Visible: true},
		GroupLayout{GroupID: 3, Visible: true},
		GroupLayout{GroupID: 4, Visible: true},
		GroupLayout{GroupID: 5, Visible: true},
	)
	src := &accWindowSource{
		byWin: map[time.Duration]map[int64]Signal{
			15 * time.Minute: {
				1: {Requests: 60, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 9}, // <10 -> fallback 1h
				2: {Requests: 60, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 5},
				3: {Requests: 60, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 2},
				4: {Requests: 60, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 4},
				5: {Requests: 5, Errors: 0, TTFTP50Ms: accInt64Ptr(100), TTFTSamples: 5}, // insufficient requests -> probe
			},
			time.Hour: {
				1: {Requests: 120, Errors: 0, TTFTP50Ms: accInt64Ptr(1450), TTFTSamples: 12},
				2: {Requests: 100, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 9}, // <10 -> fallback 6h
				3: {Requests: 100, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 4},
				4: {Requests: 100, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 6},
				5: {Requests: 10, Errors: 0, TTFTP50Ms: accInt64Ptr(150), TTFTSamples: 10},
			},
			6 * time.Hour: {
				2: {Requests: 200, Errors: 0, TTFTP50Ms: accInt64Ptr(2200), TTFTSamples: 10},
				3: {Requests: 200, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 9}, // <10 -> fallback 24h
				4: {Requests: 200, Errors: 0, TTFTP50Ms: accInt64Ptr(9999), TTFTSamples: 8},
				5: {Requests: 15, Errors: 0, TTFTP50Ms: accInt64Ptr(200), TTFTSamples: 15},
			},
			24 * time.Hour: {
				3: {Requests: 300, Errors: 0, TTFTP50Ms: accInt64Ptr(3100), TTFTSamples: 15},
				4: {Requests: 300, Errors: 0, TTFTP50Ms: accInt64Ptr(4000), TTFTSamples: 9}, // still <10 -> nil
				5: {Requests: 20, Errors: 0, TTFTP50Ms: accInt64Ptr(250), TTFTSamples: 20},
			},
		},
	}
	probeScore := 100.0
	svc := NewService(Deps{
		Config: &accConfigStore{cfg: cfg},
		Catalog: accCatalog{
			{ID: 1, Name: "G1", Platform: "anthropic"},
			{ID: 2, Name: "G2", Platform: "anthropic"},
			{ID: 3, Name: "G3", Platform: "anthropic"},
			{ID: 4, Name: "G4", Platform: "anthropic"},
			{ID: 5, Name: "G5-Probe", Platform: "anthropic"},
		},
		Source:   src,
		Fallback: &accFallbackJudge{verdicts: map[int64]Verdict{5: {Status: StatusUp, Score: &probeScore}}},
		Location: time.UTC,
		Now:      func() time.Time { return now },
	})

	snap, err := svc.Snapshot(context.Background(), "hour")
	if err != nil {
		t.Fatal(err)
	}
	groups := snap.Platforms[0].Groups
	byID := map[int64]GroupView{}
	for _, g := range groups {
		byID[g.GroupID] = g
	}

	if byID[1].WindowMinutes != 15 || byID[1].TTFTP50Ms == nil || *byID[1].TTFTP50Ms != 1450 {
		t.Fatalf("G1: want WindowMinutes=15 TTFT=1450, got %+v", byID[1])
	}
	if byID[2].TTFTP50Ms == nil || *byID[2].TTFTP50Ms != 2200 {
		t.Fatalf("G2: want TTFT=2200 (from 6h), got %+v", byID[2].TTFTP50Ms)
	}
	if byID[3].TTFTP50Ms == nil || *byID[3].TTFTP50Ms != 3100 {
		t.Fatalf("G3: want TTFT=3100 (from 24h), got %+v", byID[3].TTFTP50Ms)
	}
	if byID[4].TTFTP50Ms != nil {
		t.Fatalf("G4: want nil when 24h has <10 samples, got %d", *byID[4].TTFTP50Ms)
	}
	if byID[5].WindowMinutes != 0 || byID[5].TTFTP50Ms != nil {
		t.Fatalf("G5 probe verdict: want WindowMinutes=0 and TTFT=nil, got %+v", byID[5])
	}
}

// ─── R1: 缓存率口径、窗口顺延、真实 0% vs null、不影响健康分 ─────────────

func TestAcceptance_R1_CacheRateSnapshotAndInvariance(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	cfg := accBaseConfig(
		GroupLayout{GroupID: 1, Visible: true}, // uncacheable excluded + token weighted
		GroupLayout{GroupID: 2, Visible: true}, // 1h <10k -> falls back to 6h
		GroupLayout{GroupID: 3, Visible: true}, // true 0% (24h had cache read > 0, 1h has >=10k effective and 0 read)
		GroupLayout{GroupID: 4, Visible: true}, // null (no cacheable model even in 24h)
		GroupLayout{GroupID: 5, Visible: true}, // null (<10k effective even in 24h)
		GroupLayout{GroupID: 6, Visible: true}, // probe verdict (window_minutes == 0) -> null
	)
	passive := &accWindowSource{
		byWin: map[time.Duration]map[int64]Signal{
			15 * time.Minute: {
				1: {Requests: 100, Errors: 2, TTFTP50Ms: accInt64Ptr(1500), TTFTSamples: 50},
				2: {Requests: 100, Errors: 2, TTFTP50Ms: accInt64Ptr(1500), TTFTSamples: 50},
				3: {Requests: 100, Errors: 2, TTFTP50Ms: accInt64Ptr(1500), TTFTSamples: 50},
				4: {Requests: 100, Errors: 2, TTFTP50Ms: accInt64Ptr(1500), TTFTSamples: 50},
				5: {Requests: 100, Errors: 2, TTFTP50Ms: accInt64Ptr(1500), TTFTSamples: 50},
				6: {Requests: 5, Errors: 0},
			},
		},
	}
	probeScore := 100.0
	cacheData := map[int64]GroupCacheWindows{
		1: {
			W1h: map[string]ModelTokenStats{
				// uncacheable model (0 read in 1h and 24h): MUST be excluded despite large input
				"tts-1": {InputTokens: 200000, CacheReadTokens: 0},
				// cacheable A: 75_000 / 100_000 = 75%
				"claude-sonnet": {InputTokens: 15000, CacheCreationTokens: 10000, CacheReadTokens: 75000},
				// cacheable B: 5_000 / 20_000 = 25% -> token-weighted total = 80_000 / 120_000 = 66.7%
				"claude-haiku": {InputTokens: 15000, CacheReadTokens: 5000},
			},
			W24h: map[string]ModelTokenStats{
				"tts-1":         {InputTokens: 500000, CacheReadTokens: 0},
				"claude-sonnet": {InputTokens: 15000, CacheCreationTokens: 10000, CacheReadTokens: 75000},
				"claude-haiku":  {InputTokens: 15000, CacheReadTokens: 5000},
			},
		},
		2: {
			W1h: map[string]ModelTokenStats{
				"claude-sonnet": {InputTokens: 4999, CacheReadTokens: 5000}, // 9999 < 10000 -> fallback
			},
			W6h: map[string]ModelTokenStats{
				"claude-sonnet": {InputTokens: 5000, CacheReadTokens: 5000}, // 10000 -> 50.0%
			},
			W24h: map[string]ModelTokenStats{
				"claude-sonnet": {InputTokens: 10000, CacheReadTokens: 10000},
			},
		},
		3: {
			W1h: map[string]ModelTokenStats{
				"claude-sonnet": {InputTokens: 10000, CacheReadTokens: 0}, // 24h had hits -> true 0.0%
			},
			W24h: map[string]ModelTokenStats{
				"claude-sonnet": {InputTokens: 20000, CacheReadTokens: 5000},
			},
		},
		4: {
			W1h:  map[string]ModelTokenStats{"gpt-4o-audio": {InputTokens: 50000, CacheReadTokens: 0}},
			W6h:  map[string]ModelTokenStats{"gpt-4o-audio": {InputTokens: 50000, CacheReadTokens: 0}},
			W24h: map[string]ModelTokenStats{"gpt-4o-audio": {InputTokens: 100000, CacheReadTokens: 0}},
		},
		5: {
			W1h:  map[string]ModelTokenStats{"claude-sonnet": {InputTokens: 2000, CacheReadTokens: 1000}},
			W6h:  map[string]ModelTokenStats{"claude-sonnet": {InputTokens: 4000, CacheReadTokens: 2000}},
			W24h: map[string]ModelTokenStats{"claude-sonnet": {InputTokens: 6000, CacheReadTokens: 3999}}, // 9999 < 10000
		},
		6: {
			W1h:  map[string]ModelTokenStats{"claude-sonnet": {InputTokens: 10000, CacheReadTokens: 90000}},
			W24h: map[string]ModelTokenStats{"claude-sonnet": {InputTokens: 10000, CacheReadTokens: 90000}},
		},
	}

	svc := NewService(Deps{
		Config: &accConfigStore{cfg: cfg},
		Catalog: accCatalog{
			{ID: 1, Name: "G1", Platform: "anthropic"},
			{ID: 2, Name: "G2", Platform: "anthropic"},
			{ID: 3, Name: "G3", Platform: "anthropic"},
			{ID: 4, Name: "G4", Platform: "anthropic"},
			{ID: 5, Name: "G5", Platform: "anthropic"},
			{ID: 6, Name: "G6", Platform: "anthropic"},
		},
		Source:      passive,
		CacheReader: &accCacheReader{data: cacheData},
		Fallback:    &accFallbackJudge{verdicts: map[int64]Verdict{6: {Status: StatusUp, Score: &probeScore}}},
		Location:    time.UTC,
		Now:         func() time.Time { return now },
	})

	snap, err := svc.Snapshot(context.Background(), "hour")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]GroupView{}
	for _, g := range snap.Platforms[0].Groups {
		byID[g.GroupID] = g
	}

	if byID[1].CacheRate == nil || *byID[1].CacheRate != 66.7 {
		t.Fatalf("G1 cache_rate: want 66.7, got %v", byID[1].CacheRate)
	}
	if byID[2].CacheRate == nil || *byID[2].CacheRate != 50.0 {
		t.Fatalf("G2 cache_rate: want 50.0 (from 6h), got %v", byID[2].CacheRate)
	}
	if byID[3].CacheRate == nil || *byID[3].CacheRate != 0.0 {
		t.Fatalf("G3 cache_rate: want true 0.0, got %v", byID[3].CacheRate)
	}
	if byID[4].CacheRate != nil {
		t.Fatalf("G4 cache_rate: want nil for uncacheable model, got %v", *byID[4].CacheRate)
	}
	if byID[5].CacheRate != nil {
		t.Fatalf("G5 cache_rate: want nil for <10000 effective tokens, got %v", *byID[5].CacheRate)
	}
	if byID[6].WindowMinutes != 0 || byID[6].CacheRate != nil {
		t.Fatalf("G6 probe: want WindowMinutes=0 and cache_rate=nil, got %+v", byID[6])
	}

	// Score & Status invariance across 0%, 66.7%, nil cache rates (same signal on G1..G5)
	wantScore := *byID[1].Score
	wantStatus := byID[1].Status
	for _, id := range []int64{2, 3, 4, 5} {
		if byID[id].Status != wantStatus || byID[id].Score == nil || *byID[id].Score != wantScore {
			t.Fatalf("G%d score/status mutated by cache rate: got (%s, %v), want (%s, %v)", id, byID[id].Status, byID[id].Score, wantStatus, wantScore)
		}
	}

	// Also verify swapping G3 to 95% does not alter Score/Status
	cacheData[3] = GroupCacheWindows{
		W1h:  map[string]ModelTokenStats{"claude-sonnet": {InputTokens: 5000, CacheReadTokens: 95000}},
		W24h: map[string]ModelTokenStats{"claude-sonnet": {InputTokens: 5000, CacheReadTokens: 95000}},
	}
	snap2, err := svc.Snapshot(context.Background(), "hour")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range snap2.Platforms[0].Groups {
		if g.GroupID == 3 {
			if g.CacheRate == nil || *g.CacheRate != 95.0 {
				t.Fatalf("G3 updated cache_rate: want 95.0, got %v", g.CacheRate)
			}
			if g.Status != wantStatus || g.Score == nil || *g.Score != wantScore {
				t.Fatalf("G3 score/status changed with 95%% cache rate: got (%s, %v), want (%s, %v)", g.Status, g.Score, wantStatus, wantScore)
			}
		}
	}
}

// ─── R3: 健康分链路修复（插值TTFT、深度思考保护、防双重扣除、告警线封顶） ──

func TestAcceptance_R3_HealthScoreChain(t *testing.T) {
	r := DefaultRules()
	scorer := DefaultScorer{}
	clf := ThresholdClassifier{}

	t.Run("interpolated TTFT avoids upper-bound over-penalization", func(t *testing.T) {
		p50Interp, total := histPercentile(map[int64]int64{3000: 4, 5000: 6}, 0.5)
		if p50Interp == nil || *p50Interp != 3333 || total != 10 {
			t.Fatalf("want (3333, 10), got (%v, %d)", p50Interp, total)
		}
		upperBound := int64(5000)
		sInterp := scorer.Score(Signal{Requests: 100, Errors: 0, TTFTP50Ms: p50Interp, TTFTSamples: 100}, r)
		sUpper := scorer.Score(Signal{Requests: 100, Errors: 0, TTFTP50Ms: &upperBound, TTFTSamples: 100}, r)
		if sInterp == nil || sUpper == nil || *sInterp <= *sUpper {
			t.Fatalf("interpolated TTFT score (%v) should exceed upper-bound score (%v)", sInterp, sUpper)
		}
	})

	t.Run("deep thinking low error rate protected at UpMin, custom high warning_error_rate does not lift failing error rate", func(t *testing.T) {
		slow := int64(15000)
		sZeroErr := scorer.Score(Signal{Requests: 100, Errors: 0, TTFTP50Ms: &slow, TTFTSamples: 100}, r)
		if sZeroErr == nil || *sZeroErr < r.UpMin || clf.Classify(sZeroErr, r) != StatusUp {
			t.Fatalf("0%% error + 15000ms TTFT should stay Up (>= %.1f), got %v", r.UpMin, sZeroErr)
		}
		sLowErr := scorer.Score(Signal{Requests: 100, Errors: 2, TTFTP50Ms: &slow, TTFTSamples: 100}, r)
		if sLowErr == nil || *sLowErr < r.UpMin || clf.Classify(sLowErr, r) != StatusUp {
			t.Fatalf("2%% error + 15000ms TTFT should stay Up (>= %.1f), got %v", r.UpMin, sLowErr)
		}

		// Custom high warning_error_rate: 15% errRate gives errorRateScore=25, vBest=(0.75*25+0.25*100)=43.75 < UpMin=80 -> must NOT be lifted!
		custom := r
		custom.WarningErrorRate = 0.20
		custom.CriticalErrorRate = 0.20
		sFailingErr := scorer.Score(Signal{Requests: 100, Errors: 15, TTFTP50Ms: &slow, TTFTSamples: 100}, custom)
		if sFailingErr == nil || *sFailingErr >= custom.UpMin || clf.Classify(sFailingErr, custom) == StatusUp {
			t.Fatalf("failing error rate under custom high warning_error_rate must not lift to Up, got %v", sFailingErr)
		}
	})

	t.Run("errRate >= warning_error_rate drops below UpMin into StatusWarn even with fast TTFT", func(t *testing.T) {
		fast := int64(500)
		s := scorer.Score(Signal{Requests: 100, Errors: 5, TTFTP50Ms: &fast, TTFTSamples: 100}, r)
		if s == nil || *s >= r.UpMin || clf.Classify(s, r) != StatusWarn {
			t.Fatalf("5%% error (>= warning_error_rate=0.05) + 500ms TTFT should be StatusWarn (< %.1f), got %v (%s)", r.UpMin, s, clf.Classify(s, r))
		}
	})

	t.Run("PassiveSource IgnoredCategories + ExclusionSource DetailedExcludedCounter avoids double deduction", func(t *testing.T) {
		now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
		win := 15 * time.Minute
		start := now.Add(-win)
		// Raw: R_raw=100, E_raw=30, I=10 (already subtracted by PassiveSource => Requests=100, Errors=20).
		// User-side exclusions: U=12, Overlap with IgnoredCategories: O=7.
		// Expected final: Requests = 100 - 12 = 88; Errors = 30 - (10 + 12 - 7) = 15.
		inner := accInnerSignal{
			1: {start.Unix(): Signal{Requests: 100, Errors: 20, TTFTP50Ms: accInt64Ptr(1200), TTFTSamples: 50}},
		}
		exSrc := NewExclusionSource(
			inner,
			accDetailedCounter{data: map[int64]map[int64]ExcludedCounts{
				1: {start.Unix(): {Total: 12, IgnoredOverlap: 7}},
			}},
			func(context.Context) bool { return true },
		).WithIgnored(func(context.Context) []string { return []string{"content_policy"} })

		cfg := accBaseConfig(GroupLayout{GroupID: 1, Visible: true})
		svc := NewService(Deps{
			Config:   &accConfigStore{cfg: cfg},
			Catalog:  accCatalog{{ID: 1, Name: "G1", Platform: "anthropic"}},
			Source:   exSrc,
			Location: time.UTC,
			Now:      func() time.Time { return now },
		})

		snap, err := svc.Snapshot(context.Background(), "hour")
		if err != nil {
			t.Fatal(err)
		}
		g := snap.Platforms[0].Groups[0]
		if g.Requests != 88 {
			t.Fatalf("Requests: want 88, got %d", g.Requests)
		}
		// errRate = 15/88 = 0.17045 >= warning_error_rate (0.05):
		// errorRateScore = 100*(1 - 0.17045/0.20) = 14.77, ttftScore = 100 => 0.75*14.77 + 0.25*100 = 36.08 -> rounds to 36 (StatusDown).
		// (If double deducted, Errors would be 8 => errRate=9.09% => score=66 StatusWarn!)
		if g.Score == nil || *g.Score != 36 || g.Status != StatusDown {
			t.Fatalf("want exact non-double-deducted score=36 StatusDown, got score=%v status=%s", g.Score, g.Status)
		}
	})
}

func TestAcceptance_R1_CacheRateColdStartAndWindowAlignment(t *testing.T) {
	now := time.Date(2026, 12, 14, 11, 7, 0, 0, time.UTC)
	cfg := accBaseConfig(
		GroupLayout{GroupID: 15, Visible: true}, // 复现线上「满血cc」：健康分顺延至 6h，且 1h 仅 7 次请求 + 单笔 36k 首轮建缓存
		GroupLayout{GroupID: 16, Visible: true}, // 健康分在 15m，但可缓存模型在 1h 仅 1 次 36k 首轮建缓存 -> 顺延 6h
		GroupLayout{GroupID: 17, Visible: true}, // 1h 可缓存模型请求 >= 10 且有效 token >= 10k，命中真掉零 -> 仍返回 0.0%
		GroupLayout{GroupID: 18, Visible: true}, // 24h 可缓存模型总请求仍 < 10 -> 返回 nil 不虚报
	)
	passive := &accWindowSource{
		byWin: map[time.Duration]map[int64]Signal{
			15 * time.Minute: {
				15: {Requests: 3, Errors: 0},
				16: {Requests: 80, Errors: 0, TTFTP50Ms: accInt64Ptr(1200), TTFTSamples: 40},
				17: {Requests: 80, Errors: 0, TTFTP50Ms: accInt64Ptr(1200), TTFTSamples: 40},
				18: {Requests: 80, Errors: 0, TTFTP50Ms: accInt64Ptr(1200), TTFTSamples: 40},
			},
			time.Hour: {
				15: {Requests: 12, Errors: 0}, // < MinSample(50) -> 健康分继续向 6h 顺延
			},
			6 * time.Hour: {
				15: {Requests: 103, Errors: 0, TTFTP50Ms: accInt64Ptr(2400), TTFTSamples: 60},
			},
		},
	}
	cacheData := map[int64]GroupCacheWindows{
		15: {
			W1h: map[string]ModelTokenStats{
				"claude-opus-5-5":   {SuccessRequests: 6, InputTokens: 1214, CacheCreationTokens: 36319, CacheReadTokens: 0},
				"claude-sonnet-5-5": {SuccessRequests: 1, InputTokens: 426, CacheReadTokens: 0},
				"claude-fable-5-2":  {SuccessRequests: 5, InputTokens: 449, CacheCreationTokens: 168536, CacheReadTokens: 0},
			},
			W6h: map[string]ModelTokenStats{
				"claude-opus-5-5":   {SuccessRequests: 59, InputTokens: 19150, CacheCreationTokens: 474308, CacheReadTokens: 7495185},
				"claude-sonnet-5-5": {SuccessRequests: 9, InputTokens: 13850, CacheCreationTokens: 239509, CacheReadTokens: 1488909},
				"claude-fable-5-2":  {SuccessRequests: 8, InputTokens: 1498, CacheCreationTokens: 168536, CacheReadTokens: 0},
			},
			W24h: map[string]ModelTokenStats{
				"claude-opus-5-5":   {SuccessRequests: 75, InputTokens: 25431, CacheCreationTokens: 530000, CacheReadTokens: 7495185},
				"claude-sonnet-5-5": {SuccessRequests: 19, InputTokens: 19016, CacheCreationTokens: 239509, CacheReadTokens: 1488909},
				"claude-fable-5-2":  {SuccessRequests: 25, InputTokens: 8269, CacheCreationTokens: 168536, CacheReadTokens: 0},
			},
		},
		16: {
			W1h: map[string]ModelTokenStats{
				"claude-opus-5-5":  {SuccessRequests: 1, InputTokens: 100, CacheCreationTokens: 40000, CacheReadTokens: 0},
				"claude-fable-5-2": {SuccessRequests: 79, InputTokens: 80000, CacheReadTokens: 0},
			},
			W6h: map[string]ModelTokenStats{
				"claude-opus-5-5":  {SuccessRequests: 25, InputTokens: 10000, CacheCreationTokens: 40000, CacheReadTokens: 150000}, // 150k / 200k = 75.0%
				"claude-fable-5-2": {SuccessRequests: 200, InputTokens: 200000, CacheReadTokens: 0},
			},
			W24h: map[string]ModelTokenStats{
				"claude-opus-5-5":  {SuccessRequests: 50, InputTokens: 20000, CacheCreationTokens: 40000, CacheReadTokens: 240000},
				"claude-fable-5-2": {SuccessRequests: 500, InputTokens: 500000, CacheReadTokens: 0},
			},
		},
		17: {
			W1h: map[string]ModelTokenStats{
				"claude-opus-5-5": {SuccessRequests: 12, InputTokens: 20000, CacheCreationTokens: 10000, CacheReadTokens: 0}, // >=10 reqs & >=10k tok -> 真 0.0%
			},
			W24h: map[string]ModelTokenStats{
				"claude-opus-5-5": {SuccessRequests: 60, InputTokens: 50000, CacheCreationTokens: 20000, CacheReadTokens: 200000},
			},
		},
		18: {
			W1h:  map[string]ModelTokenStats{"claude-opus-5-5": {SuccessRequests: 2, InputTokens: 5000, CacheCreationTokens: 30000, CacheReadTokens: 0}},
			W6h:  map[string]ModelTokenStats{"claude-opus-5-5": {SuccessRequests: 4, InputTokens: 5000, CacheCreationTokens: 30000, CacheReadTokens: 5000}},
			W24h: map[string]ModelTokenStats{"claude-opus-5-5": {SuccessRequests: 6, InputTokens: 5000, CacheCreationTokens: 30000, CacheReadTokens: 15000}},
		},
	}

	svc := NewService(Deps{
		Config: &accConfigStore{cfg: cfg},
		Catalog: accCatalog{
			{ID: 15, Name: "满血cc", Platform: "anthropic"},
			{ID: 16, Name: "冷启动顺延组", Platform: "anthropic"},
			{ID: 17, Name: "真掉零组", Platform: "anthropic"},
			{ID: 18, Name: "全天低频组", Platform: "anthropic"},
		},
		Source:      passive,
		CacheReader: &accCacheReader{data: cacheData},
		Location:    time.UTC,
		Now:         func() time.Time { return now },
	})

	snap, err := svc.Snapshot(context.Background(), "hour")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]GroupView{}
	for _, g := range snap.Platforms[0].Groups {
		byID[g.GroupID] = g
	}

	if byID[15].WindowMinutes != 360 || byID[15].CacheRate == nil || *byID[15].CacheRate != 92.3 {
		t.Fatalf("G15 满血cc: want WindowMinutes=360 and 6h CacheRate=92.3%% (not 1h cold-start 0%%), got win=%d cache=%v",
			byID[15].WindowMinutes, byID[15].CacheRate)
	}
	if byID[16].WindowMinutes != 15 || byID[16].CacheRate == nil || *byID[16].CacheRate != 75.0 {
		t.Fatalf("G16: want 1h single cold-start request to relax to 6h CacheRate=75.0%%, got win=%d cache=%v",
			byID[16].WindowMinutes, byID[16].CacheRate)
	}
	if byID[17].CacheRate == nil || *byID[17].CacheRate != 0.0 {
		t.Fatalf("G17: want genuine 0.0%% when >=10 cacheable requests in 1h all miss, got %v", byID[17].CacheRate)
	}
	if byID[18].CacheRate != nil {
		t.Fatalf("G18: want nil when even 24h has <10 cacheable requests, got %v", *byID[18].CacheRate)
	}
}
