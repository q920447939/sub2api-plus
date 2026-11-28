-- 269_plus_dispatch_snooze.sql
-- [plus] 「已知，暂时不提醒」：运营看过某个账号的问题（例如额度用完、等充值），到期之前它不再亮「需要处理」。
--   一个账号一行；到期后自动失效，再点一次会覆盖。
CREATE TABLE IF NOT EXISTS plus_dispatch_snooze (
    account_id   BIGINT      PRIMARY KEY,
    snooze_until TIMESTAMPTZ NOT NULL,
    operator_id  BIGINT,
    operator     TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
