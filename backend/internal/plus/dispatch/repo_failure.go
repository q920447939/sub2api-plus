package dispatch

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// TopFailure 一个账号近 24 小时最多的失败原因（读时从上游的 ops_error_logs 汇总，不存库）
type TopFailure struct {
	Reason string `json:"reason"` // 按上游原话认出来的原因，例如「上游余额不足」「上游暂时不可用」
	Count  int64  `json:"count"`  // 这个原因出现了多少次
	Total  int64  `json:"total"`  // 这个账号近 24 小时算在账号头上的失败一共多少条（请求本身的问题不算）
}

// failureSQL 口径和流量汇总里的失败一致（opsErrFilterSQL）：纳入 upstream / network / account_auth 的失败，不分模型；
// 保留上游原话的前 80 个字用来认原因（再长会带上请求 ID，同一种原因被拆成很多组）
const failureSQL = `
SELECT o.account_id, COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0),
       left(COALESCE(NULLIF(o.upstream_error_message, ''), NULLIF(o.error_message, ''), ''), 80), COUNT(*)
FROM ops_error_logs o
WHERE o.created_at >= $1 AND o.account_id IS NOT NULL AND o.account_id > 0
  AND NOT COALESCE(o.is_count_tokens, FALSE)
  AND COALESCE(o.error_owner, '') <> 'client'
  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%not supported by any configured account%'
  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%pricing restriction%'
  AND lower(COALESCE(o.error_message, '')) NOT LIKE '%does not support the requested model%'
  AND (NOT COALESCE(o.is_business_limited, FALSE) OR o.error_phase IN ('upstream', 'network', 'account_auth') OR o.error_type = 'cyber_policy')
  AND (o.error_phase IN ('upstream', 'network', 'account_auth')
       OR COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) >= 500
       OR COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) = 429
       OR o.error_type = 'cyber_policy')
GROUP BY 1, 2, 3`

// failureRow 一组状态码和上游原话都相同的失败
type failureRow struct {
	Account int64
	Status  int
	Message string
	N       int64
}

// TopFailures 每个账号 since 以来最多的失败原因。原因由 runtime.Classify 认，和故障保护、调度记录的故障处置是同一套说法。
func (r *Repository) TopFailures(ctx context.Context, since time.Time) (map[int64]TopFailure, error) {
	rows, err := r.db.QueryContext(ctx, failureSQL, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []failureRow
	for rows.Next() {
		var f failureRow
		if err := rows.Scan(&f.Account, &f.Status, &f.Message, &f.N); err != nil {
			return nil, err
		}
		list = append(list, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return summarizeFailures(list), nil
}

// summarizeFailures 每个账号最多的失败原因。只汇总算在账号头上的失败：请求本身的问题（参数不支持、
// schema 不合法这类 400）换哪个账号结果都一样，不是账号的原因，留着会盖住真正的原因
func summarizeFailures(rows []failureRow) map[int64]TopFailure {
	per := map[int64]map[string]int64{}
	total := map[int64]int64{}
	for _, f := range rows {
		reason, counts := runtime.Classify(runtime.Upstream{Status: f.Status, Message: f.Message})
		if !counts {
			continue
		}
		if reason == "" {
			reason = "上游报错"
		}
		if per[f.Account] == nil {
			per[f.Account] = map[string]int64{}
		}
		per[f.Account][reason] += f.N
		total[f.Account] += f.N
	}
	out := make(map[int64]TopFailure, len(per))
	for id, m := range per {
		best := TopFailure{Total: total[id]}
		for reason, n := range m {
			if n > best.Count || (n == best.Count && reason < best.Reason) {
				best.Reason, best.Count = reason, n
			}
		}
		out[id] = best
	}
	return out
}
