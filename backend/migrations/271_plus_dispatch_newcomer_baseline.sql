-- 271_plus_dispatch_newcomer_baseline.sql
-- [plus] 新接入的账号不再带「切换时按近 7 天占比写的初始基线」：新账号没有历史流量，算出来的占比就是 0，
--   没流量就一直是 0。删掉创建不足 3 天的账号的初始基线（source = 'migrate'）；人工设定（source = 'manual'）不动。
--   删掉以后它们按默认权重参与分配，并由故障保护的「新接入放量」从最低一档开始逐级放开。
DELETE FROM plus_dispatch_base b
USING accounts a
WHERE b.account_id = a.id
  AND b.source = 'migrate'
  AND a.created_at > NOW() - INTERVAL '3 days';
