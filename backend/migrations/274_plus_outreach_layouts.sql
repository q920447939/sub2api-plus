-- 274_plus_outreach_layouts.sql
-- [plus] 用户触达：邮件正文改为「版式 + 空位内容」（content JSONB），去掉 Markdown 正文和「外壳」。
--   版式由代码内置（internal/plus/outreach/layout.go），content = {layout, text, rich, lists, show}。
--   改造前只做过测试发送：旧的模板 / 活动 / 批次（含批次名单）直接清掉，按新格式重建内置模板；
--   台账（频控）、退订名单、直发记录（验证邀请）不受影响，全部保留。

DELETE FROM plus_outreach_recipients WHERE batch_id IS NOT NULL;
DELETE FROM plus_outreach_batches;
DELETE FROM plus_outreach_campaigns;
DELETE FROM plus_mail_templates;

ALTER TABLE plus_mail_templates
    DROP COLUMN IF EXISTS body_md,
    DROP COLUMN IF EXISTS layout_id,
    ADD COLUMN IF NOT EXISTS content JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE plus_outreach_campaigns
    DROP COLUMN IF EXISTS body_md,
    DROP COLUMN IF EXISTS layout_id,
    ADD COLUMN IF NOT EXISTS content JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE plus_outreach_batches
    DROP COLUMN IF EXISTS body_md,
    DROP COLUMN IF EXISTS layout,
    ADD COLUMN IF NOT EXISTS content JSONB NOT NULL DEFAULT '{}'::jsonb;

DROP TABLE IF EXISTS plus_mail_layouts;

-- 每个目的一份内置模板（可编辑，不可删除；单发验证邀请使用「验证邮箱」的内置模板）
INSERT INTO plus_mail_templates (name, purpose, subject, content, builtin) VALUES
('验证邮箱（内置）', 'verify_email', '【{{site_name}}】请验证您的邮箱', '{
  "layout": "notice",
  "text": {"title": "{{username}}，请验证您的邮箱", "cta": "验证邮箱", "signoff": "{{site_name}} 团队"},
  "rich": {"body": [
    {"type": "p", "inlines": [{"text": "为了及时把余额提醒、订阅到期和重要通知送到您手上，请点击下方按钮完成邮箱验证。"}]},
    {"type": "p", "inlines": [{"text": "充值过的老用户验证成功后，可获得 "}, {"var": "verify_reward_points", "bold": true}, {"text": " 积分", "bold": true}, {"text": "（每人一次）。链接只能使用一次。"}]}
  ]},
  "lists": {}, "show": {}
}'::jsonb, TRUE),
('召回（内置）', 'recall', '{{username}}，好久不见', '{
  "layout": "notice",
  "text": {"eyebrow": "老用户回归", "title": "{{username}}，好久不见", "cta": "回来看看", "signoff": "{{site_name}} 团队"},
  "rich": {"body": [
    {"type": "p", "inlines": [{"text": "您已经 "}, {"var": "last_active_days"}, {"text": " 天没有来了，账户里还有 "}, {"var": "balance", "bold": true}, {"text": " 余额等您使用。"}]}
  ]},
  "lists": {}, "show": {}
}'::jsonb, TRUE),
('资讯（内置）', 'news', '【{{site_name}}】新功能上线', '{
  "layout": "digest",
  "text": {"title": "这段时间的更新", "cta": "去看看", "signoff": "{{site_name}} 团队"},
  "rich": {"body": [
    {"type": "p", "inlines": [{"text": "在这里写两三句开场白。"}]}
  ]},
  "lists": {"points": [
    {"tag": "新功能", "title": "在这里写第一条更新", "desc": "一句话说明它解决了什么问题。"},
    {"tag": "优化", "title": "在这里写第二条更新", "desc": "一句话说明。"}
  ]},
  "show": {"benefit": false}
}'::jsonb, TRUE),
('活动（内置）', 'promo', '【{{site_name}}】限时活动', '{
  "layout": "notice",
  "text": {"title": "限时活动", "cta": "立即参与", "signoff": "{{site_name}} 团队"},
  "rich": {"body": [
    {"type": "p", "inlines": [{"text": "在这里写活动内容和时间。"}]}
  ]},
  "lists": {}, "show": {}
}'::jsonb, TRUE);
