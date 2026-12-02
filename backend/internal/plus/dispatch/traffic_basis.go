package dispatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// 小时桶的口径存在 plus_settings（迁移 264）里，key 固定
const trafficBasisKey = "dispatch_traffic_basis"

// LoadBasis 读小时桶的口径；没记过返回 ok = false
func (t SQLTraffic) LoadBasis(ctx context.Context) (string, bool, error) {
	var raw []byte
	err := t.DB.QueryRowContext(ctx, `SELECT data FROM plus_settings WHERE key = $1`, trafficBasisKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var v struct {
		Basis string `json:"basis"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.Basis == "" {
		return "", false, nil
	}
	return v.Basis, true, nil
}

// SaveBasis 记下小时桶的口径
func (t SQLTraffic) SaveBasis(ctx context.Context, basis string) error {
	data, err := json.Marshal(map[string]any{"basis": basis, "at": time.Now()})
	if err != nil {
		return err
	}
	_, err = t.DB.ExecContext(ctx, `INSERT INTO plus_settings (key, data) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET data = EXCLUDED.data, version = plus_settings.version + 1, updated_at = NOW()`, trafficBasisKey, data)
	return err
}

// SourceSince 成功明细和失败记录都还在的最早时间（取两张表最早一条里较晚的那个；两张都有 created_at 索引）
func (t SQLTraffic) SourceSince(ctx context.Context) (time.Time, error) {
	var since sql.NullTime
	err := t.DB.QueryRowContext(ctx, `SELECT GREATEST((SELECT MIN(created_at) FROM usage_logs), (SELECT MIN(created_at) FROM ops_error_logs))`).Scan(&since)
	if err != nil || !since.Valid {
		return time.Time{}, err
	}
	return since.Time, nil
}
