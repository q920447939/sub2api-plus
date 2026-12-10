-- [plus] 线路冷却的 plus 侧可读副本。
-- 上游 404（模型不可用）、403（模型无权限）、503（分组无可用渠道）时写一行；
-- 键是客户端请求的模型（不是映射后的上游模型），给 Explain 和热路径兜底用。
-- 执行仍由 accounts.extra.model_rate_limits 负责；这张表漏写只影响解释，不影响调度。
CREATE TABLE IF NOT EXISTS plus_dispatch_lane_cooldown (
    account_id     BIGINT      NOT NULL,
    model          TEXT        NOT NULL,
    upstream_model TEXT        NOT NULL DEFAULT '',
    code           TEXT        NOT NULL, -- model_unavailable | model_denied | no_channel
    status         INT         NOT NULL,
    until          TIMESTAMPTZ NOT NULL,
    observed_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (account_id, model)
);

CREATE INDEX IF NOT EXISTS idx_plus_dispatch_lane_cooldown_until ON plus_dispatch_lane_cooldown (until);
