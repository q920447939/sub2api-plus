-- 267_plus_dispatch_base.sql
-- [plus] 上游调度台改为「每条线路一张完整的分配表」（docs-fork/upstream-lifecycle-arch.md）。
--
-- 人工基准：账号在某个分组（某个模型）上的权重。没有记录 = 1（一份普通的份额）。
--   model = ''：这个分组里它的全部模型；同一个分组里模型上的设置优先
--   weight：0 = 暂停（线路上只剩它时保留兜底）；hard = 暂停时连兜底也停
--   locked_until：人工锁定，期间系统层不调整它
--   pct：保存时它在这个分组预计承接的百分比（展示用）
--   source：manual = 人设的；migrate = 切换时按近 7 天实际占比写的初始值
CREATE TABLE IF NOT EXISTS plus_dispatch_base (
    account_id   BIGINT           NOT NULL,
    group_id     BIGINT           NOT NULL,
    model        TEXT             NOT NULL DEFAULT '',
    weight       DOUBLE PRECISION NOT NULL CHECK (weight >= 0),
    hard         BOOLEAN          NOT NULL DEFAULT FALSE,
    locked_until TIMESTAMPTZ,
    pct          DOUBLE PRECISION,
    source       TEXT             NOT NULL DEFAULT 'manual',
    record_id    BIGINT,
    created_at   TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
    PRIMARY KEY (account_id, group_id, model)
);
CREATE INDEX IF NOT EXISTS idx_plus_dispatch_base_group ON plus_dispatch_base (group_id);

-- 旧的暂停原样搬过来（语义不变）。旧的比例（share > 0）不搬：它们的效果已经体现在近 7 天的实际占比里，
-- 由服务启动时按线路写初始权重（要用和网关一致的「账号支不支持这个模型」判断，SQL 里做不了）。
INSERT INTO plus_dispatch_base (account_id, group_id, model, weight, hard, pct, source, record_id, created_at)
SELECT account_id, group_id, model, 0, hard, NULL, 'manual', record_id, created_at
FROM plus_dispatch_rule WHERE share <= 0
ON CONFLICT (account_id, group_id, model) DO NOTHING;

-- 待办标记：服务启动时写初始权重，写完把 migrated 置为 true（只做一次）
INSERT INTO plus_settings (key, data) VALUES ('dispatch_alloc', '{"migrated": false}'::jsonb)
ON CONFLICT (key) DO NOTHING;
