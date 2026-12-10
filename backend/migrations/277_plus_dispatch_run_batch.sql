-- [plus] 手动批量检测：同一批入队的行共享 batch_id，batch_index 是批内序号。
-- 批量行不再按「同一 检测项 × 凭证 × 模型 已在排队」去重（重复测同一个模型才有意义），
-- 批内用 (batch_id, batch_index) 唯一保证不会重复插入。
ALTER TABLE plus_dispatch_run ADD COLUMN IF NOT EXISTS batch_id BIGINT;
ALTER TABLE plus_dispatch_run ADD COLUMN IF NOT EXISTS batch_index INT NOT NULL DEFAULT 0;

CREATE UNIQUE INDEX IF NOT EXISTS idx_plus_dispatch_run_batch ON plus_dispatch_run (batch_id, batch_index) WHERE batch_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_plus_dispatch_run_batch_lookup ON plus_dispatch_run (batch_id, id) WHERE batch_id IS NOT NULL;
