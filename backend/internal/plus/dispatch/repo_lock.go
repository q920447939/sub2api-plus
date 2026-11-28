package dispatch

import (
	"context"
	"time"
)

// AccountLock 人工锁定：运营锁定一个账号后，到期之前系统（故障保护等）不再自动调整它，只在页面上提示问题。
// 账号级，对它所有分组、所有模型的线路都生效；到期自动解除。
type AccountLock struct {
	AccountID int64     `json:"account_id"`
	Until     time.Time `json:"until"`
	Operator  string    `json:"operator"`
}

// AccountLockStore 人工锁定
type AccountLockStore interface {
	ListLocks(ctx context.Context) ([]AccountLock, error) // 只列还没到期的
	SetLock(ctx context.Context, accountID int64, until time.Time, actor Actor) error
	DeleteLock(ctx context.Context, accountID int64) error
}

func (r *Repository) ListLocks(ctx context.Context) ([]AccountLock, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT account_id, locked_until, operator FROM plus_dispatch_lock WHERE locked_until > NOW()`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AccountLock
	for rows.Next() {
		var x AccountLock
		if err := rows.Scan(&x.AccountID, &x.Until, &x.Operator); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (r *Repository) SetLock(ctx context.Context, accountID int64, until time.Time, actor Actor) error {
	var op *int64
	if actor.ID > 0 {
		op = &actor.ID
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO plus_dispatch_lock (account_id, locked_until, operator_id, operator)
		VALUES ($1,$2,$3,$4) ON CONFLICT (account_id) DO UPDATE SET locked_until = EXCLUDED.locked_until,
		operator_id = EXCLUDED.operator_id, operator = EXCLUDED.operator, created_at = NOW()`,
		accountID, until, op, actor.Email)
	return err
}

func (r *Repository) DeleteLock(ctx context.Context, accountID int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM plus_dispatch_lock WHERE account_id = $1`, accountID)
	return err
}
