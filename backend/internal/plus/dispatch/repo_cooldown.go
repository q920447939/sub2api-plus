package dispatch

import (
	"context"
)

// plus_dispatch_lane_cooldown：线路冷却的 plus 侧可读副本（迁移 275）。
// 执行仍由上游 accounts.extra.model_rate_limits 负责；这张表只用于热路径兜底和 Explain。

func (r *Repository) ListActiveCooldowns(ctx context.Context) ([]CooldownEntry, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT account_id, model, upstream_model, code, status, until, observed_at
		FROM plus_dispatch_lane_cooldown WHERE until > NOW()`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []CooldownEntry
	for rows.Next() {
		var e CooldownEntry
		var code string
		if err := rows.Scan(&e.AccountID, &e.Model, &e.UpstreamModel, &code, &e.Status, &e.Until, &e.ObservedAt); err != nil {
			return nil, err
		}
		e.Code = ReasonCode(code)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *Repository) UpsertCooldown(ctx context.Context, e CooldownEntry) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO plus_dispatch_lane_cooldown (account_id, model, upstream_model, code, status, until, observed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (account_id, model) DO UPDATE SET
			upstream_model = EXCLUDED.upstream_model,
			code = EXCLUDED.code,
			status = EXCLUDED.status,
			until = GREATEST(plus_dispatch_lane_cooldown.until, EXCLUDED.until),
			observed_at = EXCLUDED.observed_at`,
		e.AccountID, e.Model, e.UpstreamModel, string(e.Code), e.Status, e.Until, e.ObservedAt)
	return err
}

// PruneCooldowns 删掉已到期的（读的时候已经不算了，这里只是清理）
func (r *Repository) PruneCooldowns(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM plus_dispatch_lane_cooldown WHERE until <= NOW()`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
