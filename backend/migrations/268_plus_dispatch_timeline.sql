-- 268_plus_dispatch_timeline.sql
-- [plus] 账号履历：一个账号从接入到现在发生过的事，一件事一行（docs-fork/upstream-lifecycle-arch.md 3.3）。
--   kind：avoid（秒级避开）| escalate（1 小时内反复避开，建议转入受限）；以后的阶段变化、资格变化、停用恢复也写在这里
--   model：''  = 账号整体
--   summary：给人看的一句话；detail：结构化数据（触发时的次数、到期时间等）
CREATE TABLE IF NOT EXISTS plus_dispatch_timeline (
    id         BIGSERIAL   PRIMARY KEY,
    account_id BIGINT      NOT NULL,
    model      TEXT        NOT NULL DEFAULT '',
    kind       TEXT        NOT NULL,
    summary    TEXT        NOT NULL DEFAULT '',
    detail     JSONB       NOT NULL DEFAULT '{}'::jsonb,
    at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_plus_dispatch_timeline_account ON plus_dispatch_timeline (account_id, at DESC);
CREATE INDEX IF NOT EXISTS idx_plus_dispatch_timeline_at ON plus_dispatch_timeline (at DESC);
