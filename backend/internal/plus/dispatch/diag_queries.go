package dispatch

import (
	"context"
	"database/sql"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

const diagCacheTTL = 15 * time.Second
const diagQueryTimeout = 10 * time.Second

func diagQueryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	return context.WithTimeout(base, diagQueryTimeout)
}

type diagCacheEntry struct {
	expiresAt time.Time
	val       any
}

func (s *Service) diagCached(key string, fn func() (any, error)) (any, error) {
	if s == nil {
		return fn()
	}
	now := time.Now()
	s.diagMu.Lock()
	if s.diagTTLs != nil {
		if raw, ok := s.diagTTLs[key]; ok {
			if e, okE := raw.(diagCacheEntry); okE && now.Before(e.expiresAt) {
				s.diagMu.Unlock()
				return e.val, nil
			}
		}
	}
	s.diagMu.Unlock()

	returnValue, err, _ := s.diagSF.Do(key, func() (any, error) {
		s.diagMu.Lock()
		if s.diagTTLs != nil {
			if raw, ok := s.diagTTLs[key]; ok {
				if e, okE := raw.(diagCacheEntry); okE && time.Now().Before(e.expiresAt) {
					s.diagMu.Unlock()
					return e.val, nil
				}
			}
		}
		s.diagMu.Unlock()

		res, err := fn()
		if err != nil {
			return nil, err
		}
		s.diagMu.Lock()
		if s.diagTTLs == nil {
			s.diagTTLs = map[string]any{}
		}
		if len(s.diagTTLs) > 256 {
			cur := time.Now()
			for k, raw := range s.diagTTLs {
				if e, okE := raw.(diagCacheEntry); !okE || !cur.Before(e.expiresAt) {
					delete(s.diagTTLs, k)
				}
			}
		}
		s.diagTTLs[key] = diagCacheEntry{expiresAt: time.Now().Add(diagCacheTTL), val: res}
		s.diagMu.Unlock()
		return res, nil
	})
	return returnValue, err
}

// narrowWindowData 窄时间片（15m / 1h）汇总数据与前 1h 缓存基线
type narrowWindowData struct {
	ByKey          map[TKey]Agg
	PrevCache      map[int64][2]int64 // groupID -> [prevCacheRead, prevCacheTotal]
	AccountReasons map[groupAcc]string
}

// WindowUserRow 窗口高消耗 / 高报错用户归因行
type WindowUserRow struct {
	UserID      int64   `json:"user_id"`
	Email       string  `json:"email"`
	Username    string  `json:"username"`
	Requests    int64   `json:"requests"`
	Errors      int64   `json:"errors"`
	ErrorRate   float64 `json:"error_rate"`
	TotalTokens int64   `json:"total_tokens"`
	CostUSD     float64 `json:"cost_usd"`
}

func ratePct(n, d int64) float64 {
	if d <= 0 || n <= 0 {
		return 0
	}
	return round1(float64(n) * 100 / float64(d))
}

func v2ReasonLabel(cat string) string {
	switch cat {
	case "content_policy":
		return "内容安全拦截"
	case "authentication":
		return "鉴权失败"
	case "quota_or_balance":
		return "余额不足"
	case "upstream_forbidden":
		return "上游拒绝（403）"
	case "rate_or_capacity":
		return "限流"
	case "timeout":
		return "超时"
	case "transport_or_stream":
		return "连接中断"
	case "upstream_5xx":
		return "上游 5xx"
	case "account_pool_unavailable":
		return "无可用账号"
	default:
		return "上游报错"
	}
}

type reasonStat struct {
	total      int64
	clientFail int64
}

type reasonCounter struct {
	preferred map[groupAcc]map[string]reasonStat
	fallback  map[groupAcc]map[string]reasonStat
}

func newReasonCounter() *reasonCounter {
	return &reasonCounter{
		preferred: map[groupAcc]map[string]reasonStat{},
		fallback:  map[groupAcc]map[string]reasonStat{},
	}
}

func hopAuthReason(h hopOutcome, catV2 string) (string, bool) {
	switch h.Status {
	case 401:
		return "鉴权失败", true
	case 402:
		return "余额不足", true
	case 403:
		return "上游拒绝（403）", true
	}
	if h.Scope == "account_auth" {
		return "鉴权失败", true
	}
	switch catV2 {
	case "authentication", "quota_or_balance", "upstream_forbidden":
		return v2ReasonLabel(catV2), true
	}
	return "", false
}

func addReasonStat(dst map[groupAcc]map[string]reasonStat, k groupAcc, label string, isClientFail bool) {
	m := dst[k]
	if m == nil {
		m = map[string]reasonStat{}
		dst[k] = m
	}
	st := m[label]
	st.total++
	if isClientFail {
		st.clientFail++
	}
	m[label] = st
}

func (rc *reasonCounter) add(groupID, accountID int64, h hopOutcome, catV2 string, isClientFail bool) {
	if accountID <= 0 {
		return
	}
	k := groupAcc{group: groupID, account: accountID}
	reason, counts := runtime.Classify(runtime.Upstream{
		Status:  h.Status,
		Kind:    h.Kind,
		Scope:   h.Scope,
		Message: h.Message,
		Code:    h.Code,
		Type:    h.Type,
	})
	if counts && reason != "" {
		addReasonStat(rc.preferred, k, reason, isClientFail)
		return
	}
	if authLabel, ok := hopAuthReason(h, catV2); ok {
		addReasonStat(rc.preferred, k, authLabel, isClientFail)
		return
	}
	fb := v2ReasonLabel(catV2)
	if fb == "" {
		fb = "上游报错"
	}
	addReasonStat(rc.fallback, k, fb, isClientFail)
}

func pickTopReason(m map[string]reasonStat) string {
	var best string
	var bestSt reasonStat
	for r, st := range m {
		if st.total > bestSt.total ||
			(st.total == bestSt.total && st.clientFail > bestSt.clientFail) ||
			(st.total == bestSt.total && st.clientFail == bestSt.clientFail && (best == "" || r < best)) {
			best, bestSt = r, st
		}
	}
	return best
}

func (rc *reasonCounter) topByGroupAcc() map[groupAcc]string {
	out := map[groupAcc]string{}
	for k, m := range rc.fallback {
		out[k] = pickTopReason(m)
	}
	for k, m := range rc.preferred {
		if r := pickTopReason(m); r != "" {
			out[k] = r
		}
	}
	return out
}

const narrowUsageSQL = `
WITH cur AS (
  SELECT group_id, account_id, COALESCE(NULLIF(requested_model, ''), model) AS model,
         COUNT(*) FILTER (WHERE created_at >= $2 AND created_at < $3) AS n,
         percentile_cont(0.9) WITHIN GROUP (ORDER BY first_token_ms)
           FILTER (WHERE created_at >= $2 AND created_at < $3 AND stream AND first_token_ms IS NOT NULL) AS p90,
         COUNT(*) FILTER (WHERE created_at >= $2 AND created_at < $3 AND stream AND first_token_ms IS NOT NULL) AS tn,
         percentile_cont(0.5) WITHIN GROUP (ORDER BY first_token_ms)
           FILTER (WHERE created_at >= $2 AND created_at < $3 AND stream AND first_token_ms IS NOT NULL) AS p50,
         COALESCE(SUM(output_tokens) FILTER (WHERE created_at >= $2 AND created_at < $3 AND stream AND output_tokens >= 50 AND duration_ms > COALESCE(first_token_ms, 0)), 0) AS ot,
         COALESCE(SUM(duration_ms - COALESCE(first_token_ms, 0)) FILTER (WHERE created_at >= $2 AND created_at < $3 AND stream AND output_tokens >= 50 AND duration_ms > COALESCE(first_token_ms, 0)), 0) AS gm,
         COUNT(*) FILTER (WHERE created_at >= $2 AND created_at < $3 AND stream AND output_tokens >= 50 AND duration_ms > COALESCE(first_token_ms, 0)) AS tps_n,
         COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $2 AND created_at < $3), 0) AS cr,
         COALESCE(SUM(input_tokens + cache_read_tokens + cache_creation_tokens) FILTER (WHERE created_at >= $2 AND created_at < $3), 0) AS ct,
         COALESCE(SUM(cache_read_tokens) FILTER (WHERE created_at >= $1 AND created_at < $2), 0) AS prev_cr,
         COALESCE(SUM(input_tokens + cache_read_tokens + cache_creation_tokens) FILTER (WHERE created_at >= $1 AND created_at < $2), 0) AS prev_ct
  FROM usage_logs
  WHERE created_at >= $1 AND created_at < $3 AND group_id = ANY($4) AND account_id > 0
  GROUP BY 1, 2, 3
)
SELECT group_id, account_id, model, n, COALESCE(p90, 0), tn, COALESCE(p50, 0), ot, gm, tps_n, cr, ct, prev_cr, prev_ct
FROM cur
WHERE n > 0 OR prev_ct > 0`

const narrowErrSQL = `
SELECT o.group_id, COALESCE(o.account_id, 0),
       COALESCE(NULLIF(o.requested_model, ''), NULLIF(o.model, ''), '') AS model,
       COALESCE(o.status_code, 0), COALESCE(o.upstream_status_code, 0),
       COALESCE(o.error_type, ''), COALESCE(o.error_owner, ''), COALESCE(o.error_source, ''),
       COALESCE(o.error_phase, ''),
       left(CONCAT_WS(' ', NULLIF(o.error_message, ''), NULLIF(o.upstream_error_message, ''), NULLIF(o.upstream_error_detail, ''), NULLIF(o.error_body, '')), 4000),
       COALESCE(o.upstream_error_message, ''), COALESCE(o.error_message, ''),
       COALESCE(o.upstream_errors, '[]'::jsonb)::text
FROM ops_error_logs o
WHERE o.created_at >= $1 AND o.created_at < $2 AND o.group_id = ANY($3) AND` + opsErrFilterSQL

func queryNarrowWindow(ctx context.Context, db *sql.DB, from, to time.Time, groupIDs []int64, ignored []string) (*narrowWindowData, error) {
	out := &narrowWindowData{
		ByKey:          map[TKey]Agg{},
		PrevCache:      map[int64][2]int64{},
		AccountReasons: map[groupAcc]string{},
	}
	if db == nil || len(groupIDs) == 0 {
		return out, nil
	}
	baseFrom := from.Add(-time.Hour)
	rows, err := db.QueryContext(ctx, narrowUsageSQL, baseFrom, from, to, pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			k              TKey
			a              Agg
			prevCR, prevCT int64
		)
		if err := rows.Scan(&k.Group, &k.Account, &k.Model, &a.Requests, &a.TTFTP90, &a.TTFTN,
			&a.TTFTP50, &a.OutTokens, &a.GenMs, &a.TPSN, &a.CacheRead, &a.CacheTotal, &prevCR, &prevCT); err != nil {
			return nil, err
		}
		a.P50N = a.TTFTN
		if a.Requests > 0 || a.TTFTN > 0 || a.CacheTotal > 0 || a.TPSN > 0 {
			out.ByKey[k] = out.ByKey[k].Add(a)
		}
		if prevCT > 0 || prevCR > 0 {
			pc := out.PrevCache[k.Group]
			pc[0] += prevCR
			pc[1] += prevCT
			out.PrevCache[k.Group] = pc
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	skip := map[string]bool{}
	for _, c := range ignored {
		skip[c] = true
	}
	erows, err := db.QueryContext(ctx, narrowErrSQL, from, to, pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = erows.Close() }()
	rc := newReasonCounter()
	for erows.Next() {
		var r opsErrRow
		if err := erows.Scan(&r.GroupID, &r.AccountID, &r.Model, &r.StatusCode, &r.UpstreamStatusCode,
			&r.ErrorType, &r.ErrorOwner, &r.ErrorSource, &r.ErrorPhase, &r.Message,
			&r.UpstreamErrMsg, &r.ErrorMsg, &r.UpstreamErrorsRaw); err != nil {
			return nil, err
		}
		cl := classifyOpsErrRow(r, skip)
		if !cl.Kept {
			continue
		}
		if cl.ClientAgg != (Agg{}) {
			ck := TKey{Group: r.GroupID, Account: cl.ClientAccID, Model: r.Model}
			out.ByKey[ck] = out.ByKey[ck].Add(cl.ClientAgg)
		}
		for _, h := range cl.Hops {
			hk := TKey{Group: r.GroupID, Account: h.AccountID, Model: r.Model}
			out.ByKey[hk] = out.ByKey[hk].Add(h.Agg)
			rc.add(r.GroupID, h.AccountID, h, cl.CatV2, cl.IsClientFail)
		}
	}
	if err := erows.Err(); err != nil {
		return nil, err
	}
	out.AccountReasons = rc.topByGroupAcc()
	return out, nil
}

func (s *Service) loadNarrowWindowCached(ctx context.Context, st *state, windowSec int, to time.Time) (*narrowWindowData, error) {
	if s.DB == nil || st == nil || st.cat == nil || len(st.cat.GroupIDs) == 0 {
		return &narrowWindowData{
			ByKey:          map[TKey]Agg{},
			PrevCache:      map[int64][2]int64{},
			AccountReasons: map[groupAcc]string{},
		}, nil
	}
	from := to.Add(-time.Duration(windowSec) * time.Second)
	cacheKey := "narrow|" + itoa(int64(windowSec))
	raw, err := s.diagCached(cacheKey, func() (any, error) {
		qctx, cancel := diagQueryContext(ctx)
		defer cancel()
		return queryNarrowWindow(qctx, s.DB, from, to, st.cat.GroupIDs, st.health.Rules.IgnoredCategories)
	})
	if err != nil {
		return nil, err
	}
	data, _ := raw.(*narrowWindowData)
	if data == nil {
		return &narrowWindowData{
			ByKey:          map[TKey]Agg{},
			PrevCache:      map[int64][2]int64{},
			AccountReasons: map[groupAcc]string{},
		}, nil
	}
	return data, nil
}

// queryGroupAccountTopReasons 仅用于 24h 窗口下按 group_id + created_at 索引查询各账号最常见失败原因（含多跳展开）
func queryGroupAccountTopReasons(ctx context.Context, db *sql.DB, groupID int64, from, to time.Time, ignored []string) (map[int64]string, error) {
	out := map[int64]string{}
	if db == nil || groupID <= 0 {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, narrowErrSQL, from, to, pq.Array([]int64{groupID}))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	skip := map[string]bool{}
	for _, c := range ignored {
		skip[c] = true
	}
	rc := newReasonCounter()
	for rows.Next() {
		var r opsErrRow
		if err := rows.Scan(&r.GroupID, &r.AccountID, &r.Model, &r.StatusCode, &r.UpstreamStatusCode,
			&r.ErrorType, &r.ErrorOwner, &r.ErrorSource, &r.ErrorPhase, &r.Message,
			&r.UpstreamErrMsg, &r.ErrorMsg, &r.UpstreamErrorsRaw); err != nil {
			return nil, err
		}
		cl := classifyOpsErrRow(r, skip)
		if !cl.Kept {
			continue
		}
		for _, h := range cl.Hops {
			rc.add(groupID, h.AccountID, h, cl.CatV2, cl.IsClientFail)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for k, reason := range rc.topByGroupAcc() {
		if k.group == groupID {
			out[k.account] = reason
		}
	}
	return out, nil
}

func (s *Service) groupAccountTopReasonsCached(ctx context.Context, st *state, groupID int64, to time.Time) (map[int64]string, error) {
	if s.DB == nil || groupID <= 0 {
		return map[int64]string{}, nil
	}
	from := to.Add(-24 * time.Hour)
	key := "topreason|" + itoa(groupID)
	raw, err := s.diagCached(key, func() (any, error) {
		qctx, cancel := diagQueryContext(ctx)
		defer cancel()
		return queryGroupAccountTopReasons(qctx, s.DB, groupID, from, to, st.health.Rules.IgnoredCategories)
	})
	if err != nil {
		return nil, err
	}
	m, _ := raw.(map[int64]string)
	if m == nil {
		return map[int64]string{}, nil
	}
	return m, nil
}

const windowUsersUsageSQL = `
SELECT user_id,
       COUNT(*) AS requests,
       COALESCE(SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS total_tokens,
       COALESCE(SUM(actual_cost), 0)::double precision AS cost_usd
FROM usage_logs
WHERE group_id = $1 AND created_at >= $2 AND created_at < $3 AND user_id > 0
GROUP BY user_id`

const windowUsersErrSQL = `
SELECT o.user_id,
       COALESCE(o.status_code, 0), COALESCE(o.upstream_status_code, 0),
       COALESCE(o.error_type, ''), COALESCE(o.error_owner, ''), COALESCE(o.error_source, ''),
       COALESCE(o.error_phase, ''),
       left(CONCAT_WS(' ', NULLIF(o.error_message, ''), NULLIF(o.upstream_error_message, ''), NULLIF(o.upstream_error_detail, ''), NULLIF(o.error_body, '')), 4000)
FROM ops_error_logs o
WHERE o.group_id = $1 AND o.created_at >= $2 AND o.created_at < $3 AND o.user_id > 0 AND` + opsErrFilterSQL

func queryWindowUsers(ctx context.Context, db *sql.DB, groupID int64, from, to time.Time, ignored []string) ([]WindowUserRow, error) {
	if db == nil || groupID <= 0 {
		return []WindowUserRow{}, nil
	}
	byUser := map[int64]*WindowUserRow{}
	ensure := func(uid int64) *WindowUserRow {
		u := byUser[uid]
		if u == nil {
			u = &WindowUserRow{UserID: uid}
			byUser[uid] = u
		}
		return u
	}

	urows, err := db.QueryContext(ctx, windowUsersUsageSQL, groupID, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = urows.Close() }()
	for urows.Next() {
		var (
			uid    int64
			req    int64
			tokens int64
			cost   float64
		)
		if err := urows.Scan(&uid, &req, &tokens, &cost); err != nil {
			return nil, err
		}
		u := ensure(uid)
		u.Requests = req
		u.TotalTokens = tokens
		u.CostUSD = round4(cost)
	}
	if err := urows.Err(); err != nil {
		return nil, err
	}

	skip := map[string]bool{}
	for _, c := range ignored {
		skip[c] = true
	}
	erows, err := db.QueryContext(ctx, windowUsersErrSQL, groupID, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = erows.Close() }()
	for erows.Next() {
		var (
			uid int64
			r   opsErrRow
		)
		if err := erows.Scan(&uid, &r.StatusCode, &r.UpstreamStatusCode,
			&r.ErrorType, &r.ErrorOwner, &r.ErrorSource, &r.ErrorPhase, &r.Message); err != nil {
			return nil, err
		}
		cl := classifyOpsErrRow(r, skip)
		if cl.Kept && cl.IsClientFail {
			ensure(uid).Errors++
		}
	}
	if err := erows.Err(); err != nil {
		return nil, err
	}

	if len(byUser) == 0 {
		return []WindowUserRow{}, nil
	}

	all := make([]*WindowUserRow, 0, len(byUser))
	for _, u := range byUser {
		u.ErrorRate = ratePct(u.Errors, u.Requests+u.Errors)
		all = append(all, u)
	}

	// 取按 cost_usd 前 20 与按 errors 前 20 的并集（最多 40 条），让前端双子视图切换均有完整 Top 20
	byCost := append([]*WindowUserRow(nil), all...)
	sort.Slice(byCost, func(i, j int) bool {
		if byCost[i].CostUSD != byCost[j].CostUSD {
			return byCost[i].CostUSD > byCost[j].CostUSD
		}
		if byCost[i].Errors != byCost[j].Errors {
			return byCost[i].Errors > byCost[j].Errors
		}
		return byCost[i].UserID < byCost[j].UserID
	})
	byErr := append([]*WindowUserRow(nil), all...)
	sort.Slice(byErr, func(i, j int) bool {
		if byErr[i].Errors != byErr[j].Errors {
			return byErr[i].Errors > byErr[j].Errors
		}
		if byErr[i].CostUSD != byErr[j].CostUSD {
			return byErr[i].CostUSD > byErr[j].CostUSD
		}
		return byErr[i].UserID < byErr[j].UserID
	})

	picked := map[int64]*WindowUserRow{}
	for i := 0; i < len(byCost) && i < 20; i++ {
		picked[byCost[i].UserID] = byCost[i]
	}
	for i := 0; i < len(byErr) && i < 20; i++ {
		picked[byErr[i].UserID] = byErr[i]
	}

	ids := make([]int64, 0, len(picked))
	for id := range picked {
		ids = append(ids, id)
	}
	metaRows, err := db.QueryContext(ctx, `SELECT id, COALESCE(email, ''), COALESCE(username, '') FROM users WHERE id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = metaRows.Close() }()
	for metaRows.Next() {
		var (
			id              int64
			email, username string
		)
		if err := metaRows.Scan(&id, &email, &username); err != nil {
			return nil, err
		}
		if u := picked[id]; u != nil {
			u.Email = email
			u.Username = username
		}
	}
	if err := metaRows.Err(); err != nil {
		return nil, err
	}

	out := make([]WindowUserRow, 0, len(picked))
	for _, u := range picked {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CostUSD != out[j].CostUSD {
			return out[i].CostUSD > out[j].CostUSD
		}
		if out[i].Errors != out[j].Errors {
			return out[i].Errors > out[j].Errors
		}
		return out[i].UserID < out[j].UserID
	})
	return out, nil
}

func (s *Service) windowUsersCached(ctx context.Context, st *state, groupID int64, windowSec int, to time.Time) ([]WindowUserRow, error) {
	if s.DB == nil || groupID <= 0 {
		return []WindowUserRow{}, nil
	}
	from := to.Add(-time.Duration(windowSec) * time.Second)
	key := "wusers|" + itoa(groupID) + "|" + itoa(int64(windowSec))
	raw, err := s.diagCached(key, func() (any, error) {
		qctx, cancel := diagQueryContext(ctx)
		defer cancel()
		return queryWindowUsers(qctx, s.DB, groupID, from, to, st.health.Rules.IgnoredCategories)
	})
	if err != nil {
		return nil, err
	}
	rows, _ := raw.([]WindowUserRow)
	if rows == nil {
		return []WindowUserRow{}, nil
	}
	return rows, nil
}

func queryRealtimeUsers(ctx context.Context, db *sql.DB, ops *service.OpsService, cat *Catalog, groupID int64) []RealtimeUserRow {
	if cat == nil || ops == nil || groupID <= 0 {
		return []RealtimeUserRow{}
	}
	cc := cat.Concurrency(ctx, db, ops, []int64{groupID}, true)
	if list := cc.RealtimeUsers[groupID]; len(list) > 0 {
		return list
	}
	return []RealtimeUserRow{}
}
