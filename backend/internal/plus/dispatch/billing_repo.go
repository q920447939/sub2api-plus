package dispatch

import (
	"context"
	"database/sql"
	"time"
)

// BillingStore 上游余额读数的存取
type BillingStore interface {
	BillingAccounts(ctx context.Context) ([]billingAccount, error)
	AddBillingReading(ctx context.Context, r BillingReading) error
	// BillingReadings since 之后的读数，按账号分组、每组按时间倒序；accountID = 0 表示全部
	BillingReadings(ctx context.Context, since time.Time, accountID int64) (map[int64][]BillingReading, error)
	LatestBilling(ctx context.Context) (map[int64]BillingReading, error)
	PruneBilling(ctx context.Context, before time.Time) error
	// OurCost 这个账号在 [from, to) 里的请求按原价算多少美元
	OurCost(ctx context.Context, accountID int64, from, to time.Time) (float64, error)
	// AccountRates 对照用：上游声明的倍率（Sub2API 计费探测成功时才有）、账号上填的账号倍率
	AccountRates(ctx context.Context, accountID int64) (declared, account *float64, err error)
}

var _ BillingStore = (*Repository)(nil)

// BillingAccounts 要读余额的账号：API Key 类型、状态正常、配了上游地址（是否官方、是否走代理由读取时判断并写明原因）
func (r *Repository) BillingAccounts(ctx context.Context) ([]billingAccount, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, name, platform, proxy_id, COALESCE(credentials->>'base_url', ''), COALESCE(credentials->>'api_key', '')
		FROM accounts
		WHERE deleted_at IS NULL AND type = 'apikey' AND status = 'active' AND COALESCE(credentials->>'base_url', '') <> ''
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []billingAccount
	for rows.Next() {
		var a billingAccount
		var proxy sql.NullInt64
		if err := rows.Scan(&a.ID, &a.Name, &a.Platform, &proxy, &a.BaseURL, &a.APIKey); err != nil {
			return nil, err
		}
		if proxy.Valid {
			a.ProxyID = &proxy.Int64
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Repository) AddBillingReading(ctx context.Context, b BillingReading) error {
	var next any
	if !b.NextAt.IsZero() {
		next = b.NextAt
	}
	var started any
	if !b.incidentStarted.IsZero() && !b.incidentUncertain {
		started = b.incidentStarted
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO plus_dispatch_billing (account_id, at, kind, status, balance, unlimited, used, used_total, our_cost, plan, message, next_at, key_invalid,incident_fp,incident_started_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		b.AccountID, b.At, b.Kind, b.Status, b.Balance, b.Unlimited, b.Used, b.UsedTotal, b.OurCost, b.Plan, b.Message, next, b.KeyInvalid, b.incidentFP, started)
	return err
}

const billingCols = `id, account_id, at, kind, status, balance, unlimited, used, used_total, our_cost, plan, message, next_at,key_invalid,coalesce(incident_fp,''),incident_started_at`

func scanBilling(rows *sql.Rows) (BillingReading, error) {
	var (
		b                    BillingReading
		bal, used, usedTotal sql.NullFloat64
		next                 sql.NullTime
	)
	var started sql.NullTime
	if err := rows.Scan(&b.ID, &b.AccountID, &b.At, &b.Kind, &b.Status, &bal, &b.Unlimited, &used, &usedTotal, &b.OurCost, &b.Plan, &b.Message, &next, &b.KeyInvalid, &b.incidentFP, &started); err != nil {
		return b, err
	}
	b.incidentStarted = started.Time
	b.incidentUncertain = !started.Valid
	if bal.Valid {
		b.Balance = fptr(bal.Float64)
	}
	if used.Valid {
		b.Used = fptr(used.Float64)
	}
	if usedTotal.Valid {
		b.UsedTotal = fptr(usedTotal.Float64)
	}
	if next.Valid {
		b.NextAt = next.Time
	}
	return b, nil
}

func (r *Repository) BillingReadings(ctx context.Context, since time.Time, accountID int64) (map[int64][]BillingReading, error) {
	q := `SELECT ` + billingCols + ` FROM plus_dispatch_billing WHERE at >= $1`
	args := []any{since}
	if accountID > 0 {
		q += ` AND account_id = $2`
		args = append(args, accountID)
	}
	q += ` ORDER BY account_id, at DESC, id DESC`
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64][]BillingReading{}
	for rows.Next() {
		b, err := scanBilling(rows)
		if err != nil {
			return nil, err
		}
		out[b.AccountID] = append(out[b.AccountID], b)
	}
	return out, rows.Err()
}

func (r *Repository) LatestBilling(ctx context.Context) (map[int64]BillingReading, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT ON (account_id) `+billingCols+`
		FROM plus_dispatch_billing ORDER BY account_id, at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]BillingReading{}
	for rows.Next() {
		b, err := scanBilling(rows)
		if err != nil {
			return nil, err
		}
		out[b.AccountID] = b
	}
	return out, rows.Err()
}

func (r *Repository) PruneBilling(ctx context.Context, before time.Time) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM plus_dispatch_billing WHERE at < $1`, before)
	return err
}

func (r *Repository) OurCost(ctx context.Context, accountID int64, from, to time.Time) (float64, error) {
	var v float64
	err := r.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_cost), 0) FROM usage_logs
		WHERE account_id = $1 AND created_at >= $2 AND created_at < $3`, accountID, from, to).Scan(&v)
	return v, err
}

func (r *Repository) AccountRates(ctx context.Context, accountID int64) (*float64, *float64, error) {
	var declared, account sql.NullFloat64
	err := r.db.QueryRowContext(ctx, `
		SELECT CASE WHEN extra->'upstream_billing_probe'->>'status' = 'ok'
		             AND extra->'upstream_billing_probe'->'data'->>'effective_rate_multiplier' ~ '^[0-9]+(\.[0-9]+)?$'
		            THEN (extra->'upstream_billing_probe'->'data'->>'effective_rate_multiplier')::double precision END,
		       rate_multiplier::double precision
		FROM accounts WHERE id = $1 AND deleted_at IS NULL`, accountID).Scan(&declared, &account)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var d, a *float64
	if declared.Valid {
		d = fptr(declared.Float64)
	}
	if account.Valid {
		a = fptr(account.Float64)
	}
	return d, a, nil
}

// AccountRatePair 上游声明倍率与账号配置倍率
type AccountRatePair struct {
	DeclaredRate *float64
	AccountRate  *float64
}

// BatchAccountRatesStore 可选批量倍率查询接口（保持 BillingStore 接口不变）
type BatchAccountRatesStore interface {
	AccountRatesAll(ctx context.Context) (map[int64]AccountRatePair, error)
}

var _ BatchAccountRatesStore = (*Repository)(nil)

// AccountRatesAll 单条 SQL 批量读取全站未删除账号的上游声明倍率与账号配置倍率
func (r *Repository) AccountRatesAll(ctx context.Context) (map[int64]AccountRatePair, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id,
		       CASE WHEN extra->'upstream_billing_probe'->>'status' = 'ok'
		             AND extra->'upstream_billing_probe'->'data'->>'effective_rate_multiplier' ~ '^[0-9]+(\.[0-9]+)?$'
		            THEN (extra->'upstream_billing_probe'->'data'->>'effective_rate_multiplier')::double precision END,
		       rate_multiplier::double precision
		FROM accounts WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]AccountRatePair{}
	for rows.Next() {
		var (
			id                int64
			declared, account sql.NullFloat64
		)
		if err := rows.Scan(&id, &declared, &account); err != nil {
			return nil, err
		}
		var pair AccountRatePair
		if declared.Valid {
			pair.DeclaredRate = fptr(declared.Float64)
		}
		if account.Valid {
			pair.AccountRate = fptr(account.Float64)
		}
		out[id] = pair
	}
	return out, rows.Err()
}
