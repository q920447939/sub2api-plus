-- 273_plus_dispatch_auto.sql
-- [plus] 流量分配改为按真实流量自动分，运行时状态落库（docs-fork/upstream-lifecycle-arch.md「2026-12-01：自动分配和状态落库」）。
--
-- 1. plus_dispatch_guard_state：故障保护 / 放量的状态，一个「账号 × 模型」一行，回到正常就删。
--    状态一变就写（每 5 秒合并写一次），重启时装回去：暂停到几点、恢复期第几档、攒了几次成功都接着用。
CREATE TABLE IF NOT EXISTS plus_dispatch_guard_state (
    account_id BIGINT      NOT NULL,
    model      TEXT        NOT NULL,
    state      JSONB       NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (account_id, model)
);

-- 2. plus_dispatch_auto：自动权重（取代切换时按近 7 天占比写的初始基线）。一条线路（分组 × 模型）上每个账号一行，
--    每 10 分钟按真实流量（等待时间、失败、成本）重算；人工设定照样优先于它。detail 是算的过程（页面解释用）。
CREATE TABLE IF NOT EXISTS plus_dispatch_auto (
    group_id   BIGINT           NOT NULL,
    model      TEXT             NOT NULL,
    account_id BIGINT           NOT NULL,
    weight     DOUBLE PRECISION NOT NULL CHECK (weight >= 0),
    detail     JSONB            NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
    PRIMARY KEY (group_id, model, account_id)
);
CREATE INDEX IF NOT EXISTS idx_plus_dispatch_auto_account ON plus_dispatch_auto (account_id);

-- 3. plus_dispatch_alloc_snap：份额快照，30 分钟一份、留 7 天（只用来展示、审计和对比，不参与计算）
CREATE TABLE IF NOT EXISTS plus_dispatch_alloc_snap (
    at         TIMESTAMPTZ      NOT NULL,
    group_id   BIGINT           NOT NULL,
    model      TEXT             NOT NULL,
    account_id BIGINT           NOT NULL,
    weight     DOUBLE PRECISION NOT NULL,
    share      DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (at, group_id, model, account_id)
);

-- 4. plus_dispatch_account_fp：账号凭证指纹（地址 + Key 的哈希，不存明文）。变了就当成换了一个上游：
--    清掉它的故障保护状态，之前的流量不再算「验证过」，自动权重从头算。
CREATE TABLE IF NOT EXISTS plus_dispatch_account_fp (
    account_id BIGINT      PRIMARY KEY,
    fp         TEXT        NOT NULL,
    changed_at TIMESTAMPTZ
);

-- 5. 流量小时桶加两列：失败的请求后来怎样了（换号救回 / 回答中途断开；其余失败是客户看到了报错）
ALTER TABLE plus_dispatch_traffic_hourly ADD COLUMN IF NOT EXISTS rescued   BIGINT NOT NULL DEFAULT 0;
ALTER TABLE plus_dispatch_traffic_hourly ADD COLUMN IF NOT EXISTS midstream BIGINT NOT NULL DEFAULT 0;

-- 6. 初始基线退役，搬进自动权重当起点：上线后到第一轮自动权重算出来之前（要先回填流量），各线路照旧按原来的比例分；
--    之后每次重算最多变 1.5 倍，从原来的比例逐步靠到按真实流量算的值，不会一上线就大幅改变分配。人工设定（source = 'manual'）不动
INSERT INTO plus_dispatch_auto (group_id, model, account_id, weight, detail, updated_at)
SELECT group_id, model, account_id, weight, '{}'::jsonb, NOW()
FROM plus_dispatch_base WHERE source = 'migrate' AND model <> ''
ON CONFLICT (group_id, model, account_id) DO NOTHING;
DELETE FROM plus_dispatch_base WHERE source = 'migrate';

-- 7. 人工设定可以带到期时间：到期自动失效（NULL = 一直有效）
ALTER TABLE plus_dispatch_base ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;
