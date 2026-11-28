-- 270_plus_dispatch_lock.sql
-- [plus] 人工锁定：运营锁定一个账号后，到期之前系统（故障保护等）不再自动调整它，只在页面上提示问题。
--   账号级：对它所有分组、所有模型的线路都生效；到期自动解除；一个账号一行，再锁一次覆盖。
CREATE TABLE IF NOT EXISTS plus_dispatch_lock (
    account_id   BIGINT      PRIMARY KEY,
    locked_until TIMESTAMPTZ NOT NULL,
    operator_id  BIGINT,
    operator     TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
