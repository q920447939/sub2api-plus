-- 279_plus_dispatch_diag_traffic.sql
-- [plus] 扩展流量小时桶，补全分组诊断与多跳归因所需列（tps_n、客户有损失败、账号尝试失败、失败分类计数）。
-- 所有列均为幂等添加且带默认值 0，新口径由 plus/dispatch 启动时按 trafficBasisVersion = "3" 回填对齐。
ALTER TABLE plus_dispatch_traffic_hourly
    ADD COLUMN IF NOT EXISTS tps_n           BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS client_errors   BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS client_limited  BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS attempt_errors  BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS attempt_limited BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS auth_fail       BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS upstream_5xx    BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS timeout_fail    BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS no_account_fail BIGINT NOT NULL DEFAULT 0;
