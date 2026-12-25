package dispatch

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/lib/pq"
)

// Don't call Service.load, Overview or Board and then redact. The ordinary
// catalog reads credentials, allocation can start a ramp, and concurrency
// reads prune Redis slots. This snapshot has its own cache and no live hooks.
func (s *Service) monitorState(ctx context.Context) (*state, error) {
	raw, err := s.diagCached("monitor|state", func() (any, error) {
		cfg, _, err := s.Config.LoadConfig(ctx)
		if err != nil {
			return nil, err
		}
		cat, err := monitorCatalog(ctx, s.DB)
		if err != nil {
			return nil, err
		}
		rules, err := NewRepository(s.DB).ListRules(ctx)
		if err != nil {
			return nil, err
		}
		now := time.Now().UTC()
		loader := TrafficLoader{Store: SQLTraffic{DB: s.DB}}
		tr, err := loader.Load(ctx, now)
		if err != nil {
			return nil, err
		}
		return &state{now: now, cfg: cfg, cat: cat, tr: tr, rules: rules, health: Health{Rules: s.healthRules(ctx, cfg)}}, nil
	})
	if err != nil {
		return nil, err
	}
	return raw.(*state), nil
}

func monitorCatalog(ctx context.Context, db *sql.DB) (*Catalog, error) {
	cat := &Catalog{Accounts: map[int64]*CatAccount{}, Groups: map[int64]*CatGroup{}}
	rows, err := db.QueryContext(ctx, `SELECT a.id, a.platform, a.status, a.schedulable, a.created_at,
 ARRAY(SELECT ag.group_id FROM account_groups ag WHERE ag.account_id = a.id ORDER BY ag.group_id)
 FROM accounts a WHERE a.deleted_at IS NULL ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a CatAccount
		var ids pq.Int64Array
		if err := rows.Scan(&a.ID, &a.Platform, &a.Status, &a.Schedulable, &a.CreatedAt, &ids); err != nil {
			return nil, err
		}
		a.Platform = monitorPlatform(a.Platform)
		a.Groups = []int64(ids)
		cat.Accounts[a.ID] = &a
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	groups, err := db.QueryContext(ctx, `SELECT id, platform, COALESCE(status, 'active') FROM groups WHERE deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer groups.Close()
	for groups.Next() {
		var g CatGroup
		if err := groups.Scan(&g.ID, &g.Platform, &g.Status); err != nil {
			return nil, err
		}
		g.Platform = monitorPlatform(g.Platform)
		cat.Groups[g.ID] = &g
		cat.GroupIDs = append(cat.GroupIDs, g.ID)
	}
	if err := groups.Err(); err != nil {
		return nil, err
	}
	for _, a := range cat.Accounts {
		for _, groupID := range a.Groups {
			if g := cat.Groups[groupID]; g != nil {
				g.Accounts = append(g.Accounts, a.ID)
			}
		}
	}
	return cat, nil
}

type monitorGroup struct {
	ID       int64  `json:"id"`
	Platform string `json:"platform"`
	// Group names can contain operator supplied or customer data. Keep a stable,
	// useful display label without crossing that data boundary.
	Name string `json:"name"`
}

type monitorGroupStats struct {
	monitorGroup
	Serving         int              `json:"serving"`
	Accounts        int              `json:"accounts"`
	DeadLanes       int              `json:"dead_lanes"`
	DeadModels      []string         `json:"dead_models,omitempty"`
	FallbackLanes   int              `json:"fallback_lanes"`
	Guarded         int              `json:"guarded"`
	GuardedAccounts []monitorGuarded `json:"guarded_accounts"`
	Level           string           `json:"level"`
	Verdict         string           `json:"verdict"`
	Summary         string           `json:"summary"`
	Reasons         []string         `json:"reasons"`
	OK              int64            `json:"ok"`
	Fail            int64            `json:"fail"`
	Errors          int64            `json:"errors"`
	Limited         int64            `json:"limited"`
	NoAccount503    int64            `json:"no_account_503"`
	ClientTotal     int64            `json:"client_total"`
	ClientFailRate  float64          `json:"client_fail_rate"`
	TTFTMs          *float64         `json:"ttft_ms"`
	TPS             *float64         `json:"tps"`
	CacheRate       *float64         `json:"cache_rate"`
}

type monitorGuarded struct {
	AccountID int64    `json:"account_id"`
	Paused    bool     `json:"paused,omitempty"`
	Groups    int      `json:"groups,omitempty"`
	Models    []string `json:"models"`
}

type monitorPlatformStats struct {
	Platform    string         `json:"platform"`
	Accounts    int            `json:"accounts"`
	States      map[string]int `json:"states"`
	GroupsCount int            `json:"groups_count"`
	BadGroups   int            `json:"bad_groups"`
	WarnGroups  int            `json:"warn_groups"`
	OK          int64          `json:"ok"`
	Fail        int64          `json:"fail"`
}

type monitorOverview struct {
	Apply             bool                    `json:"apply"`
	AsOf              time.Time               `json:"as_of"`
	WindowSec         int                     `json:"window_sec"`
	Platforms         []*monitorPlatformStats `json:"platforms"`
	Groups            []monitorGroupStats     `json:"groups"`
	Guarded           []monitorGuarded        `json:"guarded"`
	ServingAccountIDs []int64                 `json:"serving_account_ids"`
	Incidents         []monitorIncident       `json:"incidents"`
}

func monitorGroupLevel(g OverviewGroup) (string, string) {
	if g.Level == "bad" || g.Level == "warn" || g.Level == "good" || g.Level == "idle" {
		return g.Level, g.Verdict
	}
	if g.DeadLanes > 0 || g.NoAccount503 > 0 || g.Errors > 0 {
		return "bad", "需处理"
	}
	if g.Fail > 0 || g.Limited > 0 || g.TTFTAlert || g.TPSAlert || g.CacheAlert {
		return "warn", "需关注"
	}
	if g.ClientTotal == 0 {
		return "idle", "暂无流量"
	}
	return "good", "正常"
}

func safeModelList(models []string) []string {
	out := make([]string, 0, len(models))
	for _, model := range models {
		if model == "" || len(model) > 96 {
			continue
		}
		valid := true
		for _, r := range model {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':') {
				valid = false
				break
			}
		}
		if valid {
			out = append(out, model)
		}
	}
	return out
}

func safeReasonCodes(g OverviewGroup) []string {
	var out []string
	if g.DeadLanes > 0 {
		out = append(out, "dead_lanes")
	}
	if g.FallbackLanes > 0 {
		out = append(out, "fallback_lanes")
	}
	if g.Errors > 0 {
		out = append(out, "errors")
	}
	if g.Limited > 0 {
		out = append(out, "limited")
	}
	if g.NoAccount503 > 0 {
		out = append(out, "no_account_503")
	}
	return out
}

func projectGuarded(xs []GuardedAcc) []monitorGuarded {
	out := make([]monitorGuarded, 0, len(xs))
	for _, x := range xs {
		out = append(out, monitorGuarded{AccountID: x.AccountID, Paused: x.Paused, Groups: x.Groups, Models: safeModelList(x.Models)})
	}
	return out
}

func (s *Service) scopedOverview(ctx context.Context, win int) (*monitorOverview, error) {
	st, err := s.monitorState(ctx)
	if err != nil {
		return nil, err
	}
	page, err := NewRepository(s.DB).incidentSnapshots(ctx, 0, 0, false, "")
	if err != nil {
		return nil, err
	}
	out := &monitorOverview{Apply: st.cfg.Apply, AsOf: st.now, WindowSec: win, Platforms: []*monitorPlatformStats{}, Groups: []monitorGroupStats{}, Guarded: []monitorGuarded{}, ServingAccountIDs: []int64{}, Incidents: projectIncidents(page.Items)}
	var narrow *narrowWindowData
	if win != 86400 {
		out.AsOf = effectiveNow(st)
		narrow, err = s.loadNarrowWindowCached(ctx, st, win, out.AsOf)
		if err != nil {
			return nil, err
		}
	}
	byPlatform := map[string]*monitorPlatformStats{}
	platform := func(id string) *monitorPlatformStats {
		if byPlatform[id] == nil {
			byPlatform[id] = &monitorPlatformStats{Platform: id, States: map[string]int{}}
			out.Platforms = append(out.Platforms, byPlatform[id])
		}
		return byPlatform[id]
	}
	for _, a := range st.serving("") {
		out.ServingAccountIDs = append(out.ServingAccountIDs, a.ID)
		platform(a.Platform).Accounts++
	}
	byAcc, _ := ruleCounts(st.rules)
	states := accountStates(st, s.allocationOf(st), byAcc)
	for _, a := range st.serving("") {
		platform(a.Platform).States[states[a.ID]]++
	}
	al := s.allocationOf(st)
	guarded := guardedByGroup(al)
	guardedAll := map[int64]*GuardedAcc{}
	for _, id := range st.cat.GroupIDs {
		g := st.cat.Groups[id]
		if !g.Active() {
			continue
		}
		var row OverviewGroup
		populateOverviewGroupMetrics(&row, collectGroupMetricsInput(st, narrow, id, win))
		row.ID, row.Platform = id, g.Platform
		row.Guarded = len(guarded[id])
		row.GuardedAccounts = guardedList(guarded[id])
		for accountID, item := range guarded[id] {
			all := guardedAll[accountID]
			if all == nil {
				all = &GuardedAcc{AccountID: accountID, Models: []string{}}
				guardedAll[accountID] = all
			}
			all.Paused = all.Paused || item.Paused
			all.Groups++
			for _, model := range item.Models {
				if !slices.Contains(all.Models, model) {
					all.Models = append(all.Models, model)
				}
			}
		}
		populateGroupLanesSummary(&row, al, id)
		for _, accountID := range g.Accounts {
			account := st.cat.Accounts[accountID]
			if account == nil || !account.Serving() {
				continue
			}
			row.Accounts++
			row.Serving++
		}
		level, verdict := monitorGroupLevel(row)
		out.Groups = append(out.Groups, monitorGroupStats{
			monitorGroup: monitorGroup{ID: id, Platform: g.Platform, Name: "分组 #" + strconv.FormatInt(id, 10)},
			Serving:      row.Serving, Accounts: row.Accounts, DeadLanes: row.DeadLanes,
			DeadModels: safeModelList(row.DeadModels), FallbackLanes: row.FallbackLanes, Guarded: row.Guarded,
			GuardedAccounts: projectGuarded(row.GuardedAccounts), Level: level, Verdict: verdict, Summary: verdict, Reasons: safeReasonCodes(row),
			OK: row.OK, Fail: row.Fail, Errors: row.Errors, Limited: row.Limited, NoAccount503: row.NoAccount503,
			ClientTotal: row.ClientTotal, ClientFailRate: row.ClientFailRate, TTFTMs: row.TTFTMs, TPS: row.TPS, CacheRate: row.CacheRate,
		})
		p := platform(g.Platform)
		p.GroupsCount++
		if level == "bad" {
			p.BadGroups++
		} else if level == "warn" {
			p.WarnGroups++
		}
		p.OK += row.OK
		p.Fail += row.Fail
	}
	allGuarded := make([]GuardedAcc, 0, len(guardedAll))
	for _, item := range guardedAll {
		allGuarded = append(allGuarded, *item)
	}
	sort.Slice(allGuarded, func(i, j int) bool { return allGuarded[i].AccountID < allGuarded[j].AccountID })
	out.Guarded = projectGuarded(allGuarded)
	sort.Slice(out.Platforms, func(i, j int) bool { return out.Platforms[i].Platform < out.Platforms[j].Platform })
	return out, nil
}

type monitorAccount struct {
	ID          int64           `json:"id"`
	Name        string          `json:"name"`
	Platform    string          `json:"platform"`
	Serving     bool            `json:"serving"`
	Schedulable bool            `json:"schedulable"`
	State       string          `json:"state"`
	Gate        *GateBrief      `json:"gate,omitempty"`
	Billing     *monitorBilling `json:"billing,omitempty"`
	Groups      []int64         `json:"group_ids"`
	Cols        Cols            `json:"cols"`
	Bars        []monitorSlot   `json:"bars"`
	Needs       bool            `json:"needs"`
	Incidents   []IncidentHint  `json:"incidents"`
}

type monitorBilling struct {
	Balance     *float64   `json:"balance,omitempty"`
	BurnPerHour *float64   `json:"burn_per_hour,omitempty"`
	HoursLeft   *float64   `json:"hours_left,omitempty"`
	Empty       bool       `json:"empty,omitempty"`
	BalanceAt   *time.Time `json:"balance_at,omitempty"`
}

type monitorSlot struct {
	T      int64  `json:"t"`
	N      int64  `json:"n"`
	Failed int64  `json:"failed,omitempty"`
	Status Status `json:"status"`
	Score  *int   `json:"score"`
}

type monitorBoard struct {
	Apply    bool             `json:"apply"`
	Now      time.Time        `json:"now"`
	Accounts []monitorAccount `json:"accounts"`
	Groups   []monitorGroup   `json:"groups"`
}

func (s *Service) scopedBoard(ctx context.Context, g Gran) (*monitorBoard, error) {
	st, err := s.monitorState(ctx)
	if err != nil {
		return nil, err
	}
	page, err := NewRepository(s.DB).incidentSnapshots(ctx, 0, 0, false, "")
	if err != nil {
		return nil, err
	}
	out := &monitorBoard{Apply: st.cfg.Apply, Now: st.now, Accounts: []monitorAccount{}, Groups: []monitorGroup{}}
	accounts := st.allAccounts()
	hints := make([]AccountRow, len(accounts))
	for i, a := range accounts {
		hints[i].ID = a.ID
	}
	attachIncidents(hints, page.Items)
	byAcc, _ := ruleCounts(st.rules)
	states := accountStates(st, s.allocationOf(st), byAcc)
	var billings map[int64]BillingSummary
	if s.Billing != nil {
		billings, _ = s.Billing.Summaries(ctx)
	}
	var gateCfg GateConfig
	if s.GateLayer != nil {
		gateCfg = s.GateLayer.Config()
	}
	used := map[int64]bool{}
	for i, a := range accounts {
		filter := TFilter{Account: a.ID}
		row := monitorAccount{ID: a.ID, Name: "账号 #" + strconv.FormatInt(a.ID, 10), Platform: a.Platform, Serving: a.Serving(), Schedulable: a.Schedulable, State: states[a.ID],
			Groups: a.Groups, Cols: st.cols(filter), Needs: hints[i].Needs, Incidents: hints[i].Incidents}
		if s.GateLayer != nil {
			if gate, ok := s.GateLayer.State(a.ID); ok {
				row.Gate = &GateBrief{Blocked: gate.Blocked(st.now, gateCfg), Kind: gate.Kind, State: gate.State, Acked: gate.AckUntil != nil && gate.AckUntil.After(st.now), Source: gate.Source, ObservedAt: &gate.ObservedAt, AckUntil: gate.AckUntil}
			}
		}
		if b, ok := billings[a.ID]; ok {
			row.Billing = &monitorBilling{Balance: b.Balance, BurnPerHour: b.BurnPerHour, HoursLeft: b.HoursLeft, Empty: b.Empty, BalanceAt: b.BalanceAt}
		}
		for _, slot := range st.health.Timeline(st.tr, filter, g, slotsFor(g, 24)) {
			row.Bars = append(row.Bars, monitorSlot{T: slot.T, N: slot.N, Failed: slot.Failed, Status: slot.Status, Score: slot.Score})
		}
		out.Accounts = append(out.Accounts, row)
		for _, id := range a.Groups {
			used[id] = true
		}
	}
	for _, id := range st.cat.GroupIDs {
		if used[id] {
			out.Groups = append(out.Groups, monitorGroup{ID: id, Platform: st.cat.Groups[id].Platform, Name: "分组 #" + strconv.FormatInt(id, 10)})
		}
	}
	return out, nil
}
