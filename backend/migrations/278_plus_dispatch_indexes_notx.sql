-- 调度台补两个索引（都是线上查询会走的，之前漏了）。
-- 用 CONCURRENTLY 建，不锁表；_notx 后缀表示迁移运行器不把它们包在事务里。

-- 1. 份额快照：主键是 (at, group_id, model, account_id)，按时间读很快；
--    页面和对比按「分组 × 模型」取最近 N 份快照时，会退化成扫全表。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_plus_dispatch_alloc_snap_lane
    ON plus_dispatch_alloc_snap (group_id, model, at DESC);

-- 2. 检测执行：排队扫描按入队时间取最早的几条，之前只有 (status, id)。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_plus_dispatch_run_queued
    ON plus_dispatch_run (queued_at)
    WHERE status IN ('queued', 'running');
