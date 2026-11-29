package dispatch

import "context"

// ListNewcomers 新接入的账号：创建不足 days 天，并且没有人工设定过权重。
// 人工设了权重就是人在管它，不再按「新接入放量」压它。
func (r *Repository) ListNewcomers(ctx context.Context, days int) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT a.id FROM accounts a
		WHERE a.deleted_at IS NULL AND a.created_at > NOW() - $1 * INTERVAL '1 day'
		  AND NOT EXISTS (SELECT 1 FROM plus_dispatch_base b WHERE b.account_id = a.id AND b.source = 'manual')`, days)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
