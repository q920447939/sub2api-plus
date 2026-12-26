//go:build unit

package dispatch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// No key issuance or persistent storage. Exercise the real admin middleware
// with a fixed synthetic identity and a no-op last-use recorder.
type monitorKeys struct {
	service.ScopedAdminKeyRepository
	policy adminaccess.Policy
}

func monitorFixture() string {
	return "adm_sc_" + strings.Repeat("x", 24) + "_" + strings.Repeat("z", 64)
}
func (r *monitorKeys) GetScopedAdminKey(context.Context, string) (*service.ScopedAdminKey, error) {
	return &service.ScopedAdminKey{CreatedBy: 9, Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(monitorFixture()))), ScopedAdminKeyInput: service.ScopedAdminKeyInput{Enabled: true, Policy: r.policy}}, nil
}
func (*monitorKeys) TouchScopedAdminKey(context.Context, string, string, time.Time, string, time.Time) error {
	return nil
}

type monitorUsers struct{ service.UserRepository }

func (monitorUsers) GetByID(context.Context, int64) (*service.User, error) {
	return &service.User{ID: 9, Role: service.RoleAdmin, Status: service.StatusActive}, nil
}

func (monitorUsers) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}

const monitorRoot = "/api/v1/plus/admin/dispatch/"

func monitorRouter(t *testing.T) (*gin.Engine, *monitorKeys, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()); db.Close() })
	keys := &monitorKeys{policy: adminaccess.Policy{GlobalPermissions: []string{"dispatch.read"}}}
	settings := service.NewSettingService(nil, nil)
	settings.SetScopedAdminKeyRepository(keys)
	users := service.NewUserService(monitorUsers{}, nil, nil, nil)
	router := gin.New()
	admin := router.Group("/api/v1/plus/admin", gin.HandlerFunc(middleware.NewAdminAuthMiddleware(nil, users, settings, nil)))
	// No background module, normal catalog, detector, scheduler, billing or Redis.
	(&Handler{S: &Service{DB: db, Config: obsConfig{DefaultConfig()}}}).Register(admin)
	return router, keys, mock
}

func monitorRequest(t *testing.T, r *gin.Engine, method, path string, status int) json.RawMessage {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("x-api-key", monitorFixture())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, method+" "+path)
	if status != 200 {
		return nil
	}
	var body struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Zero(t, body.Code)
	for _, bad := range []string{"PRIVATE", "actor_id", "acknowledged_by", "acknowledged_name", "close_reason", "base_url", "credentials", "probe", "rules", "operator", "error_body", "\"reason\""} {
		require.NotContains(t, string(body.Data), bad)
	}
	return body.Data
}

func TestScopedDispatchRouteMatrix(t *testing.T) {
	r, keys, _ := monitorRouter(t)
	allowed := map[string]bool{}
	for _, route := range r.Routes() {
		path := strings.NewReplacer(":id", "1", ":item", "2").Replace(route.Path)
		if adminaccess.RouteAllowed(keys.policy, route.Method, route.Path) {
			allowed[route.Method+" "+route.Path] = true
			continue
		}
		monitorRequest(t, r, route.Method, path, 403)
	}
	require.Equal(t, map[string]bool{"GET " + monitorRoot + "overview": true, "GET " + monitorRoot + "board": true, "GET " + monitorRoot + "incidents": true}, allowed)
	for _, p := range []adminaccess.Policy{{}, {FullAccess: true}, {GlobalPermissions: []string{"ops.read", "dashboard.read", "ops.errors.read", "groups.read"}}} {
		keys.policy = p
		for _, name := range []string{"incidents", "overview", "board"} {
			monitorRequest(t, r, "GET", monitorRoot+name, 403)
		}
	}
}

func monitorRows(t *testing.T, history bool) *sqlmock.Rows {
	t.Helper()
	rows := sqlmock.NewRows([]string{"snapshot"})
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	val := 22.4
	e := IncidentEvidence{SourceAt: at, PlanID: 71, Interval: 15, Count: 3, Model: "claude-opus-4", Reason: "PRIVATE", Basis: "dispatch", LaneReason: "no_candidate", Balance: &val, HoursLeft: &val}
	x := Incident{IncidentKey: IncidentKey{detectFail, "account_plan_model", "12:71:PRIVATE"}, ID: 80, Version: 7,
		Status: ackStatus, Priority: "P1", Result: abnormal, Platform: "openai", FirstAt: at, LastBadAt: at, ObservedAt: at,
		ActorID: 4, AcknowledgedBy: 4, AcknowledgedName: "PRIVATE", AcknowledgedAt: &at, Reason: "PRIVATE", Evidence: e,
		Members: []IncidentMember{{AccountID: 12, Platform: "openai", Priority: "P1", Result: abnormal, Evidence: e, ReleaseReason: "PRIVATE"}}}
	add := func() {
		raw, err := json.Marshal(x)
		require.NoError(t, err)
		rows.AddRow(raw)
	}
	if history {
		x.Status = resolvedStatus
		x.ClosedAt = &at
		for i := 0; i <= incidentPageSize; i++ {
			add()
			x.ID--
		}
		return rows
	}
	add()
	x.ID, x.Type, x.Priority = 79, detectStale, "P2"
	add()
	x.ID, x.Type, x.Scope, x.Key = 78, balanceLow, "site", "https://PRIVATE.invalid"
	add()
	return rows
}

func TestScopedDispatchIncidentForms(t *testing.T) {
	r, keys, mock := monitorRouter(t)
	keys.policy.GlobalPermissions = append(keys.policy.GlobalPermissions, "ops.errors.read", "users.read")
	var first []monitorIncident
	for _, query := range []string{"", "?paged=1"} {
		mock.ExpectQuery("SELECT i.snapshot FROM plus_dispatch_incident .*ORDER BY i.priority,i.id DESC").WillReturnRows(monitorRows(t, false))
		data := monitorRequest(t, r, "GET", monitorRoot+"incidents"+query, 200)
		if query == "" {
			require.NoError(t, json.Unmarshal(data, &first))
			continue
		}
		var page struct {
			Items []monitorIncident `json:"items"`
			More  bool              `json:"has_more"`
		}
		require.NoError(t, json.Unmarshal(data, &page))
		require.Equal(t, first, page.Items)
		require.False(t, page.More)
	}
	require.Len(t, first, 3)
	require.Equal(t, []string{detectFail, detectStale, balanceLow}, []string{first[0].Type, first[1].Type, first[2].Type})
	require.NotEqual(t, first[0].ID, first[1].ID)
	require.Equal(t, first[0].ScopeKey, first[1].ScopeKey)
	require.NotEqual(t, first[1].ScopeKey, first[2].ScopeKey)
	for _, x := range first[:2] {
		require.Equal(t, int64(71), x.Evidence.PlanID)
		require.Equal(t, "claude-opus-4", x.Evidence.Model)
		require.Equal(t, "dispatch", x.Evidence.Basis)
		require.Equal(t, "no_candidate", x.Evidence.LaneReason)
		require.NotNil(t, x.Evidence.Balance)
		require.Equal(t, 22.4, *x.Evidence.Balance)
		require.NotNil(t, x.Evidence.HoursLeft)
		require.Equal(t, 22.4, *x.Evidence.HoursLeft)
		require.NotZero(t, x.Evidence.SourceAt)
		require.Equal(t, int64(12), x.Members[0].AccountID)
		require.NotNil(t, x.AcknowledgedAt)
	}
	mock.ExpectQuery("SELECT i.snapshot FROM .*incident_id<.*member->>'platform'.*ORDER BY m.incident_id DESC LIMIT 51").WithArgs(12, 81, "openai").WillReturnRows(monitorRows(t, true))
	data := monitorRequest(t, r, "GET", monitorRoot+"incidents?paged=1&view=history&platform=openai&account_id=12&before=81", 200)
	var page incidentPage
	require.NoError(t, json.Unmarshal(data, &page))
	require.Len(t, page.Items, 50)
	require.Equal(t, int64(31), page.Items[49].ID)
	require.True(t, page.HasMore)
}

func TestScopedDispatchHistoryEmptyPageAndExclusiveCursor(t *testing.T) {
	r, _, mock := monitorRouter(t)
	makeRows := func(ids ...int64) *sqlmock.Rows {
		rows := sqlmock.NewRows([]string{"snapshot"})
		for _, id := range ids {
			raw, err := json.Marshal(Incident{ID: id, Status: resolvedStatus, Priority: "P1", Members: []IncidentMember{}})
			require.NoError(t, err)
			rows.AddRow(raw)
		}
		return rows
	}

	mock.ExpectQuery("SELECT i.snapshot FROM .*incident_id<.*member->>'platform'.*ORDER BY m.incident_id DESC LIMIT 51").
		WithArgs(12, 32, "openai").WillReturnRows(makeRows(31, 30))
	data := monitorRequest(t, r, "GET", monitorRoot+"incidents?view=history&paged=1&account_id=12&before=32&platform=openai", 200)
	var first incidentPage
	require.NoError(t, json.Unmarshal(data, &first))
	require.Len(t, first.Items, 2)
	require.Equal(t, []int64{31, 30}, []int64{first.Items[0].ID, first.Items[1].ID})
	require.False(t, first.HasMore)

	// The next request uses the last delivered ID as an exclusive cursor.
	mock.ExpectQuery("SELECT i.snapshot FROM .*incident_id<.*member->>'platform'.*ORDER BY m.incident_id DESC LIMIT 51").
		WithArgs(12, first.Items[len(first.Items)-1].ID, "openai").WillReturnRows(makeRows(29))
	data = monitorRequest(t, r, "GET", monitorRoot+"incidents?view=history&paged=1&account_id=12&before=30&platform=openai", 200)
	var second incidentPage
	require.NoError(t, json.Unmarshal(data, &second))
	require.Len(t, second.Items, 1)
	require.Equal(t, []int64{29}, []int64{second.Items[0].ID})
	require.False(t, second.HasMore)

	mock.ExpectQuery("SELECT i.snapshot FROM .*incident_id<.*member->>'platform'.*ORDER BY m.incident_id DESC LIMIT 51").
		WithArgs(12, int64(29), "openai").WillReturnRows(makeRows())
	data = monitorRequest(t, r, "GET", monitorRoot+"incidents?view=history&paged=1&account_id=12&before=29&platform=openai", 200)
	var empty incidentPage
	require.NoError(t, json.Unmarshal(data, &empty))
	require.Empty(t, empty.Items)
	require.False(t, empty.HasMore)
}

func TestScopedDispatchOverviewAndBoard(t *testing.T) {
	r, _, mock := monitorRouter(t)
	mock.ExpectQuery("SELECT a.id, COALESCE\\(a.name, ''\\), a.platform, .* a.schedulable, a.created_at, ARRAY.*FROM accounts a").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "status", "schedulable", "created_at", "groups"}).
			AddRow(12, "OpenAI-主力渠道01", "openai", "active", true, time.Now().Add(-24*time.Hour), "{3}").
			AddRow(13, "sk-PRIVATE-accidentally-pasted-secret-key", "openai", "disabled", false, time.Now(), "{}").
			AddRow(99, "已归档账号@icloud.com", "openai", "deleted", false, time.Now(), "{}"))
	mock.ExpectQuery("SELECT id, COALESCE\\(name, ''\\), platform, COALESCE.* FROM groups").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "status"}).
			AddRow(3, "Codex-VIP分组", "openai", "active").
			AddRow(23, "BPS测试-归档分组", "openai", "deleted"))
	mock.ExpectQuery("SELECT account_id, group_id, model, weight, hard, locked_until, pct, source, record_id, created_at, expires_at, NULL::jsonb").WillReturnRows(sqlmock.NewRows([]string{"account_id", "group_id", "model", "weight", "hard", "locked_until", "pct", "source", "record_id", "created_at", "expires_at", "detail"}))
	mock.ExpectQuery("SELECT bucket, group_id, account_id, model, requests, .* FROM plus_dispatch_traffic_hourly").WillReturnRows(sqlmock.NewRows(make([]string, 26)).AddRow(time.Now().UTC(), 3, 12, "PRIVATE", 20, 0, 0, 0, 4, 0, 0, 0, 0, 1200, 4, 0, 0, 0, 1, 1, 3, 1, 0, 0, 0, 0))
	active := func() {
		mock.ExpectQuery("SELECT i.snapshot FROM plus_dispatch_incident").WillReturnRows(monitorRows(t, false))
	}
	active()
	data := monitorRequest(t, r, "GET", monitorRoot+"overview?window=86400", 200)
	var ov monitorOverview
	require.NoError(t, json.Unmarshal(data, &ov))
	require.Equal(t, 86400, ov.WindowSec)
	require.Equal(t, []int64{12}, ov.ServingAccountIDs)
	require.Equal(t, "OpenAI-主力渠道01", ov.Names.Accounts[12])
	require.Equal(t, "账号 #13", ov.Names.Accounts[13])
	require.Equal(t, "已归档账号@icloud.com", ov.Names.Accounts[99])
	require.Equal(t, "Codex-VIP分组", ov.Names.Groups[3])
	require.Equal(t, "BPS测试-归档分组", ov.Names.Groups[23])
	require.Len(t, ov.Groups, 1)
	require.Equal(t, int64(3), ov.Groups[0].ID)
	require.Equal(t, "Codex-VIP分组", ov.Groups[0].Name)
	require.Equal(t, 1, ov.Groups[0].Accounts)
	require.Equal(t, 1, ov.Groups[0].Serving)
	require.Equal(t, int64(22), ov.Groups[0].ClientTotal)
	require.NotEmpty(t, ov.Groups[0].Verdict)
	require.NotEmpty(t, ov.Groups[0].Summary)
	require.Equal(t, int64(2), ov.Platforms[0].Fail)
	require.Equal(t, 1200.0, *ov.Groups[0].TTFTMs)
	require.Len(t, ov.Incidents, 3)
	require.Equal(t, "OpenAI-主力渠道01", ov.Incidents[0].Members[0].Name)
	require.NotContains(t, string(data), "concurrency")
	for _, test := range []struct {
		query string
		bars  int
	}{{"", 24}, {"?gran=day", 30}} {
		active()
		data = monitorRequest(t, r, "GET", monitorRoot+"board"+test.query, 200)
		var board monitorBoard
		require.NoError(t, json.Unmarshal(data, &board))
		require.Len(t, board.Accounts, 2)
		a := board.Accounts[0]
		require.Equal(t, "OpenAI-主力渠道01", a.Name)
		require.Equal(t, []int64{3}, a.Groups)
		require.Equal(t, []string{"Codex-VIP分组"}, a.GroupNames)
		require.True(t, a.Needs)
		require.Len(t, a.Incidents, 3)
		require.Equal(t, detectFail, a.Incidents[0].Type)
		require.Equal(t, detectStale, a.Incidents[1].Type)
		require.Len(t, a.Bars, test.bars)
		require.Equal(t, int64(24), a.Cols.N24)
		require.Equal(t, 1.2, *a.Cols.TTFT)
		require.Equal(t, "账号 #13", board.Accounts[1].Name)
		require.False(t, board.Accounts[1].Serving)
		require.Equal(t, "Codex-VIP分组", board.Groups[0].Name)
	}
	for _, win := range []int{300, 900, 3600} {
		active()
		mock.ExpectQuery("WITH cur AS .*FROM usage_logs").WillReturnRows(sqlmock.NewRows(make([]string, 14)).AddRow(3, 12, "PRIVATE", 5, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0))
		mock.ExpectQuery("SELECT o.group_id, .*FROM ops_error_logs").WillReturnRows(sqlmock.NewRows(make([]string, 13)))
		q := "?window=3600"
		if win == 300 {
			q = "?window=300"
		} else if win == 900 {
			q = "?window=unsupported"
		}
		data = monitorRequest(t, r, "GET", monitorRoot+"overview"+q, 200)
		var narrow monitorOverview
		require.NoError(t, json.Unmarshal(data, &narrow))
		require.Equal(t, win, narrow.WindowSec)
		require.Equal(t, int64(5), narrow.Groups[0].OK)
	}
}

func TestUnrestrictedDispatchUnchanged(t *testing.T) {
	r := gin.New()
	admin := r.Group("/api/v1/plus/admin")
	now := time.Now()
	s := obsService(now, DefaultConfig(), &Detection{}, nil, nil, nil)
	(&Handler{S: s}).Register(admin)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", monitorRoot+"overview", nil))
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "acc10")
	require.Contains(t, w.Body.String(), `"names"`)
}

func TestSafeDirectoryNamePreservesRemarksAndRejectsSecrets(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		fallback string
		want     string
	}{
		{name: "email remark", raw: "user@example.com", fallback: "账号 #1", want: "user@example.com"},
		{name: "non-scheme double slash", raw: "Codex // 主力", fallback: "分组 #2", want: "Codex // 主力"},
		{name: "combined email and double slash", raw: " team@org // 备 ", fallback: "账号 #3", want: "team@org // 备"},
		{name: "empty", raw: "   ", fallback: "账号 #4", want: "账号 #4"},
		{name: "too long", raw: strings.Repeat("a", 97), fallback: "账号 #5", want: "账号 #5"},
		{name: "control char", raw: "bad\nname", fallback: "账号 #6", want: "账号 #6"},
		{name: "url scheme", raw: "https://api.example.com/v1", fallback: "账号 #7", want: "账号 #7"},
		{name: "url scheme with userinfo", raw: "http://user@example.com", fallback: "账号 #8", want: "账号 #8"},
		{name: "sk key", raw: "sk-proj-1234567890abcdef", fallback: "账号 #9", want: "账号 #9"},
		{name: "adm_sc key", raw: "adm_sc_123456789012345678901234_abcdef", fallback: "账号 #10", want: "账号 #10"},
		{name: "api_key assignment", raw: "api_key=abcdef123456", fallback: "账号 #11", want: "账号 #11"},
		{name: "jwt token", raw: "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig", fallback: "账号 #12", want: "账号 #12"},
		{name: "raw secret blob", raw: "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789", fallback: "账号 #13", want: "账号 #13"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, safeDirectoryName(tc.raw, tc.fallback))
		})
	}
}

func TestScopedDispatchOverviewAndBoardPreservesEmailAndDoubleSlashNames(t *testing.T) {
	r, _, mock := monitorRouter(t)
	mock.ExpectQuery("SELECT a.id, COALESCE\\(a.name, ''\\), a.platform, .* a.schedulable, a.created_at, ARRAY.*FROM accounts a").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "status", "schedulable", "created_at", "groups"}).
			AddRow(21, "user@example.com", "openai", "active", true, time.Now().Add(-24*time.Hour), "{5}").
			AddRow(22, "team@org // 备", "openai", "active", true, time.Now().Add(-24*time.Hour), "{5}").
			AddRow(23, "https://PRIVATE.example.com/v1", "openai", "disabled", false, time.Now(), "{}"))
	mock.ExpectQuery("SELECT id, COALESCE\\(name, ''\\), platform, COALESCE.* FROM groups").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "status"}).
			AddRow(5, "Codex // 主力", "openai", "active"))
	mock.ExpectQuery("SELECT account_id, group_id, model, weight, hard, locked_until, pct, source, record_id, created_at, expires_at, NULL::jsonb").
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "group_id", "model", "weight", "hard", "locked_until", "pct", "source", "record_id", "created_at", "expires_at", "detail"}))
	mock.ExpectQuery("SELECT bucket, group_id, account_id, model, requests, .* FROM plus_dispatch_traffic_hourly").
		WillReturnRows(sqlmock.NewRows(make([]string, 26)))
	mock.ExpectQuery("SELECT i.snapshot FROM plus_dispatch_incident").
		WillReturnRows(sqlmock.NewRows([]string{"snapshot"}))

	data := monitorRequest(t, r, "GET", monitorRoot+"overview?window=86400", 200)
	var ov monitorOverview
	require.NoError(t, json.Unmarshal(data, &ov))
	require.Equal(t, "user@example.com", ov.Names.Accounts[21])
	require.Equal(t, "team@org // 备", ov.Names.Accounts[22])
	require.Equal(t, "账号 #23", ov.Names.Accounts[23])
	require.Equal(t, "Codex // 主力", ov.Names.Groups[5])
	require.Len(t, ov.Groups, 1)
	require.Equal(t, "Codex // 主力", ov.Groups[0].Name)
}

func TestScopedDispatchIncidentsUseCachedCatalogWithoutExtraSQL(t *testing.T) {
	setup := func(t *testing.T) (*gin.Engine, *Service, sqlmock.Sqlmock) {
		t.Helper()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, mock.ExpectationsWereMet()); db.Close() })
		keys := &monitorKeys{policy: adminaccess.Policy{GlobalPermissions: []string{"dispatch.read"}}}
		settings := service.NewSettingService(nil, nil)
		settings.SetScopedAdminKeyRepository(keys)
		users := service.NewUserService(monitorUsers{}, nil, nil, nil)
		svc := &Service{DB: db, Config: obsConfig{DefaultConfig()}, Snap: &Snapshotter{}}
		router := gin.New()
		admin := router.Group("/api/v1/plus/admin", gin.HandlerFunc(middleware.NewAdminAuthMiddleware(nil, users, settings, nil)))
		(&Handler{S: svc}).Register(admin)
		return router, svc, mock
	}

	historyRows := func(t *testing.T) *sqlmock.Rows {
		t.Helper()
		rows := sqlmock.NewRows([]string{"snapshot"})
		at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		ev := IncidentEvidence{SourceAt: at, GroupID: 5, Model: "gpt-5.4"}
		inc := Incident{
			IncidentKey: IncidentKey{Type: laneDead, Scope: "group_model", Key: "5:gpt-5.4"},
			ID:          91,
			Version:     2,
			Status:      resolvedStatus,
			Priority:    "P1",
			Result:      abnormal,
			Platform:    "openai",
			FirstAt:     at,
			LastBadAt:   at,
			ObservedAt:  at,
			ClosedAt:    &at,
			Evidence:    ev,
			Members: []IncidentMember{
				{AccountID: 21, Platform: "openai", Priority: "P1", Result: abnormal, Evidence: ev},
				{AccountID: 22, Platform: "openai", Priority: "P1", Result: abnormal, Evidence: ev},
				{AccountID: 23, Platform: "openai", Priority: "P1", Result: abnormal, Evidence: ev},
			},
		}
		raw, err := json.Marshal(inc)
		require.NoError(t, err)
		rows.AddRow(raw)
		return rows
	}

	t.Run("from Snapshotter CachedCatalog with sanitization", func(t *testing.T) {
		r, svc, mock := setup(t)
		cat := &Catalog{
			Accounts: map[int64]*CatAccount{
				21: {ID: 21, Name: "user@example.com", Platform: "openai"},
				22: {ID: 22, Name: "team@org // 备", Platform: "openai"},
				23: {ID: 23, Name: "sk-PRIVATE-raw-secret", Platform: "openai"},
			},
			Groups: map[int64]*CatGroup{
				5: {ID: 5, Name: "Codex // 主力", Platform: "openai"},
			},
		}
		svc.Snap.lastCat.Store(cat)

		// Only the incident history query is executed; zero extra catalog SQL queries.
		mock.ExpectQuery("SELECT i.snapshot FROM plus_dispatch_incident .*ORDER BY i.id DESC LIMIT 51").
			WillReturnRows(historyRows(t))

		data := monitorRequest(t, r, "GET", monitorRoot+"incidents?view=history&paged=1", 200)
		var page struct {
			Items []monitorIncident `json:"items"`
			More  bool              `json:"has_more"`
		}
		require.NoError(t, json.Unmarshal(data, &page))
		require.Len(t, page.Items, 1)
		require.Equal(t, "Codex // 主力", page.Items[0].Evidence.GroupName)
		require.Equal(t, "user@example.com", page.Items[0].Members[0].Name)
		require.Equal(t, "team@org // 备", page.Items[0].Members[1].Name)
		require.Equal(t, "账号 #23", page.Items[0].Members[2].Name)
	})

	t.Run("from diagTTLs monitor|state cache", func(t *testing.T) {
		r, svc, mock := setup(t)
		svc.diagTTLs = map[string]any{
			"monitor|state": diagCacheEntry{
				expiresAt: time.Now().Add(10 * time.Second),
				val: &state{
					cat: &Catalog{
						Accounts: map[int64]*CatAccount{
							21: {ID: 21, Name: "diag-user@example.com", Platform: "openai"},
						},
						Groups: map[int64]*CatGroup{
							5: {ID: 5, Name: "Diag // 分组", Platform: "openai"},
						},
					},
				},
			},
		}

		mock.ExpectQuery("SELECT i.snapshot FROM plus_dispatch_incident .*ORDER BY i.id DESC LIMIT 51").
			WillReturnRows(historyRows(t))

		data := monitorRequest(t, r, "GET", monitorRoot+"incidents?view=history&paged=1", 200)
		var page struct {
			Items []monitorIncident `json:"items"`
			More  bool              `json:"has_more"`
		}
		require.NoError(t, json.Unmarshal(data, &page))
		require.Len(t, page.Items, 1)
		require.Equal(t, "Diag // 分组", page.Items[0].Evidence.GroupName)
		require.Equal(t, "diag-user@example.com", page.Items[0].Members[0].Name)
	})
}
