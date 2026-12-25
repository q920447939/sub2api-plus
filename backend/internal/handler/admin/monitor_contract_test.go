//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type monitorOpsRepo struct {
	service.OpsRepository
	filter *service.OpsDashboardFilter
}

func (r *monitorOpsRepo) GetDashboardOverview(_ context.Context, f *service.OpsDashboardFilter) (*service.OpsDashboardOverview, error) {
	r.filter = f
	return &service.OpsDashboardOverview{Upstream429Count: 13, Upstream529Count: 4, UpstreamErrorCountExcl429529: 8}, nil
}
func (*monitorOpsRepo) GetLatestSystemMetrics(context.Context, int) (*service.OpsSystemMetricsSnapshot, error) {
	return &service.OpsSystemMetricsSnapshot{}, nil
}
func (*monitorOpsRepo) ListJobHeartbeats(context.Context) ([]*service.OpsJobHeartbeat, error) {
	return nil, nil
}

type monitorAccounts struct{ service.AccountRepository }

func (monitorAccounts) ListOpsAccountsForStats(_ context.Context, platform string, _ *int64) ([]service.Account, error) {
	var out []service.Account
	for _, a := range []service.Account{
		{ID: 1, Platform: "openai", Concurrency: 40}, {ID: 2, Platform: "openai", Concurrency: 60}, {ID: 3, Platform: "gemini", Concurrency: 20},
	} {
		if platform == "" || a.Platform == platform {
			out = append(out, a)
		}
	}
	return out, nil
}

type monitorUsers struct{ service.UserRepository }

func (monitorUsers) ListWithFilters(context.Context, pagination.PaginationParams, service.UserListFilters) ([]service.User, *pagination.PaginationResult, error) {
	var users []service.User
	for id := int64(1); id <= 12; id++ {
		users = append(users, service.User{ID: id, Concurrency: 20})
	}
	return users, nil, nil
}

type monitorLoads struct {
	service.ConcurrencyCache
	// Synthetic ground truth only; the cache interface loses this dimension.
	slots map[string]map[int64]int
}

func (m monitorLoads) GetUsersLoadBatch(_ context.Context, users []service.UserWithConcurrency) (map[int64]*service.UserLoadInfo, error) {
	loads := map[int64]*service.UserLoadInfo{}
	for _, u := range users {
		l := &service.UserLoadInfo{UserID: u.ID}
		for _, platform := range m.slots {
			l.CurrentConcurrency += platform[u.ID]
		}
		if u.ID == 1 {
			l.WaitingCount = 3
		}
		loads[u.ID] = l
	}
	return loads, nil
}
func (monitorLoads) GetAccountsLoadBatch(_ context.Context, accounts []service.AccountWithConcurrency) (map[int64]*service.AccountLoadInfo, error) {
	loads := map[int64]*service.AccountLoadInfo{}
	for _, a := range accounts {
		loads[a.ID] = &service.AccountLoadInfo{AccountID: a.ID, CurrentConcurrency: map[int64]int{1: 24, 2: 36, 3: 5}[a.ID], WaitingCount: int(a.ID)}
	}
	return loads, nil
}

func monitorGet(t *testing.T, r *gin.Engine, path string, status int) json.RawMessage {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/admin/ops/"+path, nil))
	require.Equal(t, status, w.Code)
	var body struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Data
}

func TestMonitorConcurrencyDimensions(t *testing.T) {
	// User 1 has slots in both platforms. User 11 ranks first on Gemini,
	// yet is outside the global top ten. User 12 has no activity.
	m := monitorLoads{slots: map[string]map[int64]int{"openai": {}, "gemini": {1: 2, 11: 3}}}
	for id := int64(1); id <= 10; id++ {
		m.slots["openai"][id] = 6
	}
	svc := service.NewOpsService(nil, nil, nil, monitorAccounts{}, monitorUsers{}, service.NewConcurrencyService(m), nil, nil, nil, nil, nil)
	h := NewOpsHandler(svc)
	r := gin.New()
	r.GET("/api/v1/admin/ops/concurrency", h.GetConcurrencyStats)
	r.GET("/api/v1/admin/ops/user-concurrency", h.GetUserConcurrencyStats)
	var totals struct {
		Enabled  bool                                       `json:"enabled"`
		Platform map[string]service.PlatformConcurrencyInfo `json:"platform"`
	}
	require.NoError(t, json.Unmarshal(monitorGet(t, r, "concurrency?platform=openai", 200), &totals))
	require.True(t, totals.Enabled)
	require.Len(t, totals.Platform, 1)
	require.Equal(t, service.PlatformConcurrencyInfo{Platform: "openai", CurrentInUse: 60, WaitingInQueue: 3, MaxCapacity: 100, LoadPercentage: 60}, totals.Platform["openai"])
	monitorGet(t, r, "concurrency?group_id=0", 400)
	read := func(q string) map[int64]service.UserConcurrencyInfo {
		var data struct {
			User map[int64]service.UserConcurrencyInfo `json:"user"`
		}
		raw := monitorGet(t, r, "user-concurrency"+q, 200)
		require.NotContains(t, string(raw), `"platform"`)
		require.NoError(t, json.Unmarshal(raw, &data))
		return data.User
	}
	global := read("")
	require.Equal(t, global, read("?platform=gemini&limit=10"))
	require.Len(t, global, 11)
	require.NotContains(t, global, int64(12))
	require.Equal(t, service.UserConcurrencyInfo{UserID: 1, CurrentInUse: 8, MaxCapacity: 20, WaitingInQueue: 3, LoadPercentage: 40}, global[1])
	var ids []int64
	for id := range global {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return global[ids[i]].CurrentInUse > global[ids[j]].CurrentInUse })
	require.NotContains(t, ids[:10], int64(11))
	require.Greater(t, m.slots["gemini"][11], m.slots["gemini"][1])
	// Swapping two users' platform assignments preserves both global loads
	// and the platform totals, but changes the true Gemini leader.
	m.slots["openai"][2], m.slots["gemini"][2] = 3, 3
	m.slots["openai"][11], m.slots["gemini"][11] = 3, 0
	require.Equal(t, global, read("?platform=gemini"))
}

func TestMonitorOpsOverviewCounters(t *testing.T) {
	repo := &monitorOpsRepo{}
	h := NewOpsHandler(service.NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	r := gin.New()
	r.GET("/api/v1/admin/ops/dashboard/overview", h.GetDashboardOverview)
	raw := monitorGet(t, r, "dashboard/overview?mode=raw&platform=openai&group_id=3&time_range=30m", 200)
	var data map[string]any
	require.NoError(t, json.Unmarshal(raw, &data))
	require.Equal(t, 13., data["upstream_429_count"])
	require.Equal(t, 4., data["upstream_529_count"])
	require.Equal(t, 8., data["upstream_error_count_excl_429_529"])
	require.Equal(t, 30*time.Minute, repo.filter.EndTime.Sub(repo.filter.StartTime))
	require.Equal(t, "openai", repo.filter.Platform)
	require.Equal(t, int64(3), *repo.filter.GroupID)
	require.Equal(t, service.OpsQueryModeRaw, repo.filter.QueryMode)
	monitorGet(t, r, "dashboard/overview?start_time=2026-01-01T00:00:00Z&end_time=2026-02-01T00:00:00Z", 400)
}

func TestMonitorDashboardDateAndRanking(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/v1/admin/dashboard/users-ranking?start_date=2026-12-01&end_date=2026-12-01&timezone=Asia%2FShanghai", nil)
	start, end := parseTimeRange(c)
	require.Equal(t, "2026-11-30T16:00:00Z", start.UTC().Format(time.RFC3339))
	require.Equal(t, 24*time.Hour, end.Sub(start))
	require.Equal(t, 12, parseRankingLimit(""))
	require.Equal(t, 50, parseRankingLimit("51"))
}
