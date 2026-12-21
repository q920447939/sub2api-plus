//go:build integration

package dispatch

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

func openDispatchTempDB(t *testing.T) *sql.DB {
	t.Helper()
	var dsn string
	for _, env := range []string{"DISPATCH_IT_DSN", "GOPS_IT_DSN", "PLUS_CHANNEL_STATUS_IT_DSN", "DATABASE_URL"} {
		if v := os.Getenv(env); v != "" {
			dsn = v
			break
		}
	}
	if dsn == "" {
		t.Skip("DISPATCH_IT_DSN / GOPS_IT_DSN not set")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1) // 会话级 TEMP TABLE 仅在单连接可见
	t.Cleanup(func() { _ = db.Close() })

	ddl := []string{
		`CREATE TEMP TABLE groups (
			id BIGSERIAL PRIMARY KEY,
			name VARCHAR(100) NOT NULL,
			platform VARCHAR(50) NOT NULL DEFAULT 'anthropic',
			status VARCHAR(20) NOT NULL DEFAULT 'active',
			deleted_at TIMESTAMPTZ
		)`,
		`CREATE TEMP TABLE accounts (
			id BIGSERIAL PRIMARY KEY,
			name VARCHAR(100) NOT NULL,
			platform VARCHAR(50) NOT NULL,
			type VARCHAR(20) NOT NULL DEFAULT 'apikey',
			proxy_id BIGINT,
			credentials JSONB NOT NULL DEFAULT '{}',
			extra JSONB NOT NULL DEFAULT '{}',
			concurrency INT NOT NULL DEFAULT 3,
			priority INT NOT NULL DEFAULT 50,
			status VARCHAR(20) NOT NULL DEFAULT 'active',
			schedulable BOOLEAN NOT NULL DEFAULT TRUE,
			rate_multiplier DECIMAL(10, 4) NOT NULL DEFAULT 1.0,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			deleted_at TIMESTAMPTZ
		)`,
		`CREATE TEMP TABLE account_groups (
			account_id BIGINT NOT NULL,
			group_id BIGINT NOT NULL,
			priority INT NOT NULL DEFAULT 50,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (account_id, group_id)
		)`,
		`CREATE TEMP TABLE users (
			id BIGSERIAL PRIMARY KEY,
			email VARCHAR(255) NOT NULL,
			username VARCHAR(100) NOT NULL DEFAULT '',
			concurrency INT NOT NULL DEFAULT 5,
			status VARCHAR(20) NOT NULL DEFAULT 'active',
			deleted_at TIMESTAMPTZ
		)`,
		`CREATE TEMP TABLE api_keys (
			id BIGSERIAL PRIMARY KEY,
			user_id BIGINT NOT NULL,
			key VARCHAR(64) NOT NULL,
			name VARCHAR(100) NOT NULL,
			group_id BIGINT,
			status VARCHAR(20) NOT NULL DEFAULT 'active',
			deleted_at TIMESTAMPTZ
		)`,
		`CREATE TEMP TABLE usage_logs (
			id BIGSERIAL PRIMARY KEY,
			user_id BIGINT NOT NULL,
			api_key_id BIGINT NOT NULL DEFAULT 1,
			account_id BIGINT NOT NULL,
			group_id BIGINT,
			model VARCHAR(100) NOT NULL,
			requested_model VARCHAR(100),
			input_tokens INT NOT NULL DEFAULT 0,
			output_tokens INT NOT NULL DEFAULT 0,
			cache_creation_tokens INT NOT NULL DEFAULT 0,
			cache_read_tokens INT NOT NULL DEFAULT 0,
			actual_cost DECIMAL(20, 10) NOT NULL DEFAULT 0,
			stream BOOLEAN NOT NULL DEFAULT FALSE,
			duration_ms INT,
			first_token_ms INT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TEMP TABLE ops_error_logs (
			id BIGSERIAL PRIMARY KEY,
			request_id VARCHAR(64),
			user_id BIGINT,
			account_id BIGINT,
			group_id BIGINT,
			model VARCHAR(100),
			requested_model VARCHAR(100),
			error_phase VARCHAR(32) NOT NULL DEFAULT 'upstream',
			error_type VARCHAR(64) NOT NULL DEFAULT '',
			status_code INT,
			is_business_limited BOOLEAN NOT NULL DEFAULT FALSE,
			is_count_tokens BOOLEAN NOT NULL DEFAULT FALSE,
			error_message TEXT,
			error_body TEXT,
			error_source VARCHAR(64),
			error_owner VARCHAR(32),
			upstream_status_code INT,
			upstream_error_message TEXT,
			upstream_error_detail TEXT,
			upstream_errors JSONB,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TEMP TABLE plus_dispatch_traffic_hourly (
			bucket          TIMESTAMPTZ NOT NULL,
			group_id        BIGINT      NOT NULL,
			account_id      BIGINT      NOT NULL,
			model           TEXT        NOT NULL,
			requests        INT         NOT NULL DEFAULT 0,
			errors          INT         NOT NULL DEFAULT 0,
			limited         INT         NOT NULL DEFAULT 0,
			ttft_p90        REAL,
			ttft_n          INT         NOT NULL DEFAULT 0,
			out_tokens      BIGINT      NOT NULL DEFAULT 0,
			gen_ms          BIGINT      NOT NULL DEFAULT 0,
			cache_read      BIGINT      NOT NULL DEFAULT 0,
			cache_total     BIGINT      NOT NULL DEFAULT 0,
			ttft_p50        REAL,
			p50_n           INT         NOT NULL DEFAULT 0,
			rescued         INT         NOT NULL DEFAULT 0,
			midstream       INT         NOT NULL DEFAULT 0,
			tps_n           BIGINT      NOT NULL DEFAULT 0,
			client_errors   BIGINT      NOT NULL DEFAULT 0,
			client_limited  BIGINT      NOT NULL DEFAULT 0,
			attempt_errors  BIGINT      NOT NULL DEFAULT 0,
			attempt_limited BIGINT      NOT NULL DEFAULT 0,
			auth_fail       BIGINT      NOT NULL DEFAULT 0,
			upstream_5xx    BIGINT      NOT NULL DEFAULT 0,
			timeout_fail    BIGINT      NOT NULL DEFAULT 0,
			no_account_fail BIGINT      NOT NULL DEFAULT 0,
			PRIMARY KEY (bucket, group_id, account_id, model)
		)`,
	}
	for _, q := range ddl {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	return db
}

func mustExecDispatchIT(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
}

func TestDispatchDiag_SQLAggregateSaveLoadAndNarrowQueries(t *testing.T) {
	db := openDispatchTempDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 15, 20, 0, 0, time.UTC)
	curHour := now.UTC().Truncate(time.Hour)
	prevHour := curHour.Add(-time.Hour)

	// 1. Seed catalog
	mustExecDispatchIT(t, db, `INSERT INTO groups (id, name, platform, status) VALUES
		(1, 'g-active', 'anthropic', 'active'),
		(2, 'g-disabled', 'anthropic', 'disabled')`)
	mustExecDispatchIT(t, db, `INSERT INTO accounts (id, name, platform, type, concurrency, status, schedulable) VALUES
		(10, 'acc-10', 'anthropic', 'apikey', 8, 'active', true),
		(11, 'acc-11', 'anthropic', 'apikey', 6, 'active', true)`)
	mustExecDispatchIT(t, db, `INSERT INTO account_groups (account_id, group_id) VALUES (10, 1), (11, 1)`)
	mustExecDispatchIT(t, db, `INSERT INTO users (id, email, username, concurrency) VALUES
		(101, 'u101@example.com', 'u101', 10),
		(102, 'u102@example.com', 'u102', 5)`)

	// 2. Seed usage_logs (包含前 1h 基线 + 当前 15m 窗口 + tps_n 边界验证)
	mustExecDispatchIT(t, db, `INSERT INTO usage_logs
		(user_id, account_id, group_id, model, requested_model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, stream, duration_ms, first_token_ms, created_at)
		VALUES
		-- 当前窗口满足 tps_n: stream=true, output_tokens=100 >= 50, duration_ms=3000 > first_token_ms=1000
		(101, 10, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 10000, 100, 0, 20000, 1.5, true, 3000, 1000, $1),
		-- 不满足 tps_n (output_tokens=20 < 50)
		(101, 10, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 10000, 20, 0, 10000, 0.5, true, 2000, 800, $1),
		-- 不满足 tps_n (non-stream)
		(102, 11, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 10000, 100, 0, 0, 0.2, false, 2000, NULL, $1),
		-- 前 1h 基线（用于 ΔCache >= 50,000 tokens）
		(101, 10, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 10000, 80, 0, 50000, 2.0, true, 2500, 900, $2)`,
		now.Add(-5*time.Minute), now.Add(-30*time.Minute))

	// 3. Seed ops_error_logs
	mustExecDispatchIT(t, db, `INSERT INTO ops_error_logs
		(user_id, account_id, group_id, model, requested_model, error_phase, error_type, status_code, upstream_status_code, is_business_limited, error_message, upstream_errors, created_at)
		VALUES
		-- (a) 换号救回 + 多跳失败 (10: 429, 11: 502)
		(101, 10, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 'upstream', '', 200, 502, false, 'Recovered after failover',
		 '[{"account_id":10,"upstream_status_code":429,"message":"rate limit"},{"account_id":11,"upstream_status_code":502,"message":"bad gateway"}]'::jsonb, $1),
		-- (b) 503 无可用账号（即使 is_business_limited=true, account_id IS NULL）
		(102, NULL, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 'routing', '', 503, 0, true, 'No available accounts', NULL, $1),
		-- (c) account_auth 401
		(102, 11, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 'account_auth', '', 401, 401, false, 'invalid api key', NULL, $1),
		-- (d) cyber_policy HTTP 200 -> ClientFail
		(101, 10, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 'upstream', 'cyber_policy', 200, 200, false, 'Recovered text ignored for cyber_policy', NULL, $1),
		-- (e) 用户侧余额不足（必须被排除）
		(102, 10, 1, 'claude-sonnet-4-6', 'claude-sonnet-4-6', 'billing', 'billing_error', 403, 0, true, 'Insufficient balance', NULL, $1)`,
		now.Add(-3*time.Minute))

	// 验证 Catalog 状态与并发上限读取
	cat, err := (SQLCatalog{DB: db}).LoadCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !cat.Groups[1].Active() || cat.Groups[2].Active() {
		t.Fatalf("groups.status 解析错误: g1=%+v g2=%+v", cat.Groups[1], cat.Groups[2])
	}
	if cat.Accounts[10].Concurrency != 8 {
		t.Fatalf("accounts.concurrency 应为 8, got %d", cat.Accounts[10].Concurrency)
	}

	// 验证 SQLTraffic.Aggregate -> SaveHourly -> LoadHourly
	st := SQLTraffic{DB: db}
	aggMap, err := st.Aggregate(ctx, prevHour, curHour.Add(time.Hour), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveHourly(ctx, prevHour, curHour.Add(time.Hour), aggMap); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadHourly(ctx, prevHour, 1)
	if err != nil {
		t.Fatal(err)
	}

	var sum Agg
	for _, byBucket := range loaded {
		for _, a := range byBucket {
			sum = sum.Add(a)
		}
	}
	// Requests=4, TPSN=2 (cur 1 + prev 1), Rescued=1, ClientErrors=3 (503 + 401 + cyber_policy), NoAccountFail=1, AuthFail=1
	if sum.Requests != 4 || sum.TPSN != 2 || sum.Rescued != 1 || sum.ClientFail() != 3 || sum.NoAccountFail != 1 || sum.AuthFail != 1 {
		t.Fatalf("Aggregate/SaveHourly/LoadHourly 汇总错误: %+v", sum)
	}
	// account_id=0 的 503 行必须存在且 Errors=0, Limited=0, ClientErrors=1, NoAccountFail=1
	zeroRow := loaded[TKey{Group: 1, Account: 0, Model: "claude-sonnet-4-6"}][curHour.Unix()]
	if zeroRow.Errors != 0 || zeroRow.Limited != 0 || zeroRow.ClientErrors != 1 || zeroRow.NoAccountFail != 1 {
		t.Fatalf("503 account_id=0 行错误: %+v", zeroRow)
	}
	// 多跳尝试失败：acc 10 有 1 次 429 + 1 次 cyber_policy (AttemptErrors=1, AttemptLimited=1)
	acc10Row := loaded[TKey{Group: 1, Account: 10, Model: "claude-sonnet-4-6"}][curHour.Unix()]
	if acc10Row.AttemptLimited != 1 || acc10Row.AttemptErrors != 1 {
		t.Fatalf("acc 10 多跳尝试失败错误: %+v", acc10Row)
	}

	// 验证窄窗口查询与基线
	narrow, err := queryNarrowWindow(ctx, db, now.Add(-15*time.Minute), now, []int64{1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pc := narrow.PrevCache[1]; pc[0] != 50000 || pc[1] != 60000 {
		t.Fatalf("前 1h 缓存基线错误: %+v", pc)
	}

	// 验证 window_users 查询
	wu, err := queryWindowUsers(ctx, db, 1, now.Add(-15*time.Minute), now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(wu) != 2 || wu[0].UserID != 101 || wu[0].Requests != 2 || wu[0].Errors != 1 || wu[1].UserID != 102 || wu[1].Errors != 2 {
		t.Fatalf("window_users 归因错误: %+v", wu)
	}

	// 验证 queryGroupAccountTopReasons
	reasons, err := queryGroupAccountTopReasons(ctx, db, 1, now.Add(-15*time.Minute), now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reasons[10] != "限流" || reasons[11] != "鉴权失败" {
		t.Fatalf("TopReason 多跳归因错误: %+v", reasons)
	}
}
