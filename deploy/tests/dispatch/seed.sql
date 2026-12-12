-- Synthetic, idempotent seed dataset for plus/dispatch E2E verification.
-- Safe for local/CI verification: contains zero production credentials, zero PII,
-- and cleans/replaces only records tagged with the `seed-dispatch-` marker.
--
-- Usage:
--   psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -f deploy/tests/dispatch/seed.sql
--   # Or via deploy/tests/dispatch/seed.sh (also seeds Redis concurrency keys)

BEGIN;

-- 1) Clean previous synthetic log rows
DELETE FROM usage_logs WHERE request_id LIKE 'seed-dispatch-%';
DELETE FROM ops_error_logs WHERE request_id LIKE 'seed-dispatch-%';

-- 2) Ensure synthetic users exist (RFC 2606 .invalid domain, disabled password hash)
INSERT INTO users (email, username, password_hash, role, balance, concurrency, status)
VALUES
  ('seed-dispatch-u1@example.invalid', 'seed-dispatch-alpha', '!seed-disabled-login', 'user', 500.0, 10, 'active'),
  ('seed-dispatch-u2@example.invalid', 'seed-dispatch-beta',  '!seed-disabled-login', 'user', 250.0,  8, 'active')
ON CONFLICT (email) WHERE deleted_at IS NULL DO NOTHING;

-- 3) Ensure synthetic upstream accounts exist (empty credentials JSONB)
INSERT INTO accounts (name, platform, type, credentials, extra, concurrency, priority, status, schedulable)
SELECT v.name, v.platform, 'apikey', '{}'::jsonb, '{}'::jsonb, v.concurrency, 50, 'active', TRUE
FROM (VALUES
  ('seed-dispatch-acc-ant-1', 'anthropic', 10),
  ('seed-dispatch-acc-ant-2', 'anthropic',  8),
  ('seed-dispatch-acc-ant-3', 'anthropic',  6),
  ('seed-dispatch-acc-oai-1', 'openai',     8)
) AS v(name, platform, concurrency)
WHERE NOT EXISTS (
  SELECT 1 FROM accounts a WHERE a.name = v.name AND a.deleted_at IS NULL
);

-- 4) Ensure synthetic groups exist (anthropic healthy/warn/bad + openai + composite)
INSERT INTO groups (name, platform, status, rate_multiplier)
VALUES
  ('seed-dispatch-anthropic-healthy', 'anthropic', 'active', 1.0),
  ('seed-dispatch-anthropic-warn',    'anthropic', 'active', 1.0),
  ('seed-dispatch-anthropic-bad',     'anthropic', 'active', 1.0),
  ('seed-dispatch-openai-healthy',    'openai',    'active', 1.0),
  ('seed-dispatch-composite-pool',    'composite', 'active', 1.0)
ON CONFLICT (name) WHERE deleted_at IS NULL DO NOTHING;

-- 5) Bind accounts to groups (acc-ant-2 intentionally spans warn + bad + composite for cross-group tests)
INSERT INTO account_groups (account_id, group_id, priority)
SELECT a.id, g.id, 50
FROM (VALUES
  ('seed-dispatch-acc-ant-1', 'seed-dispatch-anthropic-healthy'),
  ('seed-dispatch-acc-ant-3', 'seed-dispatch-anthropic-healthy'),
  ('seed-dispatch-acc-ant-1', 'seed-dispatch-anthropic-warn'),
  ('seed-dispatch-acc-ant-2', 'seed-dispatch-anthropic-warn'),
  ('seed-dispatch-acc-ant-2', 'seed-dispatch-anthropic-bad'),
  ('seed-dispatch-acc-ant-3', 'seed-dispatch-anthropic-bad'),
  ('seed-dispatch-acc-oai-1', 'seed-dispatch-openai-healthy'),
  ('seed-dispatch-acc-ant-2', 'seed-dispatch-composite-pool'),
  ('seed-dispatch-acc-oai-1', 'seed-dispatch-composite-pool')
) AS m(acc_name, grp_name)
JOIN accounts a ON a.name = m.acc_name AND a.deleted_at IS NULL
JOIN groups g   ON g.name = m.grp_name AND g.deleted_at IS NULL
ON CONFLICT (account_id, group_id) DO NOTHING;

-- 6) Ensure synthetic API keys exist for both synthetic users across target groups
INSERT INTO api_keys (user_id, key, name, group_id, status)
SELECT u.id,
       format('sk-seed-dispatch-g%s-u%s', g.id, u.id),
       format('seed-dispatch-key-%s-%s', g.id, u.username),
       g.id,
       'active'
FROM groups g
CROSS JOIN users u
WHERE g.name LIKE 'seed-dispatch-%' AND g.deleted_at IS NULL
  AND u.email IN ('seed-dispatch-u1@example.invalid', 'seed-dispatch-u2@example.invalid')
  AND u.deleted_at IS NULL
ON CONFLICT (key) DO NOTHING;

-- 7) Build target group/account/key lookup tables for deterministic seeding
CREATE TEMP TABLE disp_target ON COMMIT DROP AS
SELECT g.id AS group_id,
       g.platform,
       g.name,
       CASE g.name
         WHEN 'seed-dispatch-anthropic-healthy' THEN 1
         WHEN 'seed-dispatch-openai-healthy'    THEN 1
         WHEN 'seed-dispatch-anthropic-warn'    THEN 2
         WHEN 'seed-dispatch-composite-pool'    THEN 2
         ELSE 3
       END AS tier
FROM groups g
WHERE g.name LIKE 'seed-dispatch-%' AND g.deleted_at IS NULL;

CREATE TEMP TABLE disp_keys ON COMMIT DROP AS
SELECT t.group_id, t.platform, t.tier,
       k1.id AS key1_id, k1.user_id AS user1_id,
       k2.id AS key2_id, k2.user_id AS user2_id
FROM disp_target t
JOIN users u1 ON u1.email = 'seed-dispatch-u1@example.invalid' AND u1.deleted_at IS NULL
JOIN users u2 ON u2.email = 'seed-dispatch-u2@example.invalid' AND u2.deleted_at IS NULL
JOIN api_keys k1 ON k1.group_id = t.group_id AND k1.user_id = u1.id AND k1.deleted_at IS NULL
JOIN api_keys k2 ON k2.group_id = t.group_id AND k2.user_id = u2.id AND k2.deleted_at IS NULL;

CREATE TEMP TABLE disp_accs ON COMMIT DROP AS
SELECT t.group_id,
       array_agg(DISTINCT a.id ORDER BY a.id) AS ids,
       MAX(CASE WHEN a.name = 'seed-dispatch-acc-ant-2' THEN a.id END) AS shared_bad_id
FROM disp_target t
JOIN account_groups ag ON ag.group_id = t.group_id
JOIN accounts a ON a.id = ag.account_id AND a.status = 'active' AND a.schedulable AND a.deleted_at IS NULL
GROUP BY t.group_id;

-- 8) Seed synthetic usage_logs across 24 UTC hours
--    h=0 falls in the last 12 minutes (visible in 15m / 1h / 24h).
--    h=1 falls 20-55 minutes ago (populates prior-1h ΔCache baseline >= 50,000 tokens for 15m window).
--    Includes stream=true, first_token_ms, output_tokens >= 50, cache_read_tokens, and actual_cost.
INSERT INTO usage_logs (
  user_id, api_key_id, account_id, request_id, model, requested_model,
  input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
  actual_cost, stream, duration_ms, first_token_ms, created_at, group_id
)
SELECT
  CASE WHEN n % 3 = 0 THEN k.user2_id ELSE k.user1_id END,
  CASE WHEN n % 3 = 0 THEN k.key2_id  ELSE k.key1_id  END,
  acc.ids[1 + (n % array_length(acc.ids, 1))],
  format('seed-dispatch-u-%s-%s-%s', t.group_id, h, n),
  CASE t.platform
    WHEN 'anthropic' THEN CASE WHEN n % 3 = 0 THEN 'claude-opus-4-6' ELSE 'claude-sonnet-4-6' END
    WHEN 'openai'    THEN CASE WHEN n % 3 = 0 THEN 'gpt-5.2' ELSE 'gpt-5-mini' END
    ELSE CASE WHEN n % 2 = 0 THEN 'claude-sonnet-4-6' ELSE 'gpt-5-mini' END
  END,
  CASE t.platform
    WHEN 'anthropic' THEN CASE WHEN n % 3 = 0 THEN 'claude-opus-4-6' ELSE 'claude-sonnet-4-6' END
    WHEN 'openai'    THEN CASE WHEN n % 3 = 0 THEN 'gpt-5.2' ELSE 'gpt-5-mini' END
    ELSE CASE WHEN n % 2 = 0 THEN 'claude-sonnet-4-6' ELSE 'gpt-5-mini' END
  END,
  -- input_tokens (enough volume in h=0 & h=1 so cache_total >= 50,000)
  1200 + (n * 37) % 800,
  -- output_tokens >= 50 so tps_n counts every streaming sample
  120 + (n * 29) % 280,
  200,
  -- cache_read_tokens: tier 2 drops sharply in h=0 vs h=1 to exercise ΔCache alert
  CASE
    WHEN t.tier = 1 THEN 1800
    WHEN t.tier = 2 AND h = 0 THEN 400
    WHEN t.tier = 2 AND h >= 1 THEN 3600
    ELSE 250
  END,
  -- actual_cost (USD)
  ROUND((0.02 + ((n % 7) * 0.015))::numeric, 6),
  TRUE,
  -- duration_ms strictly > first_token_ms
  (CASE t.tier WHEN 1 THEN 900 WHEN 2 THEN 2600 ELSE 5200 END + (n * 97) % 1200)
    + 1200 + (120 + (n * 29) % 280) * 25,
  -- first_token_ms
  CASE t.tier
    WHEN 1 THEN 900 + (n * 97) % 800
    WHEN 2 THEN 2600 + (n * 131) % 1200
    ELSE 5200 + (n * 211) % 2200
  END,
  CASE
    WHEN h = 0 THEN now() - ((n % 12) + 1) * interval '1 minute'
    WHEN h = 1 THEN now() - (20 + (n % 35)) * interval '1 minute'
    ELSE date_trunc('hour', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
         - (h || ' hours')::interval + ((n % 50) + 1) * interval '1 minute'
  END,
  t.group_id
FROM disp_target t
JOIN disp_keys k ON k.group_id = t.group_id
JOIN disp_accs acc ON acc.group_id = t.group_id
CROSS JOIN generate_series(0, 23) AS h
CROSS JOIN generate_series(1, CASE t.tier WHEN 1 THEN 36 WHEN 2 THEN 24 ELSE 16 END) AS n;

-- 9) Seed synthetic ops_error_logs covering:
--    - 429 rate limit
--    - 500 upstream error
--    - 504 timeout with upstream_status_code = 0
--    - error_phase = 'account_auth' with 401/403
--    - cyber_policy (status_code = 200)
--    - 503 with is_business_limited = true, error_phase = 'routing', account_id = NULL
--    - Recovered failover rows with upstream_errors multi-hop JSONB
INSERT INTO ops_error_logs (
  request_id, user_id, api_key_id, account_id, group_id, platform, model, requested_model, stream,
  error_phase, error_type, status_code, is_business_limited, is_count_tokens,
  error_owner, error_source, error_message, upstream_status_code, upstream_error_message,
  upstream_errors, duration_ms, time_to_first_token_ms, created_at
)
SELECT
  format('seed-dispatch-e-%s-%s-%s', t.group_id, h, n),
  CASE WHEN n % 2 = 0 THEN k.user2_id ELSE k.user1_id END,
  CASE WHEN n % 2 = 0 THEN k.key2_id  ELSE k.key1_id  END,
  CASE
    WHEN (n % 7) = 6 AND t.tier = 3 THEN NULL
    WHEN acc.shared_bad_id IS NOT NULL AND (n % 2 = 0) THEN acc.shared_bad_id
    ELSE acc.ids[1 + (n % array_length(acc.ids, 1))]
  END,
  t.group_id,
  t.platform,
  CASE t.platform
    WHEN 'openai' THEN 'gpt-5-mini'
    WHEN 'composite' THEN CASE WHEN n % 2 = 0 THEN 'claude-sonnet-4-6' ELSE 'gpt-5-mini' END
    ELSE 'claude-sonnet-4-6'
  END,
  CASE t.platform
    WHEN 'openai' THEN 'gpt-5-mini'
    WHEN 'composite' THEN CASE WHEN n % 2 = 0 THEN 'claude-sonnet-4-6' ELSE 'gpt-5-mini' END
    ELSE 'claude-sonnet-4-6'
  END,
  TRUE,
  -- error_phase
  CASE n % 7
    WHEN 0 THEN 'upstream'
    WHEN 1 THEN 'upstream'
    WHEN 2 THEN 'network'
    WHEN 3 THEN 'account_auth'
    WHEN 4 THEN 'account_auth'
    WHEN 5 THEN 'upstream'
    ELSE CASE WHEN t.tier = 3 THEN 'routing' ELSE 'upstream' END
  END,
  -- error_type
  CASE n % 7
    WHEN 0 THEN 'rate_limit'
    WHEN 1 THEN 'upstream_error'
    WHEN 2 THEN 'first_output_timeout'
    WHEN 3 THEN 'authentication'
    WHEN 4 THEN 'upstream_forbidden'
    WHEN 5 THEN 'cyber_policy'
    ELSE CASE WHEN t.tier = 3 THEN 'account_pool_unavailable' ELSE 'rate_limit' END
  END,
  -- status_code
  CASE n % 7
    WHEN 0 THEN 429
    WHEN 1 THEN 500
    WHEN 2 THEN 504
    WHEN 3 THEN 401
    WHEN 4 THEN 403
    WHEN 5 THEN 200
    ELSE CASE WHEN t.tier = 3 THEN 503 ELSE 429 END
  END,
  -- is_business_limited: true for 503 routing exhaustion to verify it is NOT swallowed
  (n % 7 = 6 AND t.tier = 3),
  FALSE,
  CASE WHEN n % 7 = 6 AND t.tier = 3 THEN 'platform' ELSE 'provider' END,
  CASE WHEN n % 7 IN (2, 6) THEN 'gateway' ELSE 'upstream_http' END,
  CASE n % 7
    WHEN 0 THEN 'upstream rate limited'
    WHEN 1 THEN 'upstream returned 500'
    WHEN 2 THEN 'first output timeout'
    WHEN 3 THEN 'invalid api key'
    WHEN 4 THEN 'upstream forbidden 403'
    WHEN 5 THEN 'blocked by content policy'
    ELSE CASE WHEN t.tier = 3 THEN 'No available accounts' ELSE 'upstream rate limited' END
  END,
  -- upstream_status_code (0 for 504 & 503)
  CASE n % 7
    WHEN 0 THEN 429
    WHEN 1 THEN 500
    WHEN 2 THEN 0
    WHEN 3 THEN 401
    WHEN 4 THEN 403
    WHEN 5 THEN 200
    ELSE CASE WHEN t.tier = 3 THEN 0 ELSE 429 END
  END,
  CASE n % 7
    WHEN 0 THEN 'rate_limit_error'
    WHEN 1 THEN 'internal server error'
    WHEN 2 THEN ''
    WHEN 3 THEN 'authentication_error'
    WHEN 4 THEN 'forbidden'
    WHEN 5 THEN 'content_policy_violation'
    ELSE ''
  END,
  NULL::jsonb,
  8000 + (n * 400) % 12000,
  CASE WHEN n % 7 IN (2, 6) THEN NULL ELSE 2200 END,
  CASE
    WHEN h = 0 THEN now() - ((n % 12) + 1) * interval '1 minute'
    ELSE date_trunc('hour', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
         - (h || ' hours')::interval + ((n % 50) + 1) * interval '1 minute'
  END
FROM disp_target t
JOIN disp_keys k ON k.group_id = t.group_id
JOIN disp_accs acc ON acc.group_id = t.group_id
CROSS JOIN generate_series(0, 23) AS h
CROSS JOIN generate_series(1, CASE t.tier WHEN 1 THEN 1 WHEN 2 THEN 4 ELSE 8 END) AS n
WHERE NOT (t.tier = 1 AND n % 7 IN (5, 6));

-- 10) Seed Recovered failover rows with multi-hop upstream_errors JSONB
INSERT INTO ops_error_logs (
  request_id, user_id, api_key_id, account_id, group_id, platform, model, requested_model, stream,
  error_phase, error_type, status_code, is_business_limited, is_count_tokens,
  error_owner, error_source, error_message, upstream_status_code, upstream_error_message,
  upstream_errors, duration_ms, time_to_first_token_ms, created_at
)
SELECT
  format('seed-dispatch-r-%s-%s', t.group_id, h),
  k.user1_id,
  k.key1_id,
  COALESCE(acc.shared_bad_id, acc.ids[1]),
  t.group_id,
  t.platform,
  CASE t.platform WHEN 'openai' THEN 'gpt-5-mini' ELSE 'claude-sonnet-4-6' END,
  CASE t.platform WHEN 'openai' THEN 'gpt-5-mini' ELSE 'claude-sonnet-4-6' END,
  TRUE,
  'upstream',
  'upstream_error',
  200,
  FALSE,
  FALSE,
  'provider',
  'gateway',
  'Recovered by failover: upstream returned 502',
  502,
  'bad gateway',
  jsonb_build_array(
    jsonb_build_object(
      'account_id', COALESCE(acc.shared_bad_id, acc.ids[1]),
      'upstream_status_code', 429,
      'kind', 'rate_limit',
      'stage', 'upstream',
      'message', 'rate limit'
    ),
    jsonb_build_object(
      'account_id', acc.ids[1 + (1 % array_length(acc.ids, 1))],
      'upstream_status_code', 502,
      'kind', 'upstream_error',
      'stage', 'upstream',
      'message', 'bad gateway'
    )
  ),
  14000,
  2900,
  CASE
    WHEN h = 0 THEN now() - ((h % 10) + 2) * interval '1 minute'
    ELSE date_trunc('hour', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
         - (h || ' hours')::interval + 15 * interval '1 minute'
  END
FROM disp_target t
JOIN disp_keys k ON k.group_id = t.group_id
JOIN disp_accs acc ON acc.group_id = t.group_id
CROSS JOIN generate_series(0, 23) AS h
WHERE t.tier >= 2;

-- 11) Reset dispatch_traffic_basis and refresh plus_dispatch_traffic_hourly for immediate 24h visibility
DELETE FROM plus_settings WHERE key = 'dispatch_traffic_basis';
DELETE FROM plus_dispatch_traffic_hourly WHERE group_id IN (SELECT group_id FROM disp_target);

WITH usage_hourly AS (
  SELECT
    date_trunc('hour', u.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket,
    u.group_id,
    u.account_id,
    COALESCE(NULLIF(u.requested_model, ''), u.model) AS model,
    COUNT(*)::int AS requests,
    percentile_cont(0.9) WITHIN GROUP (ORDER BY u.first_token_ms) FILTER (WHERE u.stream AND u.first_token_ms IS NOT NULL) AS ttft_p90,
    COUNT(*) FILTER (WHERE u.stream AND u.first_token_ms IS NOT NULL)::int AS ttft_n,
    percentile_cont(0.5) WITHIN GROUP (ORDER BY u.first_token_ms) FILTER (WHERE u.stream AND u.first_token_ms IS NOT NULL) AS ttft_p50,
    COALESCE(SUM(u.output_tokens) FILTER (WHERE u.stream AND u.output_tokens >= 50 AND u.duration_ms > COALESCE(u.first_token_ms, 0)), 0) AS out_tokens,
    COALESCE(SUM(u.duration_ms - COALESCE(u.first_token_ms, 0)) FILTER (WHERE u.stream AND u.output_tokens >= 50 AND u.duration_ms > COALESCE(u.first_token_ms, 0)), 0) AS gen_ms,
    COUNT(*) FILTER (WHERE u.stream AND u.output_tokens >= 50 AND u.duration_ms > COALESCE(u.first_token_ms, 0)) AS tps_n,
    COALESCE(SUM(u.cache_read_tokens), 0) AS cache_read,
    COALESCE(SUM(u.input_tokens + u.cache_read_tokens + u.cache_creation_tokens), 0) AS cache_total
  FROM usage_logs u
  JOIN disp_target t ON t.group_id = u.group_id
  WHERE u.request_id LIKE 'seed-dispatch-%'
  GROUP BY 1, 2, 3, 4
),
err_client AS (
  SELECT
    date_trunc('hour', o.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket,
    o.group_id,
    COALESCE(NULLIF(o.account_id, 0), 0) AS account_id,
    COALESCE(NULLIF(o.requested_model, ''), NULLIF(o.model, ''), '') AS model,
    COUNT(*) FILTER (WHERE COALESCE(NULLIF(o.account_id, 0), 0) > 0 AND COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) <> 429)::int AS errors,
    COUNT(*) FILTER (WHERE COALESCE(NULLIF(o.account_id, 0), 0) > 0 AND COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) = 429)::int AS limited,
    COUNT(*) FILTER (WHERE o.error_type <> 'cyber_policy' AND COALESCE(o.status_code, 0) > 0 AND COALESCE(o.status_code, 0) < 400 AND o.error_message LIKE 'Recovered%')::int AS rescued,
    COUNT(*) FILTER (WHERE (o.error_type = 'cyber_policy' OR COALESCE(o.status_code, 0) >= 400) AND COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) <> 429) AS client_errors,
    COUNT(*) FILTER (WHERE (o.error_type = 'cyber_policy' OR COALESCE(o.status_code, 0) >= 400) AND COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) = 429) AS client_limited,
    COUNT(*) FILTER (WHERE (o.error_type = 'cyber_policy' OR COALESCE(o.status_code, 0) >= 400) AND (o.error_phase = 'account_auth' OR COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) IN (401, 402, 403))) AS auth_fail,
    COUNT(*) FILTER (WHERE (o.error_type = 'cyber_policy' OR COALESCE(o.status_code, 0) >= 400) AND o.error_phase = 'network') AS timeout_fail,
    COUNT(*) FILTER (WHERE (o.error_type = 'cyber_policy' OR COALESCE(o.status_code, 0) >= 400) AND o.status_code <> 503 AND o.error_phase NOT IN ('account_auth', 'network') AND COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) >= 500) AS upstream_5xx,
    COUNT(*) FILTER (WHERE o.status_code = 503 AND (COALESCE(o.account_id, 0) = 0 OR o.error_phase = 'routing')) AS no_account_fail
  FROM ops_error_logs o
  JOIN disp_target t ON t.group_id = o.group_id
  WHERE o.request_id LIKE 'seed-dispatch-%'
  GROUP BY 1, 2, 3, 4
),
err_hops_raw AS (
  SELECT
    date_trunc('hour', o.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket,
    o.group_id,
    (h->>'account_id')::bigint AS account_id,
    COALESCE(NULLIF(o.requested_model, ''), NULLIF(o.model, ''), '') AS model,
    COALESCE(NULLIF((h->>'upstream_status_code')::int, 0), COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0)) AS hop_status
  FROM ops_error_logs o
  JOIN disp_target t ON t.group_id = o.group_id
  CROSS JOIN LATERAL jsonb_array_elements(o.upstream_errors) AS h
  WHERE o.request_id LIKE 'seed-dispatch-%'
    AND o.upstream_errors IS NOT NULL
    AND jsonb_array_length(o.upstream_errors) > 0
    AND COALESCE((h->>'account_id')::bigint, 0) > 0
  UNION ALL
  SELECT
    date_trunc('hour', o.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket,
    o.group_id,
    o.account_id,
    COALESCE(NULLIF(o.requested_model, ''), NULLIF(o.model, ''), '') AS model,
    COALESCE(NULLIF(o.upstream_status_code, 0), o.status_code, 0) AS hop_status
  FROM ops_error_logs o
  JOIN disp_target t ON t.group_id = o.group_id
  WHERE o.request_id LIKE 'seed-dispatch-%'
    AND (o.upstream_errors IS NULL OR jsonb_array_length(o.upstream_errors) = 0)
    AND COALESCE(o.account_id, 0) > 0
),
err_attempts AS (
  SELECT
    bucket, group_id, account_id, model,
    COUNT(*) FILTER (WHERE hop_status <> 429) AS attempt_errors,
    COUNT(*) FILTER (WHERE hop_status = 429) AS attempt_limited
  FROM err_hops_raw
  GROUP BY 1, 2, 3, 4
),
combined_keys AS (
  SELECT bucket, group_id, account_id, model FROM usage_hourly
  UNION
  SELECT bucket, group_id, account_id, model FROM err_client
  UNION
  SELECT bucket, group_id, account_id, model FROM err_attempts
)
INSERT INTO plus_dispatch_traffic_hourly (
  bucket, group_id, account_id, model,
  requests, errors, limited, ttft_p90, ttft_n, out_tokens, gen_ms, cache_read, cache_total,
  ttft_p50, p50_n, rescued, midstream, tps_n,
  client_errors, client_limited, attempt_errors, attempt_limited,
  auth_fail, upstream_5xx, timeout_fail, no_account_fail
)
SELECT
  k.bucket, k.group_id, k.account_id, k.model,
  COALESCE(u.requests, 0),
  COALESCE(c.errors, 0),
  COALESCE(c.limited, 0),
  u.ttft_p90,
  COALESCE(u.ttft_n, 0),
  COALESCE(u.out_tokens, 0),
  COALESCE(u.gen_ms, 0),
  COALESCE(u.cache_read, 0),
  COALESCE(u.cache_total, 0),
  u.ttft_p50,
  COALESCE(u.ttft_n, 0),
  COALESCE(c.rescued, 0),
  0,
  COALESCE(u.tps_n, 0),
  COALESCE(c.client_errors, 0),
  COALESCE(c.client_limited, 0),
  COALESCE(a.attempt_errors, 0),
  COALESCE(a.attempt_limited, 0),
  COALESCE(c.auth_fail, 0),
  COALESCE(c.upstream_5xx, 0),
  COALESCE(c.timeout_fail, 0),
  COALESCE(c.no_account_fail, 0)
FROM combined_keys k
LEFT JOIN usage_hourly u ON u.bucket = k.bucket AND u.group_id = k.group_id AND u.account_id = k.account_id AND u.model = k.model
LEFT JOIN err_client   c ON c.bucket = k.bucket AND c.group_id = k.group_id AND c.account_id = k.account_id AND c.model = k.model
LEFT JOIN err_attempts a ON a.bucket = k.bucket AND a.group_id = k.group_id AND a.account_id = k.account_id AND a.model = k.model
ON CONFLICT (bucket, group_id, account_id, model) DO UPDATE SET
  requests        = EXCLUDED.requests,
  errors          = EXCLUDED.errors,
  limited         = EXCLUDED.limited,
  ttft_p90        = EXCLUDED.ttft_p90,
  ttft_n          = EXCLUDED.ttft_n,
  out_tokens      = EXCLUDED.out_tokens,
  gen_ms          = EXCLUDED.gen_ms,
  cache_read      = EXCLUDED.cache_read,
  cache_total     = EXCLUDED.cache_total,
  ttft_p50        = EXCLUDED.ttft_p50,
  p50_n           = EXCLUDED.p50_n,
  rescued         = EXCLUDED.rescued,
  midstream       = EXCLUDED.midstream,
  tps_n           = EXCLUDED.tps_n,
  client_errors   = EXCLUDED.client_errors,
  client_limited  = EXCLUDED.client_limited,
  attempt_errors  = EXCLUDED.attempt_errors,
  attempt_limited = EXCLUDED.attempt_limited,
  auth_fail       = EXCLUDED.auth_fail,
  upstream_5xx    = EXCLUDED.upstream_5xx,
  timeout_fail    = EXCLUDED.timeout_fail,
  no_account_fail = EXCLUDED.no_account_fail;

COMMIT;

-- Summary check
SELECT g.id, g.platform, g.name,
       COUNT(*) FILTER (WHERE u.created_at >= now() - interval '15 minutes') AS req_15m,
       COUNT(*) AS req_24h
FROM groups g
JOIN usage_logs u ON u.group_id = g.id AND u.request_id LIKE 'seed-dispatch-%'
GROUP BY 1, 2, 3
ORDER BY 2, 1;
