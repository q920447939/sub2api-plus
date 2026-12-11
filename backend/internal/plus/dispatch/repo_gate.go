package dispatch

import (
	"context"
	"database/sql"
	"time"
)

// ---------- 闸门证据 + 人工确认 ----------

// LoadGateStates 最近 7 天的证据（左边连人工确认）
func (r *Repository) LoadGateStates(ctx context.Context) ([]GateState, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT g.account_id, g.kind, g.state, g.observed_at, g.last_ok_at, g.balance, g.source, g.status, g.detail,
		       a.acked_at, a.ack_until, COALESCE(a.operator, '')
		FROM plus_dispatch_gate g
		LEFT JOIN plus_dispatch_gate_ack a ON a.account_id = g.account_id
		WHERE g.observed_at >= NOW() - INTERVAL '7 days'`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []GateState
	for rows.Next() {
		var (
			st              GateState
			lastOK          sql.NullTime
			bal             sql.NullFloat64
			ackedAt, ackTil sql.NullTime
		)
		if err := rows.Scan(&st.AccountID, &st.Kind, &st.State, &st.ObservedAt, &lastOK, &bal, &st.Source, &st.Status, &st.Detail,
			&ackedAt, &ackTil, &st.AckedBy); err != nil {
			return nil, err
		}
		if lastOK.Valid {
			t := lastOK.Time
			st.LastOKAt = &t
		}
		if bal.Valid {
			v := bal.Float64
			st.Balance = &v
		}
		if ackedAt.Valid {
			t := ackedAt.Time
			st.AckedAt = &t
		}
		if ackTil.Valid {
			t := ackTil.Time
			st.AckUntil = &t
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// SaveGateEvidence 写一条证据。比库里旧的证据直接忽略（异步写可能乱序）；
// 新的耗尽证据会删掉比它更早的人工确认。
func (r *Repository) SaveGateEvidence(ctx context.Context, ev GateEvidence) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var lastOK any
	if !ev.Empty {
		lastOK = ev.At
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO plus_dispatch_gate (account_id, kind, state, observed_at, last_ok_at, balance, source, status, detail, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		ON CONFLICT (account_id) DO UPDATE SET
			kind = EXCLUDED.kind, state = EXCLUDED.state, observed_at = EXCLUDED.observed_at,
			last_ok_at = CASE WHEN EXCLUDED.state = 'ok' THEN EXCLUDED.observed_at ELSE plus_dispatch_gate.last_ok_at END,
			balance = COALESCE(EXCLUDED.balance, plus_dispatch_gate.balance),
			source = EXCLUDED.source, status = EXCLUDED.status, detail = EXCLUDED.detail, updated_at = NOW()
		WHERE EXCLUDED.observed_at >= plus_dispatch_gate.observed_at`,
		ev.AccountID, gateKindOr(ev.Kind), ev.state(), ev.At, lastOK, ev.Balance, ev.Source, ev.Status, ev.Detail); err != nil {
		return err
	}
	if ev.Empty {
		if _, err := tx.ExecContext(ctx, `DELETE FROM plus_dispatch_gate_ack WHERE account_id = $1 AND acked_at < $2`, ev.AccountID, ev.At); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveGateAck 人工确认（可以有证据之前就确认，先占一行）
func (r *Repository) SaveGateAck(ctx context.Context, accountID int64, until time.Time, operatorID int64, operator string) error {
	var op any
	if operatorID > 0 {
		op = operatorID
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO plus_dispatch_gate_ack (account_id, acked_at, ack_until, operator_id, operator)
		VALUES ($1, NOW(), $2, $3, $4)
		ON CONFLICT (account_id) DO UPDATE SET acked_at = NOW(), ack_until = EXCLUDED.ack_until,
			operator_id = EXCLUDED.operator_id, operator = EXCLUDED.operator`, accountID, until, op, operator)
	return err
}

// DeleteGateAck 取消人工确认
func (r *Repository) DeleteGateAck(ctx context.Context, accountID int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM plus_dispatch_gate_ack WHERE account_id = $1`, accountID)
	return err
}

// DeleteGateEvidence 删掉一个账号的耗尽证据（凭证换了：旧 Key / 旧上游账号的结论不再适用）
func (r *Repository) DeleteGateEvidence(ctx context.Context, accountID int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM plus_dispatch_gate WHERE account_id = $1`, accountID)
	return err
}

func gateKindOr(kind string) string {
	if kind == GateKindKey {
		return GateKindKey
	}
	return GateKindBalance
}
