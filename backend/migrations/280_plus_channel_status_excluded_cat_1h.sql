-- [plus] 渠道状态：按错误分类存储用户侧排除错误的小时汇总，用于历史条与 IgnoredCategories 去重，
-- 并允许 plus_channel_status_excluded_cursor.id = 2 作为分类感知与 cyber_policy 回填游标。
CREATE TABLE IF NOT EXISTS plus_channel_status_excluded_cat_1h (
    bucket_start   TIMESTAMPTZ NOT NULL,
    group_id       BIGINT      NOT NULL,
    error_category TEXT        NOT NULL,
    error_requests BIGINT      NOT NULL DEFAULT 0,
    computed_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (bucket_start, group_id, error_category)
);

CREATE INDEX IF NOT EXISTS idx_plus_cs_excluded_cat_group_time
    ON plus_channel_status_excluded_cat_1h (group_id, bucket_start DESC);

ALTER TABLE plus_channel_status_excluded_cursor
    DROP CONSTRAINT IF EXISTS plus_channel_status_excluded_cursor_id_check;

ALTER TABLE plus_channel_status_excluded_cursor
    ADD CONSTRAINT plus_channel_status_excluded_cursor_id_check CHECK (id IN (1, 2));
