package opshub

import (
	"context"
	"errors"
	"log"
	"math"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// OpsOverviewReader abstracts service.OpsService for unit testing.
type OpsOverviewReader interface {
	GetDashboardOverview(ctx context.Context, filter *service.OpsDashboardFilter) (*service.OpsDashboardOverview, error)
}

// ChannelVerdictsReader abstracts channelstatus.Service for unit testing.
type ChannelVerdictsReader interface {
	AllActiveVerdicts(ctx context.Context, windowMinutes int) (*channelstatus.ActiveVerdictsSnapshot, error)
}

// DispatchSnapshotReader abstracts dispatch.Service read methods for unit testing.
type DispatchSnapshotReader interface {
	Overview(ctx context.Context, windowSec int) (*dispatch.Overview, error)
	Board(ctx context.Context, g dispatch.Gran) (*dispatch.Board, error)
	DetectHealth(ctx context.Context) (*dispatch.DetectHealthView, error)
}

// DispatchBillingReader abstracts dispatch billing summaries and batch account rate lookups.
type DispatchBillingReader interface {
	Summaries(ctx context.Context) (map[int64]dispatch.BillingSummary, error)
	AccountRatesAll(ctx context.Context) (map[int64]dispatch.AccountRatePair, error)
}

// Deps holds read-only dependencies for Handler. Any component may be nil for graceful degradation.
type Deps struct {
	Ops           OpsOverviewReader
	ChannelStatus ChannelVerdictsReader
	Dispatch      DispatchSnapshotReader
	Billing       DispatchBillingReader
	Daily         DailyMetricsStore
	Now           func() time.Time
}

// Handler serves the read-only Ops Hub snapshot endpoint.
type Handler struct {
	d Deps
}

// NewHandler creates a Handler with optional dependencies.
func NewHandler(d Deps) *Handler {
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Handler{d: d}
}

func normalizeWindowSec(raw string) int {
	switch raw {
	case "3600":
		return 3600
	case "86400":
		return 86400
	default:
		return 900
	}
}

// Snapshot handles GET /api/v1/plus/ops-hub/snapshot?window=900|3600|86400.
func (h *Handler) Snapshot(c *gin.Context) {
	ctx := c.Request.Context()
	now := h.d.Now().UTC()
	win := normalizeWindowSec(c.Query("window"))

	out := SnapshotData{
		SchemaVersion: "1.0",
		GeneratedAt:   now,
		WindowSec:     win,
		Site: SiteSnapshot{
			JobHeartbeats: []*service.OpsJobHeartbeat{},
		},
		Groups:   []GroupSnapshot{},
		Accounts: []AccountSnapshot{},
		Todos:    []dispatch.TodoItem{},
	}

	// 1. Site-level ops overview (nil-safe & monitoring-disabled degradation).
	if h.d.Ops != nil {
		ov, err := h.d.Ops.GetDashboardOverview(ctx, &service.OpsDashboardFilter{
			StartTime: now.Add(-time.Duration(win) * time.Second),
			EndTime:   now,
			QueryMode: service.OpsQueryModeAuto,
		})
		if err != nil {
			if !errors.Is(err, service.ErrOpsDisabled) {
				log.Printf("[plus.opshub] ops dashboard overview: %v", err)
			}
		} else if ov != nil {
			out.Site.OpsMonitoringEnabled = true
			out.Site.HealthScore = ov.HealthScore
			out.Site.SLAPct = ov.SLA
			out.Site.ErrorRatePct = ov.ErrorRate
			out.Site.UpstreamErrorRatePct = ov.UpstreamErrorRate
			out.Site.Upstream429Count = ov.Upstream429Count
			out.Site.Upstream529Count = ov.Upstream529Count
			out.Site.SuccessCount = ov.SuccessCount
			out.Site.RequestCountTotal = ov.RequestCountTotal
			out.Site.RequestCountSLA = ov.RequestCountSLA
			out.Site.TokenConsumed = ov.TokenConsumed
			out.Site.QPS = ov.QPS
			out.Site.TPS = ov.TPS
			out.Site.DurationMs = ov.Duration
			out.Site.TTFTMs = ov.TTFT
			out.Site.SystemMetrics = ov.SystemMetrics
			if ov.JobHeartbeats != nil {
				out.Site.JobHeartbeats = ov.JobHeartbeats
			}
		}
	}

	// 2. Channel status active verdicts (bypasses cfg.Enabled & layout.Visible, zero writes).
	var csSnap *channelstatus.ActiveVerdictsSnapshot
	if h.d.ChannelStatus != nil {
		snap, err := h.d.ChannelStatus.AllActiveVerdicts(ctx, win/60)
		if err != nil {
			log.Printf("[plus.opshub] channelstatus AllActiveVerdicts: %v", err)
		} else if snap != nil {
			out.ChannelStatusAvailable = true
			out.Site.ChannelDataThrough = snap.DataThrough
			csSnap = snap
		}
	}

	// 3. Dispatch overview, board, billing summaries/rates, detect health.
	var (
		dispOv    *dispatch.Overview
		dispBoard *dispatch.Board
	)
	if h.d.Dispatch != nil {
		if ov, err := h.d.Dispatch.Overview(ctx, win); err != nil {
			log.Printf("[plus.opshub] dispatch Overview: %v", err)
		} else if ov != nil {
			dispOv = ov
			asOf := ov.AsOf.UTC()
			out.DispatchAsOf = &asOf
			out.SnoozedTodoCount = ov.Snoozed
			if len(ov.Platforms) > 0 {
				out.Platforms = ov.Platforms
			}
		}
		if board, err := h.d.Dispatch.Board(ctx, dispatch.GranHour); err != nil {
			log.Printf("[plus.opshub] dispatch Board: %v", err)
		} else {
			dispBoard = board
		}
		if dh, err := h.d.Dispatch.DetectHealth(ctx); err != nil {
			log.Printf("[plus.opshub] dispatch DetectHealth: %v", err)
		} else if dh != nil {
			out.DetectHealth = &DetectHealthSnapshot{
				Enabled:           dh.Enabled,
				Queued:            dh.Queued,
				Running:           dh.Running,
				OldestWaitSeconds: dh.OldestWaitSec,
				OverduePlansCount: len(dh.Plans.Overdue),
				CoverageTested:    dh.Coverage.Tested,
				CoverageTotal:     dh.Coverage.Total,
				Runs24h:           dh.Runs24h,
				Faults24h:         dh.Faults24h,
				FaultRate24h:      dh.FaultRate,
			}
		}
		out.DispatchAvailable = dispOv != nil || dispBoard != nil
	}

	// Build merged groups list when channelstatus is available.
	if csSnap != nil {
		dispGroupByID := make(map[int64]dispatch.OverviewGroup)
		if dispOv != nil {
			for _, g := range dispOv.Groups {
				dispGroupByID[g.ID] = g
			}
		}
		groups := make([]GroupSnapshot, 0, len(csSnap.Groups))
		for _, v := range csSnap.Groups {
			gs := GroupSnapshot{
				GroupID:        v.GroupID,
				Name:           v.Name,
				Platform:       v.Platform,
				RateMultiplier: v.RateMultiplier,
				Status:         v.Status,
				Score:          v.Score,
				MinSample:      csSnap.MinSample,
				WindowMinutes:  v.WindowMinutes,
				Requests:       v.Requests,
				CacheRatePct:   v.CacheRate,
				TTFTP50Ms:      v.TTFTP50Ms,
				DeadModels:     []string{},
			}
			if dg, ok := dispGroupByID[v.GroupID]; ok {
				sla := round2(100.0 - dg.ClientFailRate)
				failRate := round2(dg.ClientFailRate)
				gs.SLAPct = &sla
				gs.ClientTotal = dg.ClientTotal
				gs.ClientFailRate = &failRate
				gs.Strategy = dg.Strategy
				gs.CacheDeltaPP = dg.CacheDelta
				gs.TPS = dg.TPS
				gs.ServingAccounts = dg.Serving
				gs.TotalAccounts = dg.Accounts
				gs.BlockedAccounts = dg.BlockedAccounts
				gs.ZeroAccounts = dg.ZeroAccounts
				gs.DeadLanes = dg.DeadLanes
				if dg.DeadModels != nil {
					gs.DeadModels = dg.DeadModels
				}
				gs.GuardedCount = dg.Guarded
				gs.DispatchLevel = dg.Level
				gs.DispatchVerdict = dg.Verdict
				gs.DispatchSummary = dg.Summary
				if gs.TTFTP50Ms == nil && dg.TTFTMs != nil {
					ms := int64(math.Round(*dg.TTFTMs))
					gs.TTFTP50Ms = &ms
				}
				if gs.CacheRatePct == nil && dg.CacheRate != nil {
					gs.CacheRatePct = dg.CacheRate
				}
			}
			groups = append(groups, gs)
		}
		// Include any dispatch groups not present in channelstatus (e.g. composite routing groups)
		seenGroup := make(map[int64]bool, len(groups))
		for _, g := range groups {
			seenGroup[g.GroupID] = true
		}
		if dispOv != nil {
			for _, dg := range dispOv.Groups {
				if seenGroup[dg.ID] {
					continue
				}
				sla := round2(100.0 - dg.ClientFailRate)
				failRate := round2(dg.ClientFailRate)
				var ttftMs *int64
				if dg.TTFTMs != nil {
					ms := int64(math.Round(*dg.TTFTMs))
					ttftMs = &ms
				}
				st := channelstatus.StatusUp
				if dg.Level == "bad" {
					st = channelstatus.StatusDown
				} else if dg.Level == "warn" {
					st = channelstatus.StatusWarn
				} else if dg.Level == "idle" && dg.ClientTotal == 0 {
					st = channelstatus.StatusUnknown
				}
				deadModels := dg.DeadModels
				if deadModels == nil {
					deadModels = []string{}
				}
				groups = append(groups, GroupSnapshot{
					GroupID:         dg.ID,
					Name:            dg.Name,
					Platform:        dg.Platform,
					Strategy:        dg.Strategy,
					Status:          st,
					MinSample:       csSnap.MinSample,
					WindowMinutes:   win / 60,
					Requests:        dg.ClientTotal,
					ClientTotal:     dg.ClientTotal,
					ClientFailRate:  &failRate,
					SLAPct:          &sla,
					CacheRatePct:    dg.CacheRate,
					CacheDeltaPP:    dg.CacheDelta,
					TTFTP50Ms:       ttftMs,
					TPS:             dg.TPS,
					ServingAccounts: dg.Serving,
					TotalAccounts:   dg.Accounts,
					BlockedAccounts: dg.BlockedAccounts,
					ZeroAccounts:    dg.ZeroAccounts,
					DeadLanes:       dg.DeadLanes,
					DeadModels:      deadModels,
					GuardedCount:    dg.Guarded,
					DispatchLevel:   dg.Level,
					DispatchVerdict: dg.Verdict,
					DispatchSummary: dg.Summary,
				})
			}
		}
		out.Groups = groups
	}

	// Populate todos from dispatch overview.
	if dispOv != nil && len(dispOv.Todo) > 0 {
		todos := make([]dispatch.TodoItem, 0, len(dispOv.Todo))
		for _, td := range dispOv.Todo {
			if td.Groups == nil {
				td.Groups = []string{}
			}
			todos = append(todos, td)
		}
		out.Todos = todos
	}

	// Populate accounts with billing summaries, batch account rates, and Asia/Shanghai daily Tier-2 source fields.
	if dispBoard != nil && len(dispBoard.Accounts) > 0 {
		var (
			billSums map[int64]dispatch.BillingSummary
			rateMap  map[int64]dispatch.AccountRatePair
		)
		if h.d.Billing != nil {
			if sums, err := h.d.Billing.Summaries(ctx); err != nil {
				log.Printf("[plus.opshub] billing summaries: %v", err)
			} else {
				billSums = sums
			}
			if rates, err := h.d.Billing.AccountRatesAll(ctx); err != nil {
				log.Printf("[plus.opshub] account rates all: %v", err)
			} else {
				rateMap = rates
			}
		}

		var (
			dailyUsage    map[int64]AccountDailyUsage
			dailyFail     map[int64]int64
			dailyAvoid    map[int64]int
			dailyUpstream = map[int64]float64{}
		)
		if h.d.Daily != nil {
			todayStartUTC := ShanghaiTodayStartUTC(now)
			var dwg sync.WaitGroup
			dwg.Add(4)
			go func() {
				defer dwg.Done()
				if u, err := h.d.Daily.AccountDailyUsage(ctx, todayStartUTC, now); err != nil {
					log.Printf("[plus.opshub] daily usage: %v", err)
				} else {
					dailyUsage = u
				}
			}()
			go func() {
				defer dwg.Done()
				if f, err := h.d.Daily.AccountDailyFailures(ctx, todayStartUTC, now); err != nil {
					log.Printf("[plus.opshub] daily failures: %v", err)
				} else {
					dailyFail = f
				}
			}()
			go func() {
				defer dwg.Done()
				if av, err := h.d.Daily.AccountDailyGuardAvoids(ctx, todayStartUTC, now); err != nil {
					log.Printf("[plus.opshub] daily guard avoids: %v", err)
				} else {
					dailyAvoid = av
				}
			}()
			go func() {
				defer dwg.Done()
				if br, err := h.d.Daily.AccountDailyBillingReadings(ctx, todayStartUTC, now); err != nil {
					log.Printf("[plus.opshub] daily billing readings: %v", err)
				} else {
					for accID, rs := range br {
						dailyUpstream[accID] = computeTodayUpstreamUsed(rs, todayStartUTC)
					}
				}
			}()
			dwg.Wait()
		}

		groupNameByID := make(map[int64]string)
		for _, g := range dispBoard.Groups {
			groupNameByID[g.ID] = g.Name
		}
		for _, g := range out.Groups {
			if groupNameByID[g.GroupID] == "" {
				groupNameByID[g.GroupID] = g.Name
			}
		}

		accounts := make([]AccountSnapshot, 0, len(dispBoard.Accounts))
		for _, a := range dispBoard.Accounts {
			groupIDs := a.Groups
			if groupIDs == nil {
				groupIDs = []int64{}
			}
			groupNames := make([]string, 0, len(groupIDs))
			for _, gid := range groupIDs {
				if gn := groupNameByID[gid]; gn != "" {
					groupNames = append(groupNames, gn)
				}
			}
			failModels := a.FailModels
			if failModels == nil {
				failModels = []dispatch.FailModel{}
			}
			probes := a.Probes
			if probes == nil {
				probes = []dispatch.ProbeTag{}
			}
			guard := a.Guard
			if guard == nil {
				guard = []dispatch.GuardTag{}
			}

			du := dailyUsage[a.ID]
			bs := billSums[a.ID]
			rates := rateMap[a.ID]

			declaredRate := rates.DeclaredRate
			if declaredRate == nil {
				declaredRate = bs.DeclaredRate
			}
			accountRate := rates.AccountRate
			if accountRate == nil {
				accountRate = bs.AccountRate
			}

			billingSnap := &AccountBillingSnapshot{
				Kind:                 bs.Kind,
				Status:               bs.Status,
				Message:              bs.Message,
				At:                   bs.At,
				NextAt:               bs.NextAt,
				Balance:              bs.Balance,
				BalanceAt:            bs.BalanceAt,
				Unlimited:            bs.Unlimited,
				Plan:                 bs.Plan,
				BurnPerHour:          bs.BurnPerHour,
				BurnSource:           bs.BurnSource,
				HoursLeft:            bs.HoursLeft,
				Rate:                 bs.Rate,
				RateSample:           bs.RateSample,
				RateNote:             bs.RateNote,
				DeclaredRate:         declaredRate,
				AccountRate:          accountRate,
				Low:                  bs.Low,
				Empty:                bs.Empty,
				TodayOurCostUSD:      du.TodayOurCostUSD,
				TodayUpstreamUsedUSD: dailyUpstream[a.ID],
			}

			accounts = append(accounts, AccountSnapshot{
				ID:                   a.ID,
				Name:                 a.Name,
				Platform:             a.Platform,
				Serving:              a.Serving,
				Schedulable:          a.Schedulable,
				AccountStatus:        a.AccountStatus,
				IsNew:                a.IsNew,
				GroupIDs:             groupIDs,
				GroupNames:           groupNames,
				State:                a.State,
				FailReason:           a.FailReason,
				NeedsAttention:       a.Needs,
				SnoozeUntil:          a.SnoozeUntil,
				LastAt:               a.LastAt,
				Cols: AccountColsSnapshot{
					Score:    a.Cols.Score,
					Status:   a.Cols.Status,
					Hours:    a.Cols.Hours,
					N24:      a.Cols.N24,
					Failed:   a.Cols.Failed,
					ErrPct:   a.Cols.ErrPct,
					TTFTSec:  a.Cols.TTFT,
					TPS:      a.Cols.TPS,
					CachePct: a.Cols.Cache,
				},
				WeekOK:               a.WeekOK,
				WeekFail:             a.WeekFail,
				TodayOK:              du.TodayOK,
				TodayFail:            dailyFail[a.ID],
				TodayGuardAvoidCount: dailyAvoid[a.ID],
				FailModels:           failModels,
				Probes:               probes,
				Guard:                guard,
				Gate:                 a.Gate,
				Billing:              billingSnap,
			})
		}
		out.Accounts = accounts
	}

	if ar, ok := h.d.Daily.(SiteTrafficAnalyticsReader); ok {
		todayStartUTC := ShanghaiTodayStartUTC(now)
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			if dt, err := ar.SiteDailyTokens(ctx, now, 5); err != nil {
				log.Printf("[plus.opshub] site daily tokens: %v", err)
			} else {
				out.DailyTokens = dt
			}
		}()
		go func() {
			defer wg.Done()
			if tu, err := ar.SiteTopUsersToday(ctx, todayStartUTC, now, 12); err != nil {
				log.Printf("[plus.opshub] site top users today: %v", err)
			} else {
				out.TopUsersToday = tu
			}
		}()
		go func() {
			defer wg.Done()
			if activeU, rpm, tpm, err := ar.SiteRealtimePerf(ctx, todayStartUTC, now); err != nil {
				log.Printf("[plus.opshub] site realtime perf: %v", err)
			} else {
				out.ActiveUsersToday = activeU
				out.RPM = rpm
				out.TPM = tpm
			}
		}()
		wg.Wait()
	}

	response.Success(c, out)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
