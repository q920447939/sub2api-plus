#!/usr/bin/env bash
# Portable, idempotent E2E seed script for plus/dispatch (Postgres logs + Redis concurrency).
#
# Usage:
#   deploy/tests/dispatch/seed.sh
#
# Environment configuration (no hardcoded production hosts or secrets):
#   DATABASE_URL   - Optional full Postgres DSN (overrides PGHOST/PGPORT/PGUSER/PGDATABASE)
#   PGHOST         - Postgres host (default: 127.0.0.1)
#   PGPORT         - Postgres port (default: 5432)
#   PGUSER         - Postgres user (default: sub2api)
#   PGDATABASE     - Postgres database (default: sub2api_plus)
#   REDIS_URL      - Optional full Redis URL (overrides REDIS_HOST/REDIS_PORT)
#   REDIS_HOST     - Redis host (default: 127.0.0.1)
#   REDIS_PORT     - Redis port (default: 6379)
#   REDIS_PASSWORD - Optional Redis password (or use REDISCLI_AUTH)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
cd "$REPO_ROOT"

PG_CONTAINER="${DISPATCH_PG_CONTAINER:-sub2api-plus-postgres}"
REDIS_CONTAINER="${DISPATCH_REDIS_CONTAINER:-sub2api-plus-redis}"

run_psql() {
  if [ "${DISPATCH_FORCE_CONTAINER:-0}" != "1" ] && command -v psql >/dev/null 2>&1; then
    if [ -n "${DATABASE_URL:-}" ]; then
      psql "$DATABASE_URL" -v ON_ERROR_STOP=1 "$@"
    else
      PGHOST="${PGHOST:-127.0.0.1}" \
      PGPORT="${PGPORT:-5432}" \
      PGUSER="${PGUSER:-sub2api}" \
      PGDATABASE="${PGDATABASE:-sub2api_plus}" \
        psql -v ON_ERROR_STOP=1 "$@"
    fi
  else
    docker exec -i "$PG_CONTAINER" psql -v ON_ERROR_STOP=1 \
      -U "${PGUSER:-sub2api}" -d "${PGDATABASE:-sub2api_plus}" "$@"
  fi
}

run_redis() {
  if [ "${DISPATCH_FORCE_CONTAINER:-0}" != "1" ] && command -v redis-cli >/dev/null 2>&1; then
    if [ -n "${REDIS_URL:-}" ]; then
      redis-cli -u "$REDIS_URL" "$@"
    else
      local host="${REDIS_HOST:-127.0.0.1}"
      local port="${REDIS_PORT:-6379}"
      if [ -n "${REDIS_PASSWORD:-}" ]; then
        REDISCLI_AUTH="$REDIS_PASSWORD" redis-cli -h "$host" -p "$port" "$@"
      else
        redis-cli -h "$host" -p "$port" "$@"
      fi
    fi
  else
    docker exec "$REDIS_CONTAINER" redis-cli "$@"
  fi
}

echo "== Seeding Postgres synthetic traffic & error logs"
run_psql -q < deploy/tests/dispatch/seed.sql

echo "== Seeding Redis concurrency slots & active user index"
KEY_ROWS=$(run_psql -At -F' ' -c "
  SELECT k.id, k.user_id,
         CASE g.name
           WHEN 'seed-dispatch-anthropic-healthy' THEN 1
           WHEN 'seed-dispatch-openai-healthy'    THEN 1
           WHEN 'seed-dispatch-anthropic-warn'    THEN 2
           WHEN 'seed-dispatch-composite-pool'    THEN 2
           ELSE 3
         END AS tier
  FROM api_keys k
  JOIN groups g ON g.id = k.group_id AND g.deleted_at IS NULL
  WHERE g.name LIKE 'seed-dispatch-%'
    AND k.key LIKE 'sk-seed-dispatch-%'
    AND k.status = 'active'
    AND k.deleted_at IS NULL
  ORDER BY tier, k.id;
")

ACC_ROWS=$(run_psql -At -F' ' -c "
  SELECT a.id,
         CASE a.name
           WHEN 'seed-dispatch-acc-ant-1' THEN 4
           WHEN 'seed-dispatch-acc-ant-2' THEN 6
           WHEN 'seed-dispatch-acc-ant-3' THEN 2
           ELSE 3
         END AS slots
  FROM accounts a
  WHERE a.name LIKE 'seed-dispatch-%'
    AND a.status = 'active'
    AND a.deleted_at IS NULL
  ORDER BY a.id;
")

NOW=$(date +%s)
ACTIVE_EXPIRE=$((NOW + 900))

while read -r key_id user_id tier; do
  [ -z "${key_id:-}" ] && continue
  case "$tier" in
    1) slots=2 ;;
    2) slots=4 ;;
    *) slots=6 ;;
  esac

  args=(ZADD "concurrency:api_key:${key_id}")
  for i in $(seq 1 "$slots"); do
    args+=("$NOW" "seed-dispatch-k-${key_id}-${i}")
  done
  run_redis "${args[@]}" >/dev/null
  run_redis EXPIRE "concurrency:api_key:${key_id}" 900 >/dev/null
  run_redis ZADD "concurrency:user:active_index" "$ACTIVE_EXPIRE" "$user_id" >/dev/null

  if [ "$tier" = "3" ]; then
    run_redis SET "concurrency:wait:${user_id}" 2 EX 900 >/dev/null
  fi
  echo "  key ${key_id} (user ${user_id}, tier ${tier}) -> ${slots} slots"
done <<< "$KEY_ROWS"

while read -r acc_id slots; do
  [ -z "${acc_id:-}" ] && continue
  args=(ZADD "concurrency:account:${acc_id}")
  for i in $(seq 1 "$slots"); do
    args+=("$NOW" "seed-dispatch-a-${acc_id}-${i}")
  done
  run_redis "${args[@]}" >/dev/null
  run_redis EXPIRE "concurrency:account:${acc_id}" 900 >/dev/null
  run_redis ZADD "concurrency:account:active_index" "$ACTIVE_EXPIRE" "$acc_id" >/dev/null
  echo "  account ${acc_id} -> ${slots} slots"
done <<< "$ACC_ROWS"

echo "done"
