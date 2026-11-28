package dispatch

import (
	"context"
	"time"
)

// Snooze 「已知，暂时不提醒」：运营看过这个账号的问题（例如额度用完、等充值），到期之前它不再亮「需要处理」
type Snooze struct {
	AccountID int64     `json:"account_id"`
	Until     time.Time `json:"until"`
	Operator  string    `json:"operator"`
}

// SnoozeStore 「已知」静音
type SnoozeStore interface {
	ListSnoozes(ctx context.Context) ([]Snooze, error) // 只列还没到期的
	SetSnooze(ctx context.Context, accountID int64, until time.Time, actor Actor) error
	DeleteSnooze(ctx context.Context, accountID int64) error
}

func (r *Repository) ListSnoozes(ctx context.Context) ([]Snooze, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT account_id, snooze_until, operator FROM plus_dispatch_snooze WHERE snooze_until > NOW()`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Snooze
	for rows.Next() {
		var z Snooze
		if err := rows.Scan(&z.AccountID, &z.Until, &z.Operator); err != nil {
			return nil, err
		}
		out = append(out, z)
	}
	return out, rows.Err()
}

func (r *Repository) SetSnooze(ctx context.Context, accountID int64, until time.Time, actor Actor) error {
	var op *int64
	if actor.ID > 0 {
		op = &actor.ID
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO plus_dispatch_snooze (account_id, snooze_until, operator_id, operator)
		VALUES ($1,$2,$3,$4) ON CONFLICT (account_id) DO UPDATE SET snooze_until = EXCLUDED.snooze_until,
		operator_id = EXCLUDED.operator_id, operator = EXCLUDED.operator, created_at = NOW()`,
		accountID, until, op, actor.Email)
	return err
}

func (r *Repository) DeleteSnooze(ctx context.Context, accountID int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM plus_dispatch_snooze WHERE account_id = $1`, accountID)
	return err
}
