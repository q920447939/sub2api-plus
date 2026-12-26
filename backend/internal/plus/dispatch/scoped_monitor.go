package dispatch

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lib/pq"
)

var (
	credentialLikeLabel = regexp.MustCompile(`(?i)(?:^(?:sk|rk|pk|adm_sc)[-_]|[a-z0-9]*(?:api[_-]?key|secret|password|bearer|token)[-_: =]+[a-z0-9_-]{6,}|^eyJ[\w-]+\.[\w-]+\.)`)
	rawSecretBlobLabel  = regexp.MustCompile(`^[A-Za-z0-9_+/=-]{36,}$`)
)

// safeDirectoryName keeps operator-authored account and group display names
// (including email remarks with '@' and non-scheme '//' separators) while
// guarding against control characters, URL schemes, and pasted credentials.
func safeDirectoryName(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 96 {
		return fallback
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return fallback
		}
	}
	if strings.Contains(s, "://") {
		return fallback
	}
	if credentialLikeLabel.MatchString(s) {
		return fallback
	}
	if rawSecretBlobLabel.MatchString(s) && strings.ContainsAny(s, "0123456789") {
		return fallback
	}
	return s
}

// cachedMonitorCatalog returns a sanitized in-memory Catalog from existing
// caches without issuing any SQL queries, or nil if no catalog is cached yet.
func (s *Service) cachedMonitorCatalog() *Catalog {
	if s == nil {
		return nil
	}
	now := time.Now()
	s.diagMu.Lock()
	if s.diagTTLs != nil {
		if raw, ok := s.diagTTLs["monitor|state"]; ok {
			if e, okE := raw.(diagCacheEntry); okE && now.Before(e.expiresAt) {
				if st, okSt := e.val.(*state); okSt && st != nil && st.cat != nil {
					s.diagMu.Unlock()
					return st.cat
				}
			}
		}
	}
	s.diagMu.Unlock()

	rawCat := s.Snap.CachedCatalog()
	if rawCat == nil {
		return nil
	}
	cat := &Catalog{
		Accounts:         make(map[int64]*CatAccount, len(rawCat.Accounts)),
		Groups:           make(map[int64]*CatGroup, len(rawCat.Groups)),
		ArchivedAccounts: make(map[int64]string, len(rawCat.ArchivedAccounts)),
		ArchivedGroups:   make(map[int64]string, len(rawCat.ArchivedGroups)),
	}
	for id, name := range rawCat.ArchivedAccounts {
		cat.ArchivedAccounts[id] = safeDirectoryName(name, "账号 #"+strconv.FormatInt(id, 10))
	}
	for id, name := range rawCat.ArchivedGroups {
		cat.ArchivedGroups[id] = safeDirectoryName(name, "分组 #"+strconv.FormatInt(id, 10))
	}
	for id, a := range rawCat.Accounts {
		if a == nil {
			continue
		}
		cat.Accounts[id] = &CatAccount{
			ID:       a.ID,
			Name:     safeDirectoryName(a.Name, "账号 #"+strconv.FormatInt(a.ID, 10)),
			Platform: monitorPlatform(a.Platform),
		}
	}
	for id, g := range rawCat.Groups {
		if g == nil {
			continue
		}
		cat.Groups[id] = &CatGroup{
			ID:       g.ID,
			Name:     safeDirectoryName(g.Name, "分组 #"+strconv.FormatInt(g.ID, 10)),
			Platform: monitorPlatform(g.Platform),
		}
	}
	return cat
}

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
	cat := &Catalog{
		Accounts:         map[int64]*CatAccount{},
		Groups:           map[int64]*CatGroup{},
		ArchivedAccounts: map[int64]string{},
		ArchivedGroups:   map[int64]string{},
	}
	rows, err := db.QueryContext(ctx, `SELECT a.id, COALESCE(a.name, ''), a.platform, CASE WHEN a.deleted_at IS NOT NULL THEN 'deleted' ELSE COALESCE(a.status, '') END, a.schedulable, a.created_at,
 ARRAY(SELECT ag.group_id FROM account_groups ag WHERE ag.account_id = a.id ORDER BY ag.group_id)
 FROM accounts a ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a CatAccount
		var rawName string
		var ids pq.Int64Array
		if err := rows.Scan(&a.ID, &rawName, &a.Platform, &a.Status, &a.Schedulable, &a.CreatedAt, &ids); err != nil {
			return nil, err
		}
		a.Name = safeDirectoryName(rawName, "账号 #"+strconv.FormatInt(a.ID, 10))
		if a.Status == "deleted" {
			cat.ArchivedAccounts[a.ID] = a.Name
			continue
		}
		a.Platform = monitorPlatform(a.Platform)
		a.Groups = []int64(ids)
		cat.Accounts[a.ID] = &a
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	groups, err := db.QueryContext(ctx, `SELECT id, COALESCE(name, ''), platform, COALESCE(CASE WHEN deleted_at IS NOT NULL THEN 'deleted' ELSE status END, 'active') FROM groups ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer groups.Close()
	for groups.Next() {
		var g CatGroup
		var rawName string
		if err := groups.Scan(&g.ID, &rawName, &g.Platform, &g.Status); err != nil {
			return nil, err
		}
		g.Name = safeDirectoryName(rawName, "分组 #"+strconv.FormatInt(g.ID, 10))
		if g.Status == "deleted" {
			cat.ArchivedGroups[g.ID] = g.Name
			continue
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
	Name     string `json:"name"`
}

type monitorGroupStats struct {
	monitorGroup
	Strategy        string              `json:"strategy,omitempty"`
	Serving         int                 `json:"serving"`
	Accounts        int                 `json:"accounts"`
	BlockedAccounts int                 `json:"blocked_accounts"`
	ZeroAccounts    int                 `json:"zero_accounts"`
	DeadLanes       int                 `json:"dead_lanes"`
	DeadModels      []string            `json:"dead_models,omitempty"`
	FallbackLanes   int                 `json:"fallback_lanes"`
	Guarded         int                 `json:"guarded"`
	GuardedAccounts []monitorGuarded    `json:"guarded_accounts"`
	Level           string              `json:"level"`
	Verdict         string              `json:"verdict"`
	Summary         string              `json:"summary"`
	Reasons         []string            `json:"reasons"`
	OK              int64               `json:"ok"`
	Fail            int64               `json:"fail"`
	Errors          int64               `json:"errors"`
	Limited         int64               `json:"limited"`
	NoAccount503    int64               `json:"no_account_503"`
	ClientTotal     int64               `json:"client_total"`
	ClientFail      int64               `json:"client_fail"`
	ClientFailRate  float64             `json:"client_fail_rate"`
	TTFTMs          *float64            `json:"ttft_ms"`
	TTFTSamples     int64               `json:"ttft_samples,omitempty"`
	TTFTAlert       bool                `json:"ttft_alert,omitempty"`
	TTFTAlertText   string              `json:"ttft_alert_text,omitempty"`
	TPS             *float64            `json:"tps"`
	TPSSamples      int64               `json:"tps_samples,omitempty"`
	TPSAlert        bool                `json:"tps_alert,omitempty"`
	TPSAlertText    string              `json:"tps_alert_text,omitempty"`
	CacheRate       *float64            `json:"cache_rate"`
	CacheRead       int64               `json:"cache_read,omitempty"`
	CacheAlert      bool                `json:"cache_alert,omitempty"`
	CacheAlertText  string              `json:"cache_alert_text,omitempty"`
	CacheSpreadText string              `json:"cache_spread_text,omitempty"`
	TopModels       []OverviewModelStat `json:"top_models,omitempty"`
}

type monitorGuarded struct {
	AccountID   int64    `json:"account_id"`
	AccountName string   `json:"account_name,omitempty"`
	Platform    string   `json:"platform,omitempty"`
	Paused      bool     `json:"paused,omitempty"`
	Groups      int      `json:"groups,omitempty"`
	Models      []string `json:"models"`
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
	Names             NameMap                 `json:"names"`
}

func safeModelList(models []string) []string {
	out := make([]string, 0, len(models))
	for _, model := range models {
		if isCanonicalModelID(model) {
			out = append(out, model)
		}
	}
	return out
}

func sanitizeMetricsInputModels(in overviewMetricsInput) overviewMetricsInput {
	cleanAgg := func(src map[string]Agg) map[string]Agg {
		dst := make(map[string]Agg, len(src))
		for m, v := range src {
			if isCanonicalModelID(m) {
				dst[m] = v
			}
		}
		return dst
	}
	cleanSamples := func(src map[string][]weightedSample) map[string][]weightedSample {
		dst := make(map[string][]weightedSample, len(src))
		for m, v := range src {
			if isCanonicalModelID(m) {
				dst[m] = v
			}
		}
		return dst
	}
	in.CurByModel = cleanAgg(in.CurByModel)
	in.BaseByModel = cleanAgg(in.BaseByModel)
	in.CurTTFTByModel = cleanSamples(in.CurTTFTByModel)
	in.BaseTTFTByModel = cleanSamples(in.BaseTTFTByModel)
	return in
}

func projectGuarded(xs []GuardedAcc, cat *Catalog) []monitorGuarded {
	out := make([]monitorGuarded, 0, len(xs))
	for _, x := range xs {
		var name, plat string
		if cat != nil {
			if a := cat.Accounts[x.AccountID]; a != nil {
				name = a.Name
				plat = a.Platform
			}
		}
		if plat == "" {
			plat = monitorPlatform(x.Platform)
		}
		out = append(out, monitorGuarded{
			AccountID:   x.AccountID,
			AccountName: name,
			Platform:    plat,
			Paused:      x.Paused,
			Groups:      x.Groups,
			Models:      safeModelList(x.Models),
		})
	}
	return out
}

func (s *Service) scopedOverview(ctx context.Context, win int) (*monitorOverview, error) {
	win = normalizeWindowSec(win)
	st, err := s.monitorState(ctx)
	if err != nil {
		return nil, err
	}
	page, err := NewRepository(s.DB).incidentSnapshots(ctx, 0, 0, false, "")
	if err != nil {
		return nil, err
	}
	out := &monitorOverview{
		Apply:             st.cfg.Apply,
		AsOf:              effectiveNow(st),
		WindowSec:         win,
		Platforms:         []*monitorPlatformStats{},
		Groups:            []monitorGroupStats{},
		Guarded:           []monitorGuarded{},
		ServingAccountIDs: []int64{},
		Incidents:         projectIncidentsWithCatalog(page.Items, st.cat),
		Names:             st.names(),
	}
	var narrow *narrowWindowData
	if win != 86400 {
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
	al := s.allocationOf(st)
	byAcc, byGroup := ruleCounts(st.rules)
	states := accountStates(st, al, byAcc)
	for _, a := range st.serving("") {
		out.ServingAccountIDs = append(out.ServingAccountIDs, a.ID)
		p := platform(a.Platform)
		p.Accounts++
		p.States[states[a.ID]]++
	}

	var gateCfg GateConfig
	var gateStates map[int64]GateState
	hasGate := s.GateLayer != nil
	if hasGate {
		gateCfg = s.GateLayer.Config()
		gateStates = s.GateLayer.States()
	}

	guarded := guardedByGroup(al)
	guardedAll := map[int64]*GuardedAcc{}
	for _, id := range st.cat.GroupIDs {
		g := st.cat.Groups[id]
		if !g.Active() {
			continue
		}
		row := OverviewGroup{
			ID:              id,
			Name:            g.Name,
			Platform:        g.Platform,
			Guarded:         len(guarded[id]),
			GuardedAccounts: guardedList(guarded[id]),
			TopModels:       []OverviewModelStat{},
			Reasons:         []string{},
		}
		if st.cfg.Auto.Enabled {
			row.Strategy = st.cfg.Auto.StrategyFor(id)
		}
		for accountID, item := range guarded[id] {
			all := guardedAll[accountID]
			if all == nil {
				all = &GuardedAcc{AccountID: accountID, Models: []string{}}
				if a := st.cat.Accounts[accountID]; a != nil {
					all.Platform = a.Platform
				}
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
		row.DeadModels = safeModelList(row.DeadModels)
		servingTotal := 0
		for _, accountID := range g.Accounts {
			account := st.cat.Accounts[accountID]
			if account == nil || !account.Serving() {
				continue
			}
			servingTotal++
			okServ, _ := s.groupAccountStatus(st, al, id, account, gateCfg, gateStates, hasGate)
			if !okServ {
				row.BlockedAccounts++
				continue
			}
			if byGroup[groupAcc{id, accountID}].mostlyZero() {
				row.ZeroAccounts++
				continue
			}
			row.Serving++
		}
		row.Accounts = servingTotal
		populateOverviewGroupMetrics(&row, sanitizeMetricsInputModels(collectGroupMetricsInput(st, narrow, id, win)))
		judgeOverviewGroup(&row)
		if row.Reasons == nil {
			row.Reasons = []string{}
		}
		out.Groups = append(out.Groups, monitorGroupStats{
			monitorGroup:    monitorGroup{ID: id, Platform: g.Platform, Name: g.Name},
			Strategy:        row.Strategy,
			Serving:         row.Serving,
			Accounts:        row.Accounts,
			BlockedAccounts: row.BlockedAccounts,
			ZeroAccounts:    row.ZeroAccounts,
			DeadLanes:       row.DeadLanes,
			DeadModels:      row.DeadModels,
			FallbackLanes:   row.FallbackLanes,
			Guarded:         row.Guarded,
			GuardedAccounts: projectGuarded(row.GuardedAccounts, st.cat),
			Level:           row.Level,
			Verdict:         row.Verdict,
			Summary:         row.Summary,
			Reasons:         row.Reasons,
			OK:              row.OK,
			Fail:            row.Fail,
			Errors:          row.Errors,
			Limited:         row.Limited,
			NoAccount503:    row.NoAccount503,
			ClientTotal:     row.ClientTotal,
			ClientFail:      row.ClientFail,
			ClientFailRate:  row.ClientFailRate,
			TTFTMs:          row.TTFTMs,
			TTFTSamples:     row.TTFTSamples,
			TTFTAlert:       row.TTFTAlert,
			TTFTAlertText:   row.TTFTAlertText,
			TPS:             row.TPS,
			TPSSamples:      row.TPSSamples,
			TPSAlert:        row.TPSAlert,
			TPSAlertText:    row.TPSAlertText,
			CacheRate:       row.CacheRate,
			CacheRead:       row.CacheRead,
			CacheAlert:      row.CacheAlert,
			CacheAlertText:  row.CacheAlertText,
			CacheSpreadText: row.CacheSpreadText,
			TopModels:       row.TopModels,
		})
		p := platform(g.Platform)
		p.GroupsCount++
		if row.Level == "bad" {
			p.BadGroups++
		} else if row.Level == "warn" {
			p.WarnGroups++
		}
		p.OK += row.OK
		p.Fail += row.Fail
	}
	sort.SliceStable(out.Groups, func(i, j int) bool {
		x, y := out.Groups[i], out.Groups[j]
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
	allGuarded := guardedList(guardedAll)
	out.Guarded = projectGuarded(allGuarded, st.cat)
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
	return out, nil
}

type monitorAccount struct {
	ID            int64           `json:"id"`
	Name          string          `json:"name"`
	Platform      string          `json:"platform"`
	AccountStatus string          `json:"account_status,omitempty"`
	Serving       bool            `json:"serving"`
	Schedulable   bool            `json:"schedulable"`
	State         string          `json:"state"`
	FailReason    string          `json:"fail_reason,omitempty"`
	Gate          *GateBrief      `json:"gate,omitempty"`
	Billing       *monitorBilling `json:"billing,omitempty"`
	Groups        []int64         `json:"group_ids"`
	GroupNames    []string        `json:"group_names,omitempty"`
	Cols          Cols            `json:"cols"`
	Bars          []monitorSlot   `json:"bars"`
	Needs         bool            `json:"needs"`
	Incidents     []IncidentHint  `json:"incidents"`
	LastAt        *time.Time      `json:"last_at,omitempty"`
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
	out := &monitorBoard{Apply: st.cfg.Apply, Now: effectiveNow(st), Accounts: []monitorAccount{}, Groups: []monitorGroup{}}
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
		row := monitorAccount{
			ID:            a.ID,
			Name:          a.Name,
			Platform:      a.Platform,
			AccountStatus: a.Status,
			Serving:       a.Serving(),
			Schedulable:   a.Schedulable,
			State:         states[a.ID],
			Groups:        a.Groups,
			GroupNames:    st.cat.GroupNames(a.Groups),
			Cols:          st.cols(filter),
			Needs:         hints[i].Needs,
			Incidents:     hints[i].Incidents,
		}
		if s.GateLayer != nil {
			if gate, ok := s.GateLayer.State(a.ID); ok {
				blocked := gate.Blocked(st.now, gateCfg)
				row.Gate = &GateBrief{
					Blocked:    blocked,
					Kind:       gate.Kind,
					State:      gate.State,
					Acked:      gate.AckUntil != nil && gate.AckUntil.After(st.now),
					Source:     gate.Source,
					ObservedAt: &gate.ObservedAt,
					AckUntil:   gate.AckUntil,
				}
				if blocked {
					switch gate.Kind {
					case GateKindKey:
						row.FailReason = "key_invalid"
					case GateKindBalance:
						row.FailReason = "balance_empty"
					default:
						row.FailReason = "paused"
					}
				}
			}
		}
		if b, ok := billings[a.ID]; ok {
			row.Billing = &monitorBilling{Balance: b.Balance, BurnPerHour: b.BurnPerHour, HoursLeft: b.HoursLeft, Empty: b.Empty, BalanceAt: b.BalanceAt}
			if row.FailReason == "" && b.Empty {
				row.FailReason = "balance_empty"
			}
		}
		var latestSlot int64
		for _, slot := range st.health.Timeline(st.tr, filter, g, slotsFor(g, 24)) {
			row.Bars = append(row.Bars, monitorSlot{T: slot.T, N: slot.N, Failed: slot.Failed, Status: slot.Status, Score: slot.Score})
			if slot.N > 0 && slot.T > latestSlot {
				latestSlot = slot.T
			}
		}
		if latestSlot > 0 {
			ts := time.Unix(latestSlot, 0).UTC()
			row.LastAt = &ts
		}
		out.Accounts = append(out.Accounts, row)
		for _, id := range a.Groups {
			used[id] = true
		}
	}
	for _, id := range st.cat.GroupIDs {
		if used[id] {
			out.Groups = append(out.Groups, monitorGroup{ID: id, Platform: st.cat.Groups[id].Platform, Name: st.cat.Groups[id].Name})
		}
	}
	return out, nil
}
