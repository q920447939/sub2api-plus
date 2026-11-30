-- 272_plus_dispatch_billing.sql
-- [plus] 上游余额和实际倍率：用账号自己的 Key 只读读取它的上游（New API / Sub2API），一次读取一行。
--   balance 剩余额度（美元）；used 这个 Key 的累计扣费（New API 是累计已用，Sub2API 是「今天」的实际扣费）；
--   used_total 只有 Sub2API 有，用来核对「今天」有没有清零、上游有没有删旧日志；
--   our_cost 从上一次读数到这一次，我们按原价算的这个账号的费用；实际倍率 = used 的增量 ÷ our_cost。
CREATE TABLE IF NOT EXISTS plus_dispatch_billing (
    id          BIGSERIAL        PRIMARY KEY,
    account_id  BIGINT           NOT NULL,
    at          TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
    kind        TEXT             NOT NULL,
    status      TEXT             NOT NULL,
    balance     DOUBLE PRECISION,
    unlimited   BOOLEAN          NOT NULL DEFAULT FALSE,
    used        DOUBLE PRECISION,
    used_total  DOUBLE PRECISION,
    our_cost    DOUBLE PRECISION NOT NULL DEFAULT 0,
    plan        TEXT             NOT NULL DEFAULT '',
    message     TEXT             NOT NULL DEFAULT '',
    next_at     TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_plus_dispatch_billing_account_at ON plus_dispatch_billing (account_id, at DESC);
