//go:build unit

package opshub

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func fptr(v float64) *float64 { return &v }
func i64ptr(v int64) *int64   { return &v }
func iptr(v int) *int         { return &v }

// ─── fakes ───────────────────────────────────────────────────────────────

type fakeOpsReader struct {
	ov  *service.OpsDashboardOverview
	err error
}

func (f fakeOpsReader) GetDashboardOverview(_ context.Context, _ *service.OpsDashboardFilter) (*service.OpsDashboardOverview, error) {
	return f.ov, f.err
}

type fakeChannelReader struct {
	snap *channelstatus.ActiveVerdictsSnapshot
	err  error
	got  int
}

func (f *fakeChannelReader) AllActiveVerdicts(_ context.Context, windowMinutes int) (*channelstatus.ActiveVerdictsSnapshot, error) {
	f.got = windowMinutes
	return f.snap, f.err
}

type fakeDispatchReader struct {
	ov     *dispatch.Overview
	ovErr  error
	board  *dispatch.Board
	bdErr  error
	dh     *dispatch.DetectHealthView
	dhErr  error
	gotWin int
}

func (f *fakeDispatchReader) Overview(_ context.Context, windowSec int) (*dispatch.Overview, error) {
	f.gotWin = windowSec
	return f.ov, f.ovErr
}

func (f *fakeDispatchReader) Board(_ context.Context, _ dispatch.Gran) (*dispatch.Board, error) {
	return f.board, f.bdErr
}

func (f *fakeDispatchReader) DetectHealth(_ context.Context) (*dispatch.DetectHealthView, error) {
	return f.dh, f.dhErr
}

type fakeBillingReader struct {
	sums    map[int64]dispatch.BillingSummary
	sumsErr error
	rates   map[int64]dispatch.AccountRatePair
	rateErr error
}

func (f fakeBillingReader) Summaries(_ context.Context) (map[int64]dispatch.BillingSummary, error) {
	return f.sums, f.sumsErr
}

func (f fakeBillingReader) AccountRatesAll(_ context.Context) (map[int64]dispatch.AccountRatePair, error) {
	return f.rates, f.rateErr
}

type fakeDailyStore struct {
	usage   map[int64]AccountDailyUsage
	uErr    error
	fail    map[int64]int64
	fErr    error
	avoid   map[int64]int
	aErr    error
	billing map[int64][]BillingDeltaReading
	bErr    error

	gotFrom time.Time
	gotTo   time.Time
}

func (f *fakeDailyStore) AccountDailyUsage(_ context.Context, from, to time.Time) (map[int64]AccountDailyUsage, error) {
	f.gotFrom, f.gotTo = from, to
	return f.usage, f.uErr
}

func (f *fakeDailyStore) AccountDailyFailures(_ context.Context, _, _ time.Time) (map[int64]int64, error) {
	return f.fail, f.fErr
}

func (f *fakeDailyStore) AccountDailyGuardAvoids(_ context.Context, _, _ time.Time) (map[int64]int, error) {
	return f.avoid, f.aErr
}

func (f *fakeDailyStore) AccountDailyBillingReadings(_ context.Context, _, _ time.Time) (map[int64][]BillingDeltaReading, error) {
	return f.billing, f.bErr
}

// channelstatus fakes for AllActiveVerdicts real-service test
type csConfigStore struct{ cfg channelstatus.Config }

func (s csConfigStore) Load(context.Context) (channelstatus.Config, int64, error) {
	return s.cfg, 1, nil
}
func (s csConfigStore) Save(context.Context, channelstatus.Config, int64) (int64, error) {
	return 1, nil
}

type csCatalog []channelstatus.GroupInfo

func (c csCatalog) ListGroups(context.Context) ([]channelstatus.GroupInfo, error) { return c, nil }

type csSource struct{ cur map[int64]channelstatus.Signal }

func (s csSource) Fetch(_ context.Context, ids []int64, start, _ time.Time, _ time.Duration) (map[int64]map[int64]channelstatus.Signal, error) {
	out := map[int64]map[int64]channelstatus.Signal{}
	for _, id := range ids {
		if sig, ok := s.cur[id]; ok {
			out[id] = map[int64]channelstatus.Signal{start.Unix(): sig}
		}
	}
	return out, nil
}

type csSpyJudge struct{ called bool }

func (j *csSpyJudge) Judge(_ context.Context, _ channelstatus.Config, _ map[int64]int64) map[int64]channelstatus.Verdict {
	j.called = true
	s := 99.0
	return map[int64]channelstatus.Verdict{2: {Status: channelstatus.StatusUp, Score: &s}}
}

// ─── tests ───────────────────────────────────────────────────────────────

func TestReadOnlyAuth_FailClosedCIDRAndToken(t *testing.T) {
	r := gin.New()
	r.GET("/disabled", ReadOnlyAuth("", nil), func(c *gin.Context) { c.Status(http.StatusOK) })

	cidrs, err := ParseAllowedCIDRs("10.0.0.0/8, 100.64.0.1")
	if err != nil {
		t.Fatalf("ParseAllowedCIDRs: %v", err)
	}
	r.GET("/guarded", ReadOnlyAuth("secret-token-123", cidrs), func(c *gin.Context) { c.Status(http.StatusOK) })

	// 1. Empty token -> 503 OPSHUB_DISABLED (fail-closed even if caller supplies Authorization)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/disabled", nil)
	req.Header.Set("Authorization", "Bearer anything")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "OPSHUB_DISABLED") {
		t.Fatalf("expected 503 OPSHUB_DISABLED, got %d %s", w.Code, w.Body.String())
	}

	// 2. Disallowed IP -> 403 IP_NOT_ALLOWED
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/guarded", nil)
	req.RemoteAddr = "203.0.113.10:12345"
	req.Header.Set("Authorization", "Bearer secret-token-123")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "IP_NOT_ALLOWED") {
		t.Fatalf("expected 403 IP_NOT_ALLOWED, got %d %s", w.Code, w.Body.String())
	}

	// 3. Allowed IP, missing Bearer -> 401 UNAUTHORIZED
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/guarded", nil)
	req.RemoteAddr = "10.1.2.3:4567"
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "UNAUTHORIZED") {
		t.Fatalf("expected 401 UNAUTHORIZED, got %d %s", w.Code, w.Body.String())
	}

	// 4. Allowed IP, wrong token -> 401 INVALID_TOKEN
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/guarded", nil)
	req.RemoteAddr = "100.64.0.1:4567"
	req.Header.Set("Authorization", "Bearer wrong-token")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "INVALID_TOKEN") {
		t.Fatalf("expected 401 INVALID_TOKEN, got %d %s", w.Code, w.Body.String())
	}

	// 5. Allowed IP, valid token -> 200 OK
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/guarded", nil)
	req.RemoteAddr = "100.64.0.1:4567"
	req.Header.Set("Authorization", "Bearer secret-token-123")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d %s", w.Code, w.Body.String())
	}
}

func TestRegister_RouteMountingAndInvalidCIDRFailsClosed(t *testing.T) {
	t.Setenv("OPSHUB_READ_TOKEN", "valid-token")
	t.Setenv("OPSHUB_ALLOWED_CIDRS", "not-a-cidr")

	eng := gin.New()
	v1 := eng.Group("/api/v1")
	Register(v1, nil, nil, nil, nil)

	// Invalid CIDR config must fail-closed with 503 OPSHUB_DISABLED.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plus/ops-hub/snapshot", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	eng.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "OPSHUB_DISABLED") {
		t.Fatalf("expected fail-closed 503 for invalid CIDR, got %d %s", w.Code, w.Body.String())
	}

	// Valid env mounts only GET /api/v1/plus/ops-hub/snapshot directly on v1.
	t.Setenv("OPSHUB_ALLOWED_CIDRS", "")
	eng2 := gin.New()
	v1b := eng2.Group("/api/v1")
	Register(v1b, nil, nil, nil, nil)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/plus/ops-hub/snapshot", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	eng2.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/v1/plus/ops-hub/snapshot, got %d %s", w.Code, w.Body.String())
	}

	// Non-GET methods must not exist.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/plus/ops-hub/snapshot", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	eng2.ServeHTTP(w, req)
	if w.Code == http.StatusOK {
		t.Fatalf("POST must not succeed on read-only endpoint")
	}

	// Not mounted under /api/v1/admin or /api/v1/plus/admin.
	for _, p := range []string{"/api/v1/admin/ops-hub/snapshot", "/api/v1/plus/admin/ops-hub/snapshot"} {
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("Authorization", "Bearer valid-token")
		eng2.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for %s, got %d", p, w.Code)
		}
	}
}

func TestSnapshot_NilGuardsAndOpsDisabledDegradation(t *testing.T) {
	fixedNow := time.Date(2026, 12, 14, 17, 30, 0, 0, time.UTC)

	t.Run("all dependencies nil", func(t *testing.T) {
		h := NewHandler(Deps{Now: func() time.Time { return fixedNow }})
		eng := gin.New()
		eng.GET("/snapshot", h.Snapshot)

		w := httptest.NewRecorder()
		eng.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/snapshot", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d %s", w.Code, w.Body.String())
		}
		var env struct {
			Code int          `json:"code"`
			Data SnapshotData `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Code != 0 {
			t.Fatalf("code=%d, want 0", env.Code)
		}
		d := env.Data
		if d.Site.OpsMonitoringEnabled || d.ChannelStatusAvailable || d.DispatchAvailable {
			t.Fatalf("expected all availability flags false: %+v", d)
		}
		if d.Groups == nil || d.Accounts == nil || d.Incidents == nil || d.Site.JobHeartbeats == nil {
			t.Fatalf("expected non-nil empty slices: %+v", d)
		}
		if d.DetectHealth != nil {
			t.Fatalf("expected detect_health nil when dispatch nil")
		}
	})

	t.Run("ops monitoring disabled still serves channelstatus and dispatch", func(t *testing.T) {
		cs := &fakeChannelReader{
			snap: &channelstatus.ActiveVerdictsSnapshot{
				MinSample: 50,
				Groups: []channelstatus.ActiveGroupVerdict{
					{GroupID: 12, Name: "claude-vip", Platform: "anthropic", RateMultiplier: 1.0, Status: channelstatus.StatusUp, Score: fptr(97), WindowMinutes: 15, Requests: 200},
				},
			},
		}
		disp := &fakeDispatchReader{
			ov: &dispatch.Overview{
				Groups: []dispatch.OverviewGroup{
					{ID: 12, ClientFailRate: 0.4, Serving: 3, Accounts: 4, BlockedAccounts: 1, Level: "good", Verdict: "运行正常"},
				},
			},
			board: &dispatch.Board{Accounts: []dispatch.AccountRow{}},
		}
		h := NewHandler(Deps{
			Ops:           fakeOpsReader{err: service.ErrOpsDisabled},
			ChannelStatus: cs,
			Dispatch:      disp,
			Now:           func() time.Time { return fixedNow },
		})
		eng := gin.New()
		eng.GET("/snapshot", h.Snapshot)

		w := httptest.NewRecorder()
		eng.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/snapshot?window=3600", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		var env struct {
			Data SnapshotData `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.WindowSec != 3600 || cs.got != 60 || disp.gotWin != 3600 {
			t.Fatalf("window propagation mismatch: data=%d cs=%d disp=%d", env.Data.WindowSec, cs.got, disp.gotWin)
		}
		if env.Data.Site.OpsMonitoringEnabled {
			t.Fatalf("expected ops_monitoring_enabled=false")
		}
		if !env.Data.ChannelStatusAvailable || !env.Data.DispatchAvailable {
			t.Fatalf("expected channelstatus and dispatch available")
		}
		if len(env.Data.Groups) != 1 || env.Data.Groups[0].GroupID != 12 || env.Data.Groups[0].DispatchLevel != "good" {
			t.Fatalf("unexpected groups: %+v", env.Data.Groups)
		}
	})
}

func TestChannelStatus_AllActiveVerdictsBypassesDisabledHiddenAndFallback(t *testing.T) {
	cfg := channelstatus.DefaultConfig()
	cfg.Enabled = false // Must be bypassed
	cfg.AutoShowNewGroups = false
	cfg.Layout = []channelstatus.PlatformLayout{
		{
			Platform: "anthropic",
			Visible:  false, // Must be bypassed
			Groups: []channelstatus.GroupLayout{
				{GroupID: 1, Visible: true},
				{GroupID: 2, Visible: false}, // Must be bypassed
			},
		},
	}
	spy := &csSpyJudge{}
	svc := channelstatus.NewService(channelstatus.Deps{
		Config: csConfigStore{cfg: cfg},
		Catalog: csCatalog{
			{ID: 1, Name: "Visible Group", Platform: "anthropic", RateMultiplier: 1.0},
			{ID: 2, Name: "Hidden Low-Sample Group", Platform: "anthropic", RateMultiplier: 0.5},
		},
		Source: csSource{
			cur: map[int64]channelstatus.Signal{
				1: {Requests: 100, Errors: 0, TTFTP50Ms: i64ptr(450), TTFTSamples: 20},
				2: {Requests: 5, Errors: 0}, // Below MinSample=50 -> would normally trigger FallbackJudge
			},
		},
		Fallback: spy,
		Location: time.UTC,
		Now:      func() time.Time { return time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC) },
	})

	snap, err := svc.AllActiveVerdicts(context.Background(), 15)
	if err != nil {
		t.Fatalf("AllActiveVerdicts: %v", err)
	}
	if spy.called {
		t.Fatalf("FallbackJudge MUST NEVER be invoked by AllActiveVerdicts")
	}
	if len(snap.Groups) != 2 {
		t.Fatalf("expected 2 groups despite hidden layout, got %d", len(snap.Groups))
	}
	if snap.Groups[0].Status != channelstatus.StatusUp || snap.Groups[0].TTFTP50Ms == nil || *snap.Groups[0].TTFTP50Ms != 450 {
		t.Fatalf("unexpected group 1 verdict: %+v", snap.Groups[0])
	}
	if snap.Groups[1].Status != channelstatus.StatusUnknown {
		t.Fatalf("expected group 2 unknown without fallback probe, got %+v", snap.Groups[1])
	}
}

func TestSnapshot_DailyTier2SourceMathAndSensitiveFieldStripping(t *testing.T) {
	// 2026-12-14T17:30:00Z = 2026-12-15 01:30:00 Asia/Shanghai
	// Shanghai today 00:00 = 2026-12-14T16:00:00Z
	now := time.Date(2026, 12, 14, 17, 30, 0, 0, time.UTC)
	todayStartUTC := ShanghaiTodayStartUTC(now)
	wantStart := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
	if !todayStartUTC.Equal(wantStart) {
		t.Fatalf("ShanghaiTodayStartUTC(%v) = %v, want %v", now, todayStartUTC, wantStart)
	}
	// Just before Shanghai midnight (2026-12-14T15:59:59Z = 23:59:59+08) -> 2026-12-13T16:00:00Z
	prevDayStart := ShanghaiTodayStartUTC(time.Date(2026, 12, 14, 15, 59, 59, 0, time.UTC))
	if !prevDayStart.Equal(time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected prevDayStart: %v", prevDayStart)
	}

	canarySecret := "sk-canary-secret-api-key-9999"
	canaryEmail := "canary-secret-user@example.com"

	daily := &fakeDailyStore{
		usage: map[int64]AccountDailyUsage{
			45: {TodayOK: 1200, TodayOurCostUSD: 42.5},
			46: {TodayOK: 300, TodayOurCostUSD: 10.0},
		},
		fail: map[int64]int64{
			45: 7,
			46: 2,
		},
		avoid: map[int64]int{
			45: 3,
		},
		billing: map[int64][]BillingDeltaReading{
			// Account 45 (newapi): prior baseline 100 -> 108 (+8), failed skipped, 108 -> 114.5 (+6.5) => 14.5
			45: {
				{AccountID: 45, At: wantStart.Add(-30 * time.Minute), Kind: dispatch.BillingNewAPI, Status: dispatch.BillingOK, Used: fptr(100)},
				{AccountID: 45, At: wantStart.Add(15 * time.Minute), Kind: dispatch.BillingNewAPI, Status: dispatch.BillingOK, Used: fptr(108)},
				{AccountID: 45, At: wantStart.Add(30 * time.Minute), Kind: dispatch.BillingNewAPI, Status: dispatch.BillingFailed, Used: fptr(999)},
				{AccountID: 45, At: wantStart.Add(45 * time.Minute), Kind: dispatch.BillingNewAPI, Status: dispatch.BillingOK, Used: fptr(114.5)},
			},
			// Account 46 (sub2api): prior baseline reset across midnight (used=50->5, dropped), then 5->12 with used_total 560->567 (+7),
			// then pruned log jump (used=12->20, used_total=567->500, dropped), then 20->23 with used_total 500->503 (+3) => 10.0
			46: {
				{AccountID: 46, At: wantStart.Add(-10 * time.Minute), Kind: dispatch.BillingSub2API, Status: dispatch.BillingOK, Used: fptr(50), UsedTotal: fptr(550)},
				{AccountID: 46, At: wantStart.Add(10 * time.Minute), Kind: dispatch.BillingSub2API, Status: dispatch.BillingOK, Used: fptr(5), UsedTotal: fptr(560)},
				{AccountID: 46, At: wantStart.Add(20 * time.Minute), Kind: dispatch.BillingSub2API, Status: dispatch.BillingOK, Used: fptr(12), UsedTotal: fptr(567)},
				{AccountID: 46, At: wantStart.Add(30 * time.Minute), Kind: dispatch.BillingSub2API, Status: dispatch.BillingOK, Used: fptr(20), UsedTotal: fptr(500)},
				{AccountID: 46, At: wantStart.Add(40 * time.Minute), Kind: dispatch.BillingSub2API, Status: dispatch.BillingOK, Used: fptr(23), UsedTotal: fptr(503)},
			},
		},
	}

	h := NewHandler(Deps{
		Ops: fakeOpsReader{
			ov: &service.OpsDashboardOverview{
				HealthScore:       96,
				SLA:               99.5,
				SuccessCount:      1500,
				RequestCountTotal: 1510,
				RequestCountSLA:   1508,
			},
		},
		ChannelStatus: &fakeChannelReader{
			snap: &channelstatus.ActiveVerdictsSnapshot{MinSample: 50, Groups: []channelstatus.ActiveGroupVerdict{}},
		},
		Dispatch: &fakeDispatchReader{
			ov: &dispatch.Overview{
				Incidents: []dispatch.Incident{{
					IncidentKey: dispatch.IncidentKey{Type: "BALANCE_LOW", Scope: "account", Key: "45"},
					ID:          901, Version: 2, Platform: "anthropic", Status: "open", Priority: "P1", Result: "abnormal",
					FirstAt: now.Add(-2 * time.Hour), LastBadAt: now.Add(-5 * time.Minute), ObservedAt: now,
					Evidence: dispatch.IncidentEvidence{DayOK: 1200, DayFail: 7, Balance: fptr(3.5), GroupID: 12, Model: "claude-opus-5-5"},
					Members: []dispatch.IncidentMember{{
						AccountID: 45, Platform: "anthropic", Priority: "P1", Result: "abnormal", JoinedAt: now.Add(-2 * time.Hour),
						Evidence: dispatch.IncidentEvidence{Balance: fptr(3.5), Blocked: true},
					}},
				}},
				Names: dispatch.NameMap{Accounts: map[int64]string{45: "anth-01"}, Groups: map[int64]string{12: "vip"}},
			},
			board: &dispatch.Board{
				Accounts: []dispatch.AccountRow{
					{
						ID: 45, Name: "anth-01", Platform: "anthropic", Serving: true, Schedulable: true, AccountStatus: "active",
						Groups: []int64{12}, State: "normal", Needs: false,
						Cols:   dispatch.Cols{Score: iptr(98), Status: channelstatus.StatusUp, Hours: 6, N24: 1400, Failed: 5, ErrPct: fptr(0.4), TTFT: fptr(0.6), TPS: fptr(55.0), Cache: fptr(72.0)},
						WeekOK: 8000, WeekFail: 30,
					},
					{
						ID: 46, Name: "anth-02", Platform: "anthropic", Serving: true, Schedulable: true, AccountStatus: "active",
						Groups: []int64{12}, State: "reduced", Needs: true,
						Cols:   dispatch.Cols{Score: iptr(75), Status: channelstatus.StatusWarn, Hours: 6, N24: 400, Failed: 12},
						WeekOK: 2000, WeekFail: 50,
					},
				},
			},
			dh: &dispatch.DetectHealthView{
				Enabled: true, Queued: 1, Running: 2,
				Plans:    dispatch.DetectPlanHealth{Overdue: []dispatch.DetectPlanBrief{{ID: 1}}},
				Coverage: dispatch.DetectCoverage{Tested: 19, Total: 20},
				Runs24h:  500, Faults24h: 1, FaultRate: 0.002,
			},
		},
		Billing: fakeBillingReader{
			sums: map[int64]dispatch.BillingSummary{
				45: {AccountID: 45, Kind: dispatch.BillingNewAPI, Status: dispatch.BillingOK, Balance: fptr(142.85), Rate: fptr(0.0985), Low: true},
				46: {AccountID: 46, Kind: dispatch.BillingSub2API, Status: dispatch.BillingOK, Balance: fptr(80.0), Rate: fptr(0.25)},
			},
			rates: map[int64]dispatch.AccountRatePair{
				45: {DeclaredRate: fptr(0.1), AccountRate: fptr(0.1)},
				46: {DeclaredRate: fptr(0.2), AccountRate: fptr(0.25)},
			},
		},
		Daily: daily,
		Now:   func() time.Time { return now },
	})

	eng := gin.New()
	eng.GET("/snapshot", h.Snapshot)
	w := httptest.NewRecorder()
	eng.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/snapshot?window=invalid", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	rawJSON := w.Body.String()
	for _, forbidden := range []string{`"credentials"`, `"api_key"`, `"password"`, `"email"`, canarySecret, canaryEmail} {
		if strings.Contains(rawJSON, forbidden) {
			t.Fatalf("sensitive field/value %s leaked in response: %s", forbidden, rawJSON)
		}
	}

	var env struct {
		Data SnapshotData `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	d := env.Data
	if d.WindowSec != 900 {
		t.Fatalf("invalid window must default to 900, got %d", d.WindowSec)
	}
	if !daily.gotFrom.Equal(wantStart) || !daily.gotTo.Equal(now) {
		t.Fatalf("daily query window mismatch: [%v, %v), want [%v, %v)", daily.gotFrom, daily.gotTo, wantStart, now)
	}
	if d.DetectHealth == nil || d.DetectHealth.OverduePlansCount != 1 || d.DetectHealth.CoverageTested != 19 {
		t.Fatalf("unexpected detect_health: %+v", d.DetectHealth)
	}
	if len(d.Accounts) != 2 {
		t.Fatalf("expected 2 accounts, got %d", len(d.Accounts))
	}

	a45 := d.Accounts[0]
	if a45.TodayOK != 1200 || a45.TodayFail != 7 || a45.TodayGuardAvoidCount != 3 {
		t.Fatalf("unexpected account 45 daily counts: %+v", a45)
	}
	if a45.Cols.TTFTSec == nil || *a45.Cols.TTFTSec != 0.6 || a45.Cols.CachePct == nil || *a45.Cols.CachePct != 72.0 {
		t.Fatalf("unexpected account 45 cols mapping: %+v", a45.Cols)
	}
	if a45.Billing == nil || math.Abs(a45.Billing.TodayOurCostUSD-42.5) > 1e-6 || math.Abs(a45.Billing.TodayUpstreamUsedUSD-14.5) > 1e-6 {
		t.Fatalf("unexpected account 45 billing: %+v", a45.Billing)
	}
	if a45.Billing.DeclaredRate == nil || *a45.Billing.DeclaredRate != 0.1 || a45.Billing.AccountRate == nil || *a45.Billing.AccountRate != 0.1 {
		t.Fatalf("unexpected account 45 rates: %+v", a45.Billing)
	}

	a46 := d.Accounts[1]
	if a46.TodayOK != 300 || a46.TodayFail != 2 || a46.TodayGuardAvoidCount != 0 || !a46.NeedsAttention {
		t.Fatalf("unexpected account 46 daily counts: %+v", a46)
	}
	if a46.Billing == nil || math.Abs(a46.Billing.TodayOurCostUSD-10.0) > 1e-6 || math.Abs(a46.Billing.TodayUpstreamUsedUSD-10.0) > 1e-6 {
		t.Fatalf("unexpected account 46 billing (expected 7+3=10): %+v", a46.Billing)
	}
}

func TestDispatchAccountRatesAll_SQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer func() { _ = db.Close() }()

	repo := dispatch.NewRepository(db)
	rows := sqlmock.NewRows([]string{"id", "declared_rate", "account_rate"}).
		AddRow(int64(45), 0.12, 0.15).
		AddRow(int64(46), nil, 1.0)
	mock.ExpectQuery(`FROM accounts WHERE deleted_at IS NULL`).WillReturnRows(rows)

	got, err := repo.AccountRatesAll(context.Background())
	if err != nil {
		t.Fatalf("AccountRatesAll: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(got))
	}
	if got[45].DeclaredRate == nil || *got[45].DeclaredRate != 0.12 || got[45].AccountRate == nil || *got[45].AccountRate != 0.15 {
		t.Fatalf("unexpected rates for 45: %+v", got[45])
	}
	if got[46].DeclaredRate != nil || got[46].AccountRate == nil || *got[46].AccountRate != 1.0 {
		t.Fatalf("unexpected rates for 46: %+v", got[46])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sqlmock expectations: %v", err)
	}
}

func TestSQLDailyMetricsStore_Queries(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer func() { _ = db.Close() }()

	store := &SQLDailyMetricsStore{DB: db}
	from := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	ctx := context.Background()

	mock.ExpectQuery(`FROM usage_logs`).WithArgs(from, to).WillReturnRows(
		sqlmock.NewRows([]string{"account_id", "count", "sum"}).AddRow(int64(45), int64(50), 12.34),
	)
	u, err := store.AccountDailyUsage(ctx, from, to)
	if err != nil || u[45].TodayOK != 50 || math.Abs(u[45].TodayOurCostUSD-12.34) > 1e-6 {
		t.Fatalf("AccountDailyUsage: %+v err=%v", u, err)
	}

	mock.ExpectQuery(`FROM ops_error_logs o`).WithArgs(from, to).WillReturnRows(
		sqlmock.NewRows([]string{"account_id", "count"}).AddRow(int64(45), int64(3)),
	)
	f, err := store.AccountDailyFailures(ctx, from, to)
	if err != nil || f[45] != 3 {
		t.Fatalf("AccountDailyFailures: %+v err=%v", f, err)
	}

	mock.ExpectQuery(`FROM plus_dispatch_timeline`).WithArgs(from, to).WillReturnRows(
		sqlmock.NewRows([]string{"account_id", "count"}).AddRow(int64(45), 2),
	)
	av, err := store.AccountDailyGuardAvoids(ctx, from, to)
	if err != nil || av[45] != 2 {
		t.Fatalf("AccountDailyGuardAvoids: %+v err=%v", av, err)
	}

	mock.ExpectQuery(`FROM plus_dispatch_billing`).WithArgs(from, to).WillReturnRows(
		sqlmock.NewRows([]string{"account_id", "at", "kind", "status", "used", "used_total"}).
			AddRow(int64(45), from.Add(-time.Hour), "newapi", "ok", 10.0, nil).
			AddRow(int64(45), from.Add(time.Hour), "newapi", "ok", 15.5, nil),
	)
	br, err := store.AccountDailyBillingReadings(ctx, from, to)
	if err != nil || len(br[45]) != 2 || math.Abs(computeTodayUpstreamUsed(br[45], from)-5.5) > 1e-6 {
		t.Fatalf("AccountDailyBillingReadings: %+v err=%v", br, err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet sqlmock expectations: %v", err)
	}
}

func TestDispatchErrorsDegradeCleanly(t *testing.T) {
	h := NewHandler(Deps{
		Dispatch: &fakeDispatchReader{
			ovErr: errors.New("db down"),
			bdErr: errors.New("db down"),
			dhErr: errors.New("db down"),
		},
	})
	eng := gin.New()
	eng.GET("/snapshot", h.Snapshot)

	w := httptest.NewRecorder()
	eng.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/snapshot", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on dispatch failure, got %d", w.Code)
	}
	var env struct {
		Data SnapshotData `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Data.DispatchAvailable {
		t.Fatalf("expected dispatch_available=false")
	}
}
