-- [plus] 余额 / Key 闸门的证据和人工确认。
-- 每个账号一行最近证据（余额轮询 / 调用结果 / 手动读取）；空 = 还没读过，按放行处理。
-- 人工「确认已充值」单独一张表：之后再来更新的耗尽证据会删掉它（确认不能永久掩盖新问题）。
CREATE TABLE IF NOT EXISTS plus_dispatch_gate (
    account_id  BIGINT PRIMARY KEY,
    kind        TEXT NOT NULL DEFAULT 'balance', -- balance | key
    state       TEXT NOT NULL DEFAULT 'ok',      -- empty | ok
    observed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_ok_at  TIMESTAMPTZ,
    balance     DOUBLE PRECISION,
    source      TEXT NOT NULL DEFAULT '',        -- poll | hot_path | probe | manual
    status      INT NOT NULL DEFAULT 0,
    detail      TEXT NOT NULL DEFAULT '',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS plus_dispatch_gate_ack (
    account_id  BIGINT PRIMARY KEY,
    acked_at    TIMESTAMPTZ NOT NULL,
    ack_until   TIMESTAMPTZ NOT NULL,
    operator_id BIGINT,
    operator    TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_plus_dispatch_gate_observed ON plus_dispatch_gate (observed_at);
