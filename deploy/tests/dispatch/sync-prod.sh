#!/usr/bin/env bash
# [plus] 上游调度台 · 把生产最近 24 小时真实运行数据快照同步到本地，用于端到端验证。
#
#   deploy/tests/dispatch/sync-prod.sh
#
# 只读生产库；本地以 GOPS_OFFSET 偏移写入（默认 10000000），不动本地已有数据。
# 同步内容：
#   - 分组 / 账号 / 账号分组关系 / API Key / 用户
#   - 最近 24 小时 usage_logs / ops_error_logs
#   - plus_dispatch_traffic_hourly（近 24 小时，按分组/账号/模型/小时汇总）
#   - Redis 实时并发槽位
set -euo pipefail
cd "$(dirname "$0")/../../.."

PROD_HOST=${GOPS_PROD_HOST:-sub2Prod}
PROD_PG=${GOPS_PROD_PG:-sub2api-postgres}
PROD_REDIS=${GOPS_PROD_REDIS:-sub2api-redis}
PROD_DB=${GOPS_PROD_DB:-sub2api}
PROD_USER=${GOPS_PROD_PG_USER:-sub2api}

LOCAL_PG=${GOPS_PG_CONTAINER:-sub2api-plus-postgres}
LOCAL_REDIS=${GOPS_REDIS_CONTAINER:-sub2api-plus-redis}
DB=${GOPS_DB:-sub2api_plus}
USER=${GOPS_PG_USER:-sub2api}
OFFSET=${GOPS_OFFSET:-10000000}

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

prod() {
  ssh -o BatchMode=yes "$PROD_HOST" \
    "docker exec -i $PROD_PG psql -q -U $PROD_USER -d $PROD_DB -v ON_ERROR_STOP=1"
}

echo "== 1/5 导出生产实体表"
prod >"$TMP/groups.csv" <<'SQL'
\copy (SELECT id,name,platform,COALESCE(status,'active') FROM groups WHERE deleted_at IS NULL) TO STDOUT WITH (FORMAT csv)
SQL
prod >"$TMP/accounts.csv" <<'SQL'
\copy (SELECT id,name,platform,type,COALESCE(credentials,'{}'),COALESCE(extra,'{}'),concurrency,COALESCE(priority,0),status,COALESCE(created_at,now()),COALESCE(updated_at,now()),schedulable,COALESCE(auto_pause_on_expired,false),COALESCE(rate_multiplier,1),COALESCE(quota_dimension,'global') FROM accounts WHERE deleted_at IS NULL) TO STDOUT WITH (FORMAT csv)
SQL
prod >"$TMP/account_groups.csv" <<'SQL'
\copy (SELECT ag.account_id,ag.group_id,ag.priority FROM account_groups ag JOIN accounts a ON a.id=ag.account_id AND a.deleted_at IS NULL JOIN groups g ON g.id=ag.group_id AND g.deleted_at IS NULL) TO STDOUT WITH (FORMAT csv)
SQL
prod >"$TMP/api_keys.csv" <<'SQL'
\copy (SELECT k.id,k.user_id,k.group_id,k.name,k.status FROM api_keys k JOIN groups g ON g.id=k.group_id AND g.deleted_at IS NULL WHERE k.deleted_at IS NULL AND k.status='active') TO STDOUT WITH (FORMAT csv)
SQL
prod >"$TMP/users.csv" <<'SQL'
\copy (SELECT id,email,username FROM users WHERE deleted_at IS NULL) TO STDOUT WITH (FORMAT csv)
SQL

echo "== 2/5 导出 traffic 小时桶（近 24 小时，共有列）"
prod >"$TMP/traffic.csv" <<'SQL'
\copy (SELECT bucket,group_id,account_id,model,requests,errors,limited,ttft_p90,ttft_n,out_tokens,gen_ms,cache_read,cache_total,COALESCE(ttft_p50,0),COALESCE(p50_n,0),COALESCE(rescued,0),COALESCE(midstream,0) FROM plus_dispatch_traffic_hourly WHERE bucket > now() - interval '24 hours' AND group_id IS NOT NULL AND account_id IS NOT NULL) TO STDOUT WITH (FORMAT csv)
SQL

echo "== 3/5 导出最近 24 小时调用日志（流量 top-10 分组）"
prod >"$TMP/usage.csv" <<'SQL'
\copy (WITH top AS (SELECT group_id FROM usage_logs WHERE created_at > now() - interval '24 hours' AND group_id IS NOT NULL GROUP BY group_id ORDER BY count(*) DESC LIMIT 10) SELECT ul.user_id,ul.api_key_id,ul.account_id,ul.group_id,ul.request_id,ul.model,ul.input_tokens,ul.output_tokens,ul.cache_creation_tokens,ul.cache_read_tokens,ul.stream,ul.duration_ms,ul.first_token_ms,ul.created_at FROM usage_logs ul JOIN top ON top.group_id = ul.group_id WHERE ul.created_at > now() - interval '24 hours') TO STDOUT WITH (FORMAT csv)
SQL
prod >"$TMP/ops.csv" <<'SQL'
\copy (WITH top AS (SELECT group_id FROM usage_logs WHERE created_at > now() - interval '24 hours' AND group_id IS NOT NULL GROUP BY group_id ORDER BY count(*) DESC LIMIT 10) SELECT o.user_id,o.api_key_id,o.account_id,o.group_id,o.model,o.stream,o.status_code,o.upstream_status_code,o.error_phase,o.error_type,o.error_message,o.upstream_error_message,o.upstream_error_detail,o.error_body,o.is_business_limited,o.error_owner,o.is_count_tokens,o.created_at FROM ops_error_logs o JOIN top ON top.group_id = o.group_id WHERE o.created_at > now() - interval '24 hours' AND o.user_id IS NOT NULL AND o.api_key_id IS NOT NULL AND o.account_id IS NOT NULL) TO STDOUT WITH (FORMAT csv)
SQL

echo "== 4/5 导入本地（ID +$OFFSET）"
for f in groups accounts account_groups api_keys users traffic usage ops; do
  docker cp "$TMP/$f.csv" "$LOCAL_PG:/tmp/dispatch_snap_$f.csv" >/dev/null
done

docker exec -i "$LOCAL_PG" psql -q -U "$USER" -d "$DB" -v ON_ERROR_STOP=1 <<SQL
BEGIN;

-- 清掉上一次快照
DELETE FROM usage_logs                   WHERE group_id >= $OFFSET OR account_id >= $OFFSET OR api_key_id >= $OFFSET OR user_id >= $OFFSET;
DELETE FROM ops_error_logs               WHERE group_id >= $OFFSET OR account_id >= $OFFSET OR api_key_id >= $OFFSET OR user_id >= $OFFSET;
DELETE FROM plus_dispatch_traffic_hourly WHERE group_id >= $OFFSET OR account_id >= $OFFSET;
DELETE FROM account_groups               WHERE group_id >= $OFFSET;
DELETE FROM api_keys                     WHERE id >= $OFFSET;
DELETE FROM accounts                     WHERE id >= $OFFSET;
DELETE FROM groups                       WHERE id >= $OFFSET OR name LIKE '%.snap';
DELETE FROM users                        WHERE id >= $OFFSET;

-- 临时暂存表（无约束）
CREATE TEMP TABLE stg_groups       (id bigint, name text, platform text, status text);
CREATE TEMP TABLE stg_accounts     (id bigint, name text, platform text, type text, credentials jsonb, extra jsonb, concurrency int, priority int, status text, created_at timestamptz, updated_at timestamptz, schedulable bool, auto_pause_on_expired bool, rate_multiplier numeric, quota_dimension text);
CREATE TEMP TABLE stg_account_grps (account_id bigint, group_id bigint, priority int);
CREATE TEMP TABLE stg_api_keys     (id bigint, user_id bigint, group_id bigint, name text, status text);
CREATE TEMP TABLE stg_users        (id bigint, email text, username text);
CREATE TEMP TABLE stg_traffic      (bucket timestamptz, group_id bigint, account_id bigint, model text, requests bigint, errors bigint, limited bigint, ttft_p90 numeric, ttft_n bigint, out_tokens bigint, gen_ms bigint, cache_read bigint, cache_total bigint, ttft_p50 numeric, p50_n bigint, rescued bigint, midstream bigint);
CREATE TEMP TABLE stg_usage        (user_id bigint, api_key_id bigint, account_id bigint, group_id bigint, request_id text, model text, input_tokens int, output_tokens int, cache_creation_tokens int, cache_read_tokens int, stream bool, duration_ms int, first_token_ms int, created_at timestamptz);
CREATE TEMP TABLE stg_ops          (user_id bigint, api_key_id bigint, account_id bigint, group_id bigint, model text, stream bool, status_code int, upstream_status_code int, error_phase text, error_type text, error_message text, upstream_error_message text, upstream_error_detail text, error_body text, is_business_limited bool, error_owner text, is_count_tokens bool, created_at timestamptz);

\copy stg_groups       FROM '/tmp/dispatch_snap_groups.csv'       WITH (FORMAT csv)
\copy stg_accounts     FROM '/tmp/dispatch_snap_accounts.csv'     WITH (FORMAT csv)
\copy stg_account_grps FROM '/tmp/dispatch_snap_account_groups.csv' WITH (FORMAT csv)
\copy stg_api_keys     FROM '/tmp/dispatch_snap_api_keys.csv'     WITH (FORMAT csv)
\copy stg_users        FROM '/tmp/dispatch_snap_users.csv'        WITH (FORMAT csv)
\copy stg_traffic      FROM '/tmp/dispatch_snap_traffic.csv'      WITH (FORMAT csv)
\copy stg_usage        FROM '/tmp/dispatch_snap_usage.csv'        WITH (FORMAT csv)
\copy stg_ops          FROM '/tmp/dispatch_snap_ops.csv'          WITH (FORMAT csv)

INSERT INTO users (id,email,username,password_hash)
SELECT id+$OFFSET, email||'.snap'||(id+$OFFSET)::text, COALESCE(username,email), 'snap-placeholder'
FROM stg_users ON CONFLICT DO NOTHING;

INSERT INTO groups (id,name,platform,status)
SELECT id+$OFFSET, name||'.snap', platform, status FROM stg_groups ON CONFLICT DO NOTHING;

INSERT INTO accounts (id,name,platform,type,credentials,extra,concurrency,priority,status,created_at,updated_at,schedulable,auto_pause_on_expired,rate_multiplier,quota_dimension)
SELECT id+$OFFSET,name,platform,type,credentials,extra,COALESCE(concurrency,0),COALESCE(priority,0),
       status,created_at,updated_at,schedulable,auto_pause_on_expired,rate_multiplier,quota_dimension
FROM stg_accounts;

INSERT INTO account_groups (account_id,group_id,priority)
SELECT account_id+$OFFSET, group_id+$OFFSET, priority FROM stg_account_grps;

INSERT INTO api_keys (id,user_id,group_id,name,key,status)
SELECT k.id+$OFFSET, k.user_id+$OFFSET, k.group_id+$OFFSET, k.name,
       'snap-'||(k.id+$OFFSET)::text, k.status
FROM stg_api_keys k
WHERE EXISTS (SELECT 1 FROM stg_groups  g WHERE g.id=k.group_id)
  AND EXISTS (SELECT 1 FROM stg_users   u WHERE u.id=k.user_id)
ON CONFLICT DO NOTHING;

INSERT INTO plus_dispatch_traffic_hourly
       (bucket,group_id,account_id,model,requests,errors,limited,ttft_p90,ttft_n,
        out_tokens,gen_ms,cache_read,cache_total,ttft_p50,p50_n,rescued,midstream)
SELECT bucket, group_id+$OFFSET, account_id+$OFFSET, model,
       requests,errors,limited,ttft_p90,ttft_n,out_tokens,gen_ms,cache_read,cache_total,
       ttft_p50,p50_n,rescued,midstream
FROM stg_traffic
WHERE EXISTS (SELECT 1 FROM stg_groups   g WHERE g.id=group_id)
  AND EXISTS (SELECT 1 FROM stg_accounts a WHERE a.id=account_id)
ON CONFLICT DO NOTHING;

INSERT INTO usage_logs (user_id,api_key_id,account_id,group_id,request_id,model,input_tokens,output_tokens,cache_creation_tokens,cache_read_tokens,stream,duration_ms,first_token_ms,created_at)
SELECT u.user_id+$OFFSET,u.api_key_id+$OFFSET,u.account_id+$OFFSET,u.group_id+$OFFSET,
       u.request_id,u.model,u.input_tokens,u.output_tokens,u.cache_creation_tokens,u.cache_read_tokens,
       u.stream,u.duration_ms,u.first_token_ms,u.created_at
FROM stg_usage u
WHERE EXISTS (SELECT 1 FROM stg_groups   g WHERE g.id=u.group_id)
  AND EXISTS (SELECT 1 FROM stg_accounts a WHERE a.id=u.account_id)
  AND EXISTS (SELECT 1 FROM stg_api_keys k WHERE k.id=u.api_key_id)
  AND EXISTS (SELECT 1 FROM stg_users    s WHERE s.id=u.user_id);

INSERT INTO ops_error_logs (user_id,api_key_id,account_id,group_id,model,stream,status_code,upstream_status_code,error_phase,error_type,error_message,upstream_error_message,upstream_error_detail,error_body,is_business_limited,error_owner,is_count_tokens,created_at)
SELECT o.user_id+$OFFSET,o.api_key_id+$OFFSET,o.account_id+$OFFSET,o.group_id+$OFFSET,
       o.model,o.stream,o.status_code,o.upstream_status_code,o.error_phase,o.error_type,
       o.error_message,o.upstream_error_message,o.upstream_error_detail,o.error_body,
       o.is_business_limited,o.error_owner,o.is_count_tokens,o.created_at
FROM stg_ops o
WHERE EXISTS (SELECT 1 FROM stg_groups   g WHERE g.id=o.group_id)
  AND EXISTS (SELECT 1 FROM stg_accounts a WHERE a.id=o.account_id)
  AND EXISTS (SELECT 1 FROM stg_api_keys k WHERE k.id=o.api_key_id)
  AND EXISTS (SELECT 1 FROM stg_users    s WHERE s.id=o.user_id);

SELECT setval(pg_get_serial_sequence('users','id'),    GREATEST((SELECT max(id) FROM users),    1));
SELECT setval(pg_get_serial_sequence('groups','id'),   GREATEST((SELECT max(id) FROM groups),   1));
SELECT setval(pg_get_serial_sequence('accounts','id'), GREATEST((SELECT max(id) FROM accounts), 1));
SELECT setval(pg_get_serial_sequence('api_keys','id'), GREATEST((SELECT max(id) FROM api_keys), 1));

COMMIT;
SQL

echo "== 5/5 同步 Redis 实时并发槽位"
SLOTS=$(ssh -o BatchMode=yes "$PROD_HOST" \
  "docker exec $PROD_REDIS sh -c 'redis-cli --scan --pattern \"concurrency:api_key:*\" | while read k; do n=\$(redis-cli zcard \$k); [ \"\$n\" -gt 0 ] && echo \"\$k \$n\"; done'")
NOW=$(date +%s)
: >"$TMP/redis.txt"
while read -r key n; do
  [ -z "${key:-}" ] && continue
  id=${key##*:}
  new=$((id + OFFSET))
  for i in $(seq 1 "${n:-0}"); do
    echo "ZADD concurrency:api_key:$new $NOW snap-$new-$i" >>"$TMP/redis.txt"
  done
  echo "EXPIRE concurrency:api_key:$new 900" >>"$TMP/redis.txt"
done <<<"$SLOTS"
[ -s "$TMP/redis.txt" ] && docker exec -i "$LOCAL_REDIS" redis-cli --pipe <"$TMP/redis.txt" >/dev/null

echo "== 完成。本地快照统计："
docker exec -i "$LOCAL_PG" psql -At -U "$USER" -d "$DB" <<SQL
SELECT 'groups' AS tbl, count(*) FROM groups WHERE id >= $OFFSET
UNION ALL SELECT 'accounts', count(*) FROM accounts WHERE id >= $OFFSET
UNION ALL SELECT 'traffic_rows', count(*) FROM plus_dispatch_traffic_hourly WHERE group_id >= $OFFSET
UNION ALL SELECT 'usage_15m', count(*) FROM usage_logs WHERE group_id >= $OFFSET AND created_at > now()-interval '15 minutes'
UNION ALL SELECT 'usage_24h', count(*) FROM usage_logs WHERE group_id >= $OFFSET AND created_at > now()-interval '24 hours'
UNION ALL SELECT 'ops_24h', count(*) FROM ops_error_logs WHERE group_id >= $OFFSET AND created_at > now()-interval '24 hours';
SQL
