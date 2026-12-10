package dispatch

import "context"

// 目录同步：账号解绑分组、账号/分组被删除后，人工设定表里会留下对不上的旧记录；
// 这些记录还会被「已调 N 个分组」的角标算进去，但弹层只列当前分组，人怎么点都清不掉。
// 这里按绑定关系的真实情况清理，读层（SheetOpen）仍然再兜底过滤一次。

// DeleteOrphanManualRules 删掉绑定关系已经不存在的人工设定（账号级和模型级一起）。
// 返回删了几条。
func (r *Repository) DeleteOrphanManualRules(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		DELETE FROM plus_dispatch_base b
		WHERE b.source = 'manual'
		  AND NOT EXISTS (
			SELECT 1 FROM account_groups ag
			JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL
			JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
			WHERE ag.account_id = b.account_id AND ag.group_id = b.group_id)`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CatalogFingerprint 目录指纹：账号绑定、账号数量、分组数量的组合。
// 绑定增删（含同一账号换组）会变、账号/分组软删会变；刻意不含 updated_at——打流量时
// BatchUpdateLastUsed 每次都会把它推高，放进指纹会让快照每 15 秒失效一次。
func (r *Repository) CatalogFingerprint(ctx context.Context) (string, error) {
	var fp string
	err := r.db.QueryRowContext(ctx, `
		SELECT (SELECT count(*) FROM account_groups)::text || ':' ||
		       (SELECT COALESCE(sum(account_id * 1000003 + group_id * 7919 + priority), 0) FROM account_groups)::text || ':' ||
		       (SELECT count(*) FROM accounts WHERE deleted_at IS NULL)::text || ':' ||
		       (SELECT count(*) FROM groups WHERE deleted_at IS NULL)::text`).Scan(&fp)
	return fp, err
}
