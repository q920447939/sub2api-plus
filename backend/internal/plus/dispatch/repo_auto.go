package dispatch

// [plus] 自动分配和状态落库的存取（迁移 273）

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// ---------- 故障保护 / 放量状态 ----------

// GuardStateStore 故障保护状态的存取
type GuardStateStore interface {
	LoadGuardStates(ctx context.Context) ([]runtime.Saved, error)
	// SaveGuardStates 写变了的、删掉回到正常的（一个事务）
	SaveGuardStates(ctx context.Context, upsert []runtime.Saved, remove [][2]any) error
}

func (r *Repository) LoadGuardStates(ctx context.Context) ([]runtime.Saved, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT account_id, model, state FROM plus_dispatch_guard_state`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []runtime.Saved
	for rows.Next() {
		var (
			x   runtime.Saved
			raw []byte
		)
		if err := rows.Scan(&x.AccountID, &x.Model, &raw); err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &x) == nil {
			out = append(out, x)
		}
	}
	return out, rows.Err()
}

func (r *Repository) SaveGuardStates(ctx context.Context, upsert []runtime.Saved, remove [][2]any) error {
	if len(upsert) == 0 && len(remove) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, k := range remove {
		if _, err := tx.ExecContext(ctx, `DELETE FROM plus_dispatch_guard_state WHERE account_id = $1 AND model = $2`, k[0], k[1]); err != nil {
			return err
		}
	}
	for _, x := range upsert {
		if _, err := tx.ExecContext(ctx, `INSERT INTO plus_dispatch_guard_state (account_id, model, state, updated_at) VALUES ($1, $2, $3, NOW())
			ON CONFLICT (account_id, model) DO UPDATE SET state = EXCLUDED.state, updated_at = NOW()`, x.AccountID, x.Model, mustJSON(x)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- 凭证指纹、验证过的「账号 × 模型」 ----------

// SyncFingerprints 对比凭证指纹：第一次见到的记下来（不算变化），变了的更新并返回账号 id
func (r *Repository) SyncFingerprints(ctx context.Context, fps map[int64]string) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT account_id, fp FROM plus_dispatch_account_fp`)
	if err != nil {
		return nil, err
	}
	have := map[int64]string{}
	for rows.Next() {
		var (
			id int64
			fp string
		)
		if err := rows.Scan(&id, &fp); err != nil {
			_ = rows.Close()
			return nil, err
		}
		have[id] = fp
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var changed []int64
	for id, fp := range fps {
		old, ok := have[id]
		switch {
		case !ok:
			if _, err := r.db.ExecContext(ctx, `INSERT INTO plus_dispatch_account_fp (account_id, fp) VALUES ($1, $2)
				ON CONFLICT (account_id) DO NOTHING`, id, fp); err != nil {
				return changed, err
			}
		case old != fp:
			if _, err := r.db.ExecContext(ctx, `UPDATE plus_dispatch_account_fp SET fp = $2, changed_at = NOW() WHERE account_id = $1`, id, fp); err != nil {
				return changed, err
			}
			changed = append(changed, id)
		}
	}
	return changed, nil
}

// ListProven 最近 hours 小时内有成功请求的「账号 × 模型」（凭证换过的账号只算换了以后的小时桶）
func (r *Repository) ListProven(ctx context.Context, hours int) (map[int64][]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT t.account_id, t.model FROM plus_dispatch_traffic_hourly t
		LEFT JOIN plus_dispatch_account_fp f ON f.account_id = t.account_id
		WHERE t.bucket >= NOW() - $1 * INTERVAL '1 hour' AND t.requests > 0
		  AND (f.changed_at IS NULL OR t.bucket > f.changed_at)
		GROUP BY 1, 2`, hours)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64][]string{}
	for rows.Next() {
		var (
			id int64
			m  string
		)
		if err := rows.Scan(&id, &m); err != nil {
			return nil, err
		}
		out[id] = append(out[id], m)
	}
	return out, rows.Err()
}

// CredChangedAt 凭证换过的账号：账号 → 什么时候换的（自动权重只用换了以后的流量）
func (r *Repository) CredChangedAt(ctx context.Context) (map[int64]time.Time, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT account_id, changed_at FROM plus_dispatch_account_fp WHERE changed_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]time.Time{}
	for rows.Next() {
		var (
			id int64
			at time.Time
		)
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// ---------- 自动权重 ----------

// AutoWeight 一条线路上一个账号的自动权重
type AutoWeight struct {
	GroupID   int64      `json:"group_id"`
	Model     string     `json:"model"`
	AccountID int64      `json:"account_id"`
	Weight    float64    `json:"weight"`
	Detail    AutoDetail `json:"detail"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// ListAuto 全部自动权重
func (r *Repository) ListAuto(ctx context.Context) ([]AutoWeight, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT group_id, model, account_id, weight, detail, updated_at FROM plus_dispatch_auto`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AutoWeight
	for rows.Next() {
		var (
			x   AutoWeight
			raw []byte
		)
		if err := rows.Scan(&x.GroupID, &x.Model, &x.AccountID, &x.Weight, &raw, &x.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &x.Detail)
		out = append(out, x)
	}
	return out, rows.Err()
}

// ReplaceAuto 整张换（一个事务）：不在新表里的删掉
func (r *Repository) ReplaceAuto(ctx context.Context, list []AutoWeight) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE plus_auto_keep (group_id BIGINT, model TEXT, account_id BIGINT) ON COMMIT DROP`); err != nil {
		return err
	}
	for _, x := range list {
		if _, err := tx.ExecContext(ctx, `INSERT INTO plus_dispatch_auto (group_id, model, account_id, weight, detail, updated_at)
			VALUES ($1, $2, $3, $4, $5, NOW())
			ON CONFLICT (group_id, model, account_id) DO UPDATE SET weight = EXCLUDED.weight, detail = EXCLUDED.detail, updated_at = NOW()`,
			x.GroupID, x.Model, x.AccountID, x.Weight, mustJSON(x.Detail)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO plus_auto_keep VALUES ($1, $2, $3)`, x.GroupID, x.Model, x.AccountID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM plus_dispatch_auto a WHERE NOT EXISTS
		(SELECT 1 FROM plus_auto_keep k WHERE k.group_id = a.group_id AND k.model = a.model AND k.account_id = a.account_id)`); err != nil {
		return err
	}
	return tx.Commit()
}

// PruneExpiredManual 删掉到期的人工设定（读规则时已经不算了，这里只是清理）
func (r *Repository) PruneExpiredManual(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM plus_dispatch_base WHERE source = 'manual' AND expires_at IS NOT NULL AND expires_at <= NOW()`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------- 份额快照 ----------

// SnapRow 快照里的一行
type SnapRow struct {
	GroupID   int64
	Model     string
	AccountID int64
	Weight    float64
	Share     float64
}

// SaveSnapshot 写一份快照，顺带删掉 keep 以前的
func (r *Repository) SaveSnapshot(ctx context.Context, at time.Time, rows []SnapRow, keep time.Duration) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, x := range rows {
		if _, err := tx.ExecContext(ctx, `INSERT INTO plus_dispatch_alloc_snap (at, group_id, model, account_id, weight, share)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`, at, x.GroupID, x.Model, x.AccountID, x.Weight, x.Share); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM plus_dispatch_alloc_snap WHERE at < $1`, at.Add(-keep)); err != nil {
		return err
	}
	return tx.Commit()
}

// tryLock 本实例拿到写库的「班长」位（事务级 advisory lock，事务结束自动释放）。多实例时只有一台在写，其他照常算、不写。
func tryLock(ctx context.Context, db *sql.DB, key int64, fn func(context.Context) error) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var ok bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1)`, key).Scan(&ok); err != nil || !ok {
		return false, err
	}
	if err := fn(ctx); err != nil {
		return true, err
	}
	return true, tx.Commit()
}

// AllocHistoryPoint 份额历史的一个点
type AllocHistoryPoint struct {
	At        time.Time `json:"at"`
	AccountID int64     `json:"account_id"`
	Weight    float64   `json:"weight"`
	Share     float64   `json:"share"`
}

// AllocHistory 一条线路（分组 × 模型）在不同时间点各账号的权重和份额
func (r *Repository) AllocHistory(ctx context.Context, groupID int64, model string, since time.Time) ([]AllocHistoryPoint, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT at, account_id, weight, share FROM plus_dispatch_alloc_snap
		WHERE group_id = $1 AND model = $2 AND at >= $3 ORDER BY at, account_id`, groupID, model, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []AllocHistoryPoint{}
	for rows.Next() {
		var p AllocHistoryPoint
		if err := rows.Scan(&p.At, &p.AccountID, &p.Weight, &p.Share); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
