<!-- [plus] 上游调度台 · 分组诊断详情页：6 大核心指标、账号归因、失败构成、24h 整点趋势、线路权重、用户归因与人工设定 -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-group">
      <!-- 面包屑 + 窗口/刷新控件 -->
      <div class="flex flex-wrap items-center gap-3 text-sm text-gray-500">
        <div class="flex items-center gap-1.5" data-testid="dispatch-crumb">
          <router-link
            :to="{ path: `${DISPATCH_BASE}/overview`, query: { window: String(win) } }"
            class="text-primary-600 hover:underline"
          >
            {{ t('plus.dispatchDiag.overview.breadcrumb') }}
          </router-link>
          <template v-if="data">
            <span class="text-gray-400">›</span>
            <router-link
              :to="{ path: `${DISPATCH_BASE}/overview`, query: { platform: data.group.platform, window: String(win) } }"
              class="text-primary-600 hover:underline"
            >
              {{ platformLabel(data.group.platform) }}
            </router-link>
            <span class="text-gray-400">›</span>
            <span class="text-gray-700 dark:text-gray-200">{{ data.group.name }}</span>
          </template>
        </div>

        <span class="flex-1" />

        <!-- 窗口切换（全页联动） -->
        <div
          class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-800"
          role="group"
          data-testid="dispatch-window-tabs"
        >
          <button
            v-for="w in DIAG_WINDOWS"
            :key="w"
            type="button"
            class="rounded-md px-2.5 py-1 text-xs font-medium transition-colors"
            :class="
              win === w
                ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-900 dark:text-white'
                : 'text-gray-600 hover:text-gray-900 dark:text-dark-300 dark:hover:text-white'
            "
            :data-testid="`dispatch-window-${w}`"
            @click="setWindow(w)"
          >
            {{ windowLabel(w) }}
          </button>
        </div>

        <!-- 自动刷新控制 -->
        <div
          class="flex items-center gap-2 rounded-lg border border-gray-200 px-2.5 py-1 text-xs dark:border-dark-700"
          data-testid="dispatch-autorefresh"
        >
          <button
            type="button"
            class="font-medium"
            :class="autoRefresh.enabled.value ? 'text-primary-600 dark:text-primary-400' : 'text-gray-400'"
            data-testid="dispatch-autorefresh-toggle"
            @click="autoRefresh.setEnabled(!autoRefresh.enabled.value)"
          >
            {{ t('plus.dispatchDiag.autoRefresh.label') }}
          </button>
          <select
            :value="autoRefresh.intervalSeconds.value"
            class="bg-transparent text-xs text-gray-600 focus:outline-none dark:text-dark-200"
            data-testid="dispatch-autorefresh-interval"
            @change="onIntervalChange"
          >
            <option v-for="iv in autoRefresh.intervals" :key="iv" :value="iv">
              {{ t('plus.dispatchDiag.autoRefresh.intervalUnit', { sec: iv }) }}
            </option>
          </select>
          <span class="tabular-nums text-gray-400" data-testid="dispatch-autorefresh-countdown">
            {{
              autoRefresh.enabled.value
                ? t('plus.dispatchDiag.autoRefresh.countdown', { sec: autoRefresh.countdown.value })
                : t('plus.dispatchDiag.autoRefresh.paused')
            }}
          </span>
        </div>

        <button
          type="button"
          class="btn btn-secondary"
          :disabled="loading"
          :title="t('plus.dispatchDiag.common.refresh')"
          data-testid="dispatch-refresh"
          @click="load"
        >
          <Icon name="refresh" size="md" :class="loading ? 'animate-spin' : ''" />
        </button>
      </div>

      <div
        v-if="error"
        class="rounded-xl bg-red-50 px-4 py-3 text-sm text-red-700 dark:bg-red-900/20 dark:text-red-300"
        data-testid="dispatch-error"
      >
        {{ error }}
      </div>

      <div v-if="!data && !error" class="py-16 text-center text-sm text-gray-400">
        {{ t('plus.dispatchDiag.common.loading') }}
      </div>

      <template v-else-if="data">
        <!-- 头部结论与元信息 -->
        <div class="space-y-1.5">
          <div class="flex flex-wrap items-center gap-2.5">
            <h1 class="text-2xl font-bold text-gray-900 dark:text-white">{{ data.group.name }}</h1>
            <Tag
              v-if="data.group.verdict"
              :text="data.group.verdict"
              :tone="diagLevelTone(data.group.level)"
              data-testid="dispatch-group-verdict"
            />
            <span class="text-sm text-gray-500">
              {{ platformLabel(data.group.platform) }} ·
              {{ t('plus.dispatchDiag.group.servingSummary', { serving: data.group.serving, accounts: groupAccountsTotal }) }} ·
              {{
                t('plus.dispatchDiag.group.windowSummary', {
                  total: num(clientTotal),
                  fail: num(data.group.client_fail ?? data.group.fail)
                })
              }}
            </span>
            <span
              v-if="data.strategy"
              class="text-xs text-gray-500"
              :title="
                data.strategy_inherited
                  ? t('plus.dispatchDiag.group.strategyInheritedTip')
                  : t('plus.dispatchDiag.group.strategyCustomTip')
              "
              data-testid="dispatch-group-strategy"
            >
              {{ t('plus.dispatchDiag.group.strategyLabel', { strategy: strategyLabel }) }}
              <span v-if="data.strategy_inherited" class="text-gray-400">
                {{ t('plus.dispatchDiag.group.strategyInherited') }}
              </span>
            </span>
          </div>

          <div v-if="data.group.summary || dedupedReasons.length" class="flex flex-wrap items-center gap-2 text-xs text-gray-600 dark:text-dark-300">
            <span v-if="data.group.summary" data-testid="dispatch-group-summary">{{ data.group.summary }}</span>
            <span
              v-for="(r, idx) in dedupedReasons"
              :key="idx"
              class="rounded-full bg-gray-100 px-2 py-0.5 text-[11px] text-gray-600 dark:bg-dark-700 dark:text-dark-200"
            >
              {{ r }}
            </span>
          </div>
        </div>

        <ApplyOff v-if="!data.apply" :rules="0" @changed="load" />

        <!-- 跨分组共享坏账号预警横幅 -->
        <div
          v-if="data.shared_bad_accounts?.length"
          class="rounded-xl border border-amber-200 bg-amber-50 px-4 py-3 text-xs text-amber-900 dark:border-amber-800/60 dark:bg-amber-900/20 dark:text-amber-200"
          data-testid="dispatch-shared-bad-banner"
        >
          <div class="font-semibold">
            ⚑ {{ t('plus.dispatchDiag.group.sharedBadTitle') }}
          </div>
          <div class="mt-1 text-amber-800 dark:text-amber-300">
            {{ t('plus.dispatchDiag.group.sharedBadAdvice') }}
          </div>
          <ul class="mt-1.5 space-y-1">
            <li v-for="sa in data.shared_bad_accounts" :key="sa.account_id" class="flex flex-wrap items-center gap-1.5">
              <router-link :to="`${DISPATCH_BASE}/account/${sa.account_id}`" class="font-semibold underline">
                {{ sa.account_name || aname(sa.account_id) }}
              </router-link>
              <span class="text-amber-700 dark:text-amber-300">· {{ blockReasonLabel(sa.reason) }} ·</span>
              <span
                v-for="og in sa.other_groups"
                :key="og.id"
                class="rounded bg-amber-100/80 px-1.5 py-0.5 text-[11px] dark:bg-amber-800/40"
              >
                {{ t('plus.dispatchDiag.group.sharedBadOtherGroup', { name: og.name, rate: og.fail_rate.toFixed(1) }) }}
              </span>
            </li>
          </ul>
        </div>

        <!-- 6 张核心指标卡 -->
        <div class="grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-6" data-testid="dispatch-kpi-grid">
          <!-- 1. 请求量 -->
          <div class="card px-4 py-3" data-testid="dispatch-kpi-requests">
            <div class="text-xs text-gray-500">{{ t('plus.dispatchDiag.group.kpiRequests') }}</div>
            <div class="mt-1 text-xl font-bold tabular-nums text-gray-900 dark:text-white">
              {{ num(clientTotal) }}
            </div>
            <div class="mt-1 truncate text-[11px] text-gray-400 tabular-nums">
              <template v-if="(data.group.concurrency ?? 0) > 0 || (data.group.users ?? 0) > 0">
                {{
                  t('plus.dispatchDiag.overview.requestsActiveSub', {
                    concurrency: num(data.group.concurrency ?? 0),
                    users: num(data.group.users ?? 0)
                  })
                }}
              </template>
              <template v-else-if="clientTotal > 0">
                {{
                  t('plus.dispatchDiag.overview.requestsOkFailSub', {
                    ok: num(data.group.ok),
                    fail: num(data.group.client_fail ?? data.group.fail)
                  })
                }}
              </template>
              <template v-else>
                {{ t('plus.dispatchDiag.overview.requestsIdleSub') }}
              </template>
            </div>
          </div>

          <!-- 2. 请求失败率 -->
          <div class="card px-4 py-3" data-testid="dispatch-kpi-fail-rate">
            <div class="text-xs text-gray-500">{{ t('plus.dispatchDiag.group.kpiFailRate') }}</div>
            <div
              class="mt-1 text-xl font-bold tabular-nums"
              :class="clientTotal === 0 ? 'text-gray-400' : failRateTone(data.group.client_fail_rate)"
            >
              {{ clientTotal === 0 ? '—' : formatPct1(data.group.client_fail_rate) }}
            </div>
            <div class="mt-1 truncate text-[11px] text-gray-400 tabular-nums">
              {{
                t('plus.dispatchDiag.group.kpiFailSub', {
                  errors: num(data.group.errors ?? 0),
                  limited: num(data.group.limited ?? 0),
                  noAccount: num(data.group.no_account_503 ?? 0)
                })
              }}
            </div>
          </div>

          <!-- 3. 首字耗时 -->
          <div class="card px-4 py-3" data-testid="dispatch-kpi-ttft">
            <div class="text-xs text-gray-500">{{ t('plus.dispatchDiag.group.kpiTtft') }}</div>
            <div class="mt-1 text-xl font-bold tabular-nums" :class="ttftTone(data.group.ttft_ms, data.group.ttft_alert)">
              {{ formatTtftMs(data.group.ttft_ms) }}
            </div>
            <div
              v-if="data.group.ttft_alert && data.group.ttft_alert_text"
              class="mt-1 truncate text-[11px] text-amber-600 tabular-nums dark:text-amber-400"
            >
              {{ data.group.ttft_alert_text }}
            </div>
            <div v-else class="mt-1 truncate text-[11px] text-gray-400 tabular-nums">
              {{ t('plus.dispatchDiag.common.samples', { count: num(data.group.ttft_samples ?? 0) }) }}
            </div>
          </div>

          <!-- 4. 输出速度 -->
          <div class="card px-4 py-3" data-testid="dispatch-kpi-tps">
            <div class="text-xs text-gray-500">{{ t('plus.dispatchDiag.group.kpiTps') }}</div>
            <div class="mt-1 text-xl font-bold tabular-nums" :class="tpsTone(data.group.tps, data.group.tps_samples, data.group.tps_alert)">
              {{ formatTpsWithUnit(data.group.tps, data.group.tps_samples) }}
            </div>
            <div
              v-if="data.group.tps_alert && data.group.tps_alert_text"
              class="mt-1 truncate text-[11px] text-amber-600 tabular-nums dark:text-amber-400"
            >
              {{ data.group.tps_alert_text }}
            </div>
            <div v-else class="mt-1 truncate text-[11px] text-gray-400 tabular-nums">
              {{ t('plus.dispatchDiag.common.samples', { count: num(data.group.tps_samples ?? 0) }) }}
            </div>
          </div>

          <!-- 5. 缓存命中率 -->
          <div class="card px-4 py-3" data-testid="dispatch-kpi-cache">
            <div class="text-xs text-gray-500">{{ t('plus.dispatchDiag.group.kpiCache') }}</div>
            <div class="mt-1 text-xl font-bold tabular-nums" :class="data.group.cache_rate == null ? 'text-gray-400' : ''">
              {{ formatPct1(data.group.cache_rate) }}
            </div>
            <div
              v-if="data.group.cache_alert && data.group.cache_alert_text"
              class="mt-1 break-words line-clamp-2 text-[11px] text-amber-600 tabular-nums dark:text-amber-400"
              :title="data.group.cache_alert_text"
            >
              {{ data.group.cache_alert_text }}
            </div>
            <div
              v-else-if="data.group.cache_spread_text"
              class="mt-1 break-words line-clamp-2 text-[11px] text-gray-400 tabular-nums"
              :title="data.group.cache_spread_text"
            >
              {{ data.group.cache_spread_text }}
            </div>
            <div
              v-else-if="(data.group.cache_total ?? 0) > 0"
              class="mt-1 break-words line-clamp-2 text-[11px] text-gray-400 tabular-nums"
              :title="
                t('plus.dispatchDiag.group.kpiCacheSub', {
                  read: tok(data.group.cache_read ?? 0),
                  total: tok(data.group.cache_total ?? 0)
                })
              "
            >
              {{
                t('plus.dispatchDiag.group.kpiCacheSub', {
                  read: tok(data.group.cache_read ?? 0),
                  total: tok(data.group.cache_total ?? 0)
                })
              }}
            </div>
            <div v-else class="mt-1 text-[11px] text-gray-400 tabular-nums">—</div>
          </div>

          <!-- 6. 可用账号 -->
          <div class="card px-4 py-3" data-testid="dispatch-kpi-serving">
            <div class="text-xs text-gray-500">{{ t('plus.dispatchDiag.group.kpiServing') }}</div>
            <div
              class="mt-1 text-xl font-bold tabular-nums"
              :class="data.group.serving === 0 ? 'text-red-600 dark:text-red-400' : ''"
            >
              {{ data.group.serving }} / {{ groupAccountsTotal }}
            </div>
            <div class="mt-1 truncate text-[11px] text-gray-400 tabular-nums">
              {{
                t('plus.dispatchDiag.group.kpiServingSub', {
                  blocked: data.group.blocked_accounts ?? 0,
                  zero: data.group.zero_accounts
                })
              }}
            </div>
          </div>
        </div>

        <!-- 账号归因下钻表（置于趋势图上方） -->
        <div class="px-1 pt-1 text-sm text-gray-500">
          {{ t('plus.dispatchDiag.group.attrTitle') }} · {{ attributions.length }}
          <span class="ml-2 text-xs text-gray-400">{{ t('plus.dispatchDiag.group.attrHint') }}</span>
        </div>
        <div class="card overflow-x-auto p-0" data-testid="dispatch-account-attribution">
          <table v-if="attributions.length" class="table min-w-[980px]">
            <thead>
              <tr>
                <th>{{ t('plus.dispatchDiag.group.attrColAccount') }}</th>
                <th>{{ t('plus.dispatchDiag.group.attrColShare') }}</th>
                <th>{{ t('plus.dispatchDiag.group.attrColAttempts') }}</th>
                <th>{{ t('plus.dispatchDiag.group.attrColPerf') }}</th>
                <th>{{ t('plus.dispatchDiag.group.attrColModel') }}</th>
                <th>{{ t('plus.dispatchDiag.group.attrColReason') }}</th>
                <th>{{ t('plus.dispatchDiag.group.attrColConc') }}</th>
                <th class="text-right">{{ t('plus.dispatchDiag.group.attrColActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="a in attributions" :key="a.account_id" data-testid="dispatch-attr-row">
                <td class="whitespace-nowrap">
                  <router-link :to="`${DISPATCH_BASE}/account/${a.account_id}`" class="font-semibold hover:underline">
                    {{ a.name || aname(a.account_id) }}
                  </router-link>
                  <div class="text-[11px] text-gray-400">
                    {{ platformLabel(a.platform) }}
                  </div>
                </td>

                <td class="font-semibold tabular-nums">{{ formatPct1(a.share) }}</td>

                <td class="whitespace-nowrap tabular-nums">
                  <div>
                    {{ num(a.requests) }} <span class="text-gray-400">/</span>
                    <span :class="a.attempt_fails > 0 ? 'text-red-600 dark:text-red-400' : ''">{{ num(a.attempt_fails) }}</span>
                  </div>
                  <div class="text-xs" :class="failRateTone(a.attempt_fail_rate)">
                    {{ formatPct1(a.attempt_fail_rate) }}
                  </div>
                </td>

                <td class="whitespace-nowrap text-xs tabular-nums">
                  <div>{{ formatTtftMs(a.ttft_ms) }} · {{ formatTpsWithUnit(a.tps) }}</div>
                  <div class="text-gray-400">{{ formatPct1(a.cache_rate) }}</div>
                </td>

                <td class="max-w-[160px] truncate font-mono text-xs">{{ a.top_model || '—' }}</td>

                <td class="max-w-[240px] text-xs">
                  <div v-if="a.top_reason" class="font-medium text-gray-800 dark:text-gray-200">{{ a.top_reason }}</div>
                  <div v-if="a.block_reason" class="mt-0.5">
                    <Tag :text="blockReasonLabel(a.block_reason)" tone="amber" />
                  </div>
                  <div v-if="a.cross_group && a.cross_group.total_groups > 1" class="mt-0.5 text-[11px] text-gray-400">
                    <span :class="a.cross_group.failing_groups > 0 ? 'text-red-600 dark:text-red-400' : ''">
                      {{
                        a.cross_group.failing_groups > 0
                          ? t('plus.dispatchDiag.group.crossGroupStatus', {
                              total: a.cross_group.total_groups,
                              failing: a.cross_group.failing_groups
                            })
                          : t('plus.dispatchDiag.group.crossGroupOk', { total: a.cross_group.total_groups })
                      }}
                    </span>
                    <template v-if="a.cross_group.other_group_names?.length">
                      （{{ a.cross_group.other_group_names.join('、') }}）
                    </template>
                  </div>
                </td>

                <td class="whitespace-nowrap tabular-nums">
                  <div :class="concurrencyTone(a.concurrency, a.max_concurrency, a.waiting)">
                    {{ formatConcurrencyLimit(a.concurrency, a.max_concurrency, t('plus.dispatchDiag.group.concurrencyUnlimited')) }}
                  </div>
                  <div v-if="a.waiting > 0" class="text-xs text-amber-600">
                    {{ t('plus.dispatchDiag.overview.queueing', { count: a.waiting }) }}
                  </div>
                </td>

                <td class="whitespace-nowrap text-right">
                  <div class="inline-flex items-center gap-1.5">
                    <button
                      type="button"
                      class="btn btn-secondary btn-sm"
                      data-testid="dispatch-attr-weight"
                      @click="weight = { accountId: a.account_id, groupId: data.group.id }"
                    >
                      {{ t('plus.dispatchDiag.group.adjustWeight') }}
                    </button>
                    <button
                      type="button"
                      class="btn btn-secondary btn-sm"
                      :disabled="!(a.probe_item_id > 0)"
                      :title="a.probe_item_id > 0 ? '' : t('plus.dispatchDiag.group.probeDisabledTip')"
                      data-testid="dispatch-attr-probe"
                      @click="openProbe(a.account_id, a.probe_item_id)"
                    >
                      {{ t('plus.dispatchDiag.group.probeBtn') }}
                    </button>
                    <router-link
                      :to="{
                        path: '/admin/ops',
                        query: buildOpsLinkQuery({
                          platform: data.group.platform,
                          groupId: data.group.id,
                          accountId: a.account_id,
                          windowSec: win
                        })
                      }"
                      class="btn btn-secondary btn-sm"
                      data-testid="dispatch-attr-ops"
                    >
                      {{ t('plus.dispatchDiag.group.opsLogs') }}
                    </router-link>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
          <div v-else class="py-8 text-center text-sm text-gray-400">
            {{ t('plus.dispatchDiag.group.attrEmpty') }}
          </div>
        </div>

        <!-- 失败构成（置于趋势图上方） -->
        <div class="card flex flex-col p-5" data-testid="dispatch-failure-comp">
          <div class="flex items-baseline justify-between gap-2">
            <h2 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t('plus.dispatchDiag.group.failureCompTitle') }}
            </h2>
            <span class="text-xs text-gray-400">
              {{ t('plus.dispatchDiag.group.failureCompHint', { count: num(failureTotalCount) }) }}
            </span>
          </div>

          <template v-if="failures.length">
            <div class="mt-4 flex h-3 w-full overflow-hidden rounded-full bg-gray-100 dark:bg-dark-700" data-testid="dispatch-failure-bar">
              <div
                v-for="f in failures"
                :key="f.category"
                class="h-full transition-all"
                :style="{ width: `${Math.max(0, f.share)}%`, backgroundColor: failureCategoryColor(f.category) }"
                :title="`${f.label}: ${f.count} (${f.share.toFixed(1)}%)`"
              />
            </div>

            <div class="mt-4 grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
              <div
                v-for="f in failures"
                :key="f.category"
                class="flex items-center gap-2 text-xs"
                data-testid="dispatch-failure-slice"
              >
                <span
                  class="h-2.5 w-2.5 shrink-0 rounded-full"
                  :style="{ backgroundColor: failureCategoryColor(f.category) }"
                />
                <span class="min-w-0 flex-1 truncate text-gray-700 dark:text-gray-300">{{ f.label }}</span>
                <span class="font-semibold tabular-nums text-gray-900 dark:text-white">{{ num(f.count) }}</span>
                <span class="w-12 text-right tabular-nums text-gray-400">{{ f.share.toFixed(1) }}%</span>
              </div>
            </div>
          </template>

          <div v-else class="flex flex-1 items-center justify-center py-8 text-center text-xs text-gray-400">
            {{ t('plus.dispatchDiag.group.noFailures') }}
          </div>
        </div>

        <!-- 24h UTC 整点趋势面板 -->
        <div class="card space-y-4 p-5" data-testid="dispatch-trend-panel">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <h2 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t('plus.dispatchDiag.group.trendTitle') }}
            </h2>
            <span class="text-xs text-gray-400">{{ t('plus.dispatchDiag.group.trendHint') }}</span>
          </div>

          <TrendChart
            :points="trendPoints"
            metric="fail_rate"
            :title="t('plus.dispatchDiag.group.trendFailTitle')"
            :current-text="formatPct1(data.group.client_fail_rate)"
            :tone-class="failRateTone(data.group.client_fail_rate)"
          />

          <TrendChart
            :points="trendPoints"
            metric="ttft"
            :title="t('plus.dispatchDiag.group.trendTtftTitle')"
            :current-text="formatTtftMs(data.group.ttft_ms)"
            :tone-class="ttftTone(data.group.ttft_ms, data.group.ttft_alert)"
          />

          <TrendChart
            :points="trendPoints"
            metric="cache"
            :title="t('plus.dispatchDiag.group.trendCacheTitle')"
            :current-text="formatPct1(data.group.cache_rate)"
            :sub-text="trendCacheAvgLabel"
          />
          <div class="text-right text-[11px] text-gray-400 tabular-nums" data-testid="dispatch-trend-cache-avg">
            {{ trendCacheAvgLabel }}
          </div>
        </div>

        <!-- 线路明细（分组 × 模型） -->
        <div class="px-1 pt-1 text-sm text-gray-500">
          {{ t('plus.dispatchDiag.group.lanesTitle') }} · {{ data.lanes.length }}
          <span class="ml-2 text-xs text-gray-400">{{ t('plus.dispatchDiag.group.lanesHint') }}</span>
        </div>
        <div class="card divide-y divide-gray-100 p-0 dark:divide-dark-700">
          <div v-for="l in data.lanes" :key="l.model">
            <div
              class="flex cursor-pointer flex-wrap items-center gap-3 px-5 py-3 hover:bg-gray-50 dark:hover:bg-dark-800"
              data-testid="dispatch-lane-head"
              @click="toggle(l.model)"
            >
              <span class="inline-block w-3 text-gray-400 transition-transform" :class="open.has(l.model) ? 'rotate-90' : ''">›</span>
              <span class="font-mono text-sm font-semibold">{{ l.model }}</span>
              <span class="text-xs text-gray-500 tabular-nums">
                {{
                  t('plus.dispatchDiag.group.laneStats', {
                    total: num(l.ok + l.fail),
                    failRate: formatPct1(laneFailRate(l)),
                    ttft: formatTtftMs(l.ttft_ms),
                    tps: formatTpsWithUnit(l.tps),
                    cache: formatPct1(l.cache_rate)
                  })
                }}
              </span>
              <span class="flex-1" />
              <Tag v-for="c in chips(l)" :key="c.text" :text="c.text" :tone="c.tone" />
              <button
                type="button"
                class="text-xs text-primary-600 hover:underline"
                :data-testid="`dispatch-lane-why-${l.model}`"
                @click.stop="explain = { groupId: data.group.id, model: l.model }"
              >
                {{ t('plus.dispatchDiag.group.why') }}
              </button>
            </div>
            <div v-if="open.has(l.model)" class="border-t border-gray-100 px-5 py-3 dark:border-dark-700">
              <div class="mb-1 flex items-center gap-2 text-xs text-gray-500">
                {{ t('plus.dispatchDiag.group.allocHistoryTitle') }}
                <span class="text-gray-400">{{ t('plus.dispatchDiag.group.allocHistoryHint') }}</span>
                <span class="flex-1" />
                <button
                  type="button"
                  class="text-primary-600 hover:underline"
                  :disabled="histBusy === l.model"
                  :data-testid="`dispatch-lane-history-${l.model}`"
                  @click.stop="loadHist(l.model)"
                >
                  {{ histBusy === l.model ? t('plus.dispatchDiag.group.loadingHist') : t('plus.dispatchDiag.common.refresh') }}
                </button>
              </div>
              <div v-if="hist[l.model]" data-testid="dispatch-lane-history-chart">
                <LineChart :lines="chartOf(l.model).lines" :labels="chartOf(l.model).labels" :fmt="pctFmt" :height="160" />
              </div>
              <div v-else class="py-3 text-center text-xs text-gray-400">
                {{ histError || t('plus.dispatchDiag.group.allocHistoryPrompt') }}
              </div>
            </div>
            <LaneTable
              v-if="open.has(l.model)"
              :lane="l"
              :names="data.names"
              class="border-t border-gray-100 dark:border-dark-700"
              @adjust="weight = { accountId: $event, model: l.model, groupId: data.group.id }"
            />
          </div>
        </div>

        <!-- 双视图用户归因 -->
        <div class="flex flex-wrap items-center gap-3 px-1 pt-1 text-sm text-gray-500">
          <span>{{ t('plus.dispatchDiag.group.usersTitle') }}</span>
          <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-800">
            <button
              type="button"
              class="rounded-md px-2.5 py-1 text-xs font-medium"
              :class="
                userTab === 'realtime'
                  ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-900 dark:text-white'
                  : 'text-gray-600 dark:text-dark-300'
              "
              data-testid="dispatch-user-tab-realtime"
              @click="selectUserTab('realtime')"
            >
              {{ t('plus.dispatchDiag.group.usersTabRealtime') }}
            </button>
            <button
              type="button"
              class="rounded-md px-2.5 py-1 text-xs font-medium"
              :class="
                userTab === 'window'
                  ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-900 dark:text-white'
                  : 'text-gray-600 dark:text-dark-300'
              "
              data-testid="dispatch-user-tab-window"
              @click="selectUserTab('window')"
            >
              {{ t('plus.dispatchDiag.group.usersTabWindow') }}
            </button>
          </div>
          <div v-if="userTab === 'window'" class="ml-auto inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-800">
            <button
              type="button"
              class="rounded-md px-2 py-0.5 text-xs"
              :class="
                windowUserSort === 'cost'
                  ? 'bg-white font-medium text-gray-900 shadow-sm dark:bg-dark-900 dark:text-white'
                  : 'text-gray-500'
              "
              data-testid="dispatch-user-sort-cost"
              @click="windowUserSort = 'cost'"
            >
              {{ t('plus.dispatchDiag.group.usersSortCost') }}
            </button>
            <button
              type="button"
              class="rounded-md px-2 py-0.5 text-xs"
              :class="
                windowUserSort === 'errors'
                  ? 'bg-white font-medium text-gray-900 shadow-sm dark:bg-dark-900 dark:text-white'
                  : 'text-gray-500'
              "
              data-testid="dispatch-user-sort-errors"
              @click="windowUserSort = 'errors'"
            >
              {{ t('plus.dispatchDiag.group.usersSortErrors') }}
            </button>
          </div>
        </div>

        <div class="card overflow-x-auto p-0" data-testid="dispatch-user-attribution">
          <template v-if="userTab === 'realtime'">
            <table v-if="realtimeUsers.length" class="table">
              <thead>
                <tr>
                  <th>{{ t('plus.dispatchDiag.group.userColUser') }}</th>
                  <th>{{ t('plus.dispatchDiag.group.userColKeys') }}</th>
                  <th>{{ t('plus.dispatchDiag.group.userColConc') }}</th>
                  <th>{{ t('plus.dispatchDiag.group.userColLoad') }}</th>
                  <th>{{ t('plus.dispatchDiag.group.userColWait') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="u in realtimeUsers" :key="u.user_id" data-testid="dispatch-realtime-user-row">
                  <td>
                    <div class="font-semibold">{{ u.username || `#${u.user_id}` }}</div>
                    <div class="text-xs text-gray-400">{{ u.email }}</div>
                  </td>
                  <td class="tabular-nums">{{ u.keys }}</td>
                  <td class="font-semibold tabular-nums">{{ u.concurrency }} / {{ u.max }}</td>
                  <td class="w-40">
                    <div class="text-xs tabular-nums">{{ formatPct1(u.load_rate) }}</div>
                    <div class="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-gray-100 dark:bg-dark-700">
                      <div
                        class="h-full rounded-full"
                        :class="u.load_rate >= 90 ? 'bg-red-500' : u.load_rate >= 70 ? 'bg-amber-500' : 'bg-teal-500'"
                        :style="{ width: `${Math.min(100, Math.max(0, u.load_rate))}%` }"
                      />
                    </div>
                  </td>
                  <td class="tabular-nums" :class="u.waiting > 0 ? 'font-semibold text-amber-600' : 'text-gray-400'">
                    {{ u.waiting > 0 ? u.waiting : '—' }}
                  </td>
                </tr>
              </tbody>
            </table>
            <div v-else class="py-8 text-center text-sm text-gray-400">
              {{ t('plus.dispatchDiag.group.usersEmptyRealtime') }}
            </div>
          </template>

          <template v-else>
            <table v-if="sortedWindowUsers.length" class="table">
              <thead>
                <tr>
                  <th>{{ t('plus.dispatchDiag.group.userColUser') }}</th>
                  <th>{{ t('plus.dispatchDiag.group.userColReqs') }}</th>
                  <th>{{ t('plus.dispatchDiag.group.userColErrs') }}</th>
                  <th>{{ t('plus.dispatchDiag.group.userColTokens') }}</th>
                  <th>{{ t('plus.dispatchDiag.group.userColCost') }}</th>
                  <th class="text-right">{{ t('plus.dispatchDiag.group.attrColActions') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="u in sortedWindowUsers" :key="u.user_id" data-testid="dispatch-window-user-row">
                  <td>
                    <div class="font-semibold">{{ u.username || `#${u.user_id}` }}</div>
                    <div class="text-xs text-gray-400">{{ u.email }}</div>
                  </td>
                  <td class="tabular-nums">{{ num(u.requests) }}</td>
                  <td class="tabular-nums">
                    <span :class="u.errors > 0 ? 'font-semibold text-red-600 dark:text-red-400' : ''">
                      {{ num(u.errors) }}
                    </span>
                    <span class="ml-1 text-xs text-gray-400">({{ formatPct1(u.error_rate) }})</span>
                  </td>
                  <td class="tabular-nums">{{ tok(u.total_tokens) }}</td>
                  <td class="font-semibold tabular-nums">{{ formatUsd(u.cost_usd) }}</td>
                  <td class="whitespace-nowrap text-right">
                    <router-link
                      :to="{
                        path: '/admin/ops',
                        query: buildOpsLinkQuery({
                          platform: data.group.platform,
                          groupId: data.group.id,
                          userId: u.user_id,
                          windowSec: win,
                          errorType: 'request'
                        })
                      }"
                      class="btn btn-secondary btn-sm"
                      data-testid="dispatch-user-ops"
                    >
                      {{ t('plus.dispatchDiag.group.userOpsLogs') }}
                    </router-link>
                  </td>
                </tr>
              </tbody>
            </table>
            <div v-else class="py-8 text-center text-sm text-gray-400">
              {{ t('plus.dispatchDiag.group.usersEmptyWindow') }}
            </div>
          </template>
        </div>

        <!-- 人工设定（例外） -->
        <div class="px-1 pt-1 text-sm text-gray-500">
          {{ t('plus.dispatchDiag.group.manualTitle', { count: data.manual.length }) }}
          <span class="ml-2 text-xs text-gray-400">{{ t('plus.dispatchDiag.group.manualHint') }}</span>
        </div>
        <div class="card overflow-x-auto p-0" data-testid="dispatch-group-manual">
          <table v-if="data.manual.length" class="table">
            <thead>
              <tr>
                <th>{{ t('plus.dispatchDiag.group.manualColAccount') }}</th>
                <th>{{ t('plus.dispatchDiag.group.manualColModel') }}</th>
                <th>{{ t('plus.dispatchDiag.group.manualColSetting') }}</th>
                <th>{{ t('plus.dispatchDiag.group.manualColExpires') }}</th>
                <th>{{ t('plus.dispatchDiag.group.manualColWho') }}</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in data.manual" :key="`${r.account_id}-${r.model}`" data-testid="dispatch-group-rule">
                <td class="whitespace-nowrap font-semibold">
                  <router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="hover:underline">
                    {{ aname(r.account_id) }}
                  </router-link>
                </td>
                <td :class="r.model ? 'font-mono text-sm' : 'text-gray-500'">
                  {{ r.model || t('plus.dispatchDiag.group.allModels') }}
                </td>
                <td>
                  <FlowButton :rules="[r]" :groups="1" :model="r.model" @click="weight = { accountId: r.account_id, model: r.model }" />
                </td>
                <td
                  class="whitespace-nowrap text-xs"
                  :class="r.expires_at ? 'text-gray-600' : 'text-amber-600'"
                  data-testid="dispatch-group-rule-expires"
                >
                  {{ r.expires_at ? expiresText(r.expires_at) : t('plus.dispatchDiag.group.neverExpires') }}
                </td>
                <td class="max-w-[360px] truncate text-xs text-gray-500">
                  {{ [r.operator?.split('@')[0], dt(r.created_at), r.note].filter(Boolean).join(' · ') }}
                </td>
                <td class="text-right">
                  <button type="button" class="btn btn-secondary btn-sm" @click="restore(r)">
                    {{ t('plus.dispatchDiag.group.restoreBtn') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
          <div v-else class="py-6 text-center text-sm text-gray-400">
            {{ t('plus.dispatchDiag.group.manualEmpty') }}
          </div>
        </div>
      </template>
    </div>

    <WeightDialog :target="weight" @close="weight = null" @saved="load" />
    <ExplainDialog :target="explain" @close="explain = null" />
    <ProbeDialog :target="probe" @close="probe = null" @changed="load" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAutoRefresh } from '@/composables/useAutoRefresh'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type AllocHistory, type GroupDetail, type GroupLane, type Rule, type WindowSec } from '../api'
import { DISPATCH_BASE } from '../routes'
import ApplyOff from '../shared/ApplyOff.vue'
import ExplainDialog, { type ExplainTarget } from '../shared/ExplainDialog.vue'
import FlowButton from '../shared/FlowButton.vue'
import LaneTable from '../shared/LaneTable.vue'
import LineChart, { type ChartLine } from '../shared/LineChart.vue'
import ProbeDialog from '../shared/ProbeDialog.vue'
import Tag from '../shared/Tag.vue'
import TrendChart from '../shared/TrendChart.vue'
import WeightDialog, { type WeightTarget } from '../shared/WeightDialog.vue'
import {
  DIAG_WINDOWS,
  blockReasonI18nKey,
  buildOpsLinkQuery,
  calcTokenWeightedCacheRate,
  concurrencyTone,
  diagLevelTone,
  failRateTone,
  failureCategoryColor,
  formatConcurrencyLimit,
  formatPct1,
  formatTpsWithUnit,
  formatTtftMs,
  formatUsd,
  normalizeWindowSec,
  tpsTone,
  ttftTone
} from '../shared/diagText'
import { dt, num, platformName, tok } from '../shared/format'
import { STRATEGY_TEXT, expiresText } from '../shared/laneText'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const appStore = useAppStore()

const data = ref<GroupDetail | null>(null)
const error = ref('')
const loading = ref(false)
const win = ref<WindowSec>(normalizeWindowSec(route.query.window))
const open = ref<Set<string>>(new Set())
const weight = ref<WeightTarget | null>(null)
const explain = ref<ExplainTarget | null>(null)
const probe = ref<{ accountId: number; itemId: number; model?: string } | null>(null)
const hist = ref<Record<string, AllocHistory>>({})
const histBusy = ref('')
const histError = ref('')
const userTab = ref<'realtime' | 'window'>('window')
const userTabTouched = ref(false)
const windowUserSort = ref<'cost' | 'errors'>('cost')
let loadedId = 0

const groupId = computed(() => Number(route.params.id))
const aname = (id: number) => data.value?.names.accounts[String(id)] ?? `#${id}`
const strategyLabel = computed(() => (data.value?.strategy ? STRATEGY_TEXT[data.value.strategy] : ''))

const dedupedReasons = computed(() => {
  const summary = (data.value?.group.summary ?? '').trim()
  return (data.value?.group.reasons ?? []).filter((r) => {
    const item = r.trim()
    if (!item) return false
    if (summary && (item === summary || summary.includes(item))) return false
    return true
  })
})

function selectUserTab(tab: 'realtime' | 'window') {
  userTabTouched.value = true
  userTab.value = tab
}

function windowLabel(w: WindowSec): string {
  if (w === 86400) return t('plus.dispatchDiag.windows.w86400')
  if (w === 3600) return t('plus.dispatchDiag.windows.w3600')
  return t('plus.dispatchDiag.windows.w900')
}

function platformLabel(p: string): string {
  if (p === 'composite') return t('plus.dispatchDiag.compositePlatform')
  return platformName(p)
}

const groupAccountsTotal = computed(() => {
  const g = data.value?.group
  if (!g) return 0
  return g.accounts != null ? g.accounts : g.serving
})

const clientTotal = computed(() => {
  const g = data.value?.group
  if (!g) return 0
  return g.client_total != null ? g.client_total : g.ok + g.fail
})

const trendPoints = computed(() => data.value?.trend?.points ?? [])
const trendCacheAvg = computed(() => calcTokenWeightedCacheRate(trendPoints.value))
const trendCacheAvgLabel = computed(() =>
  t('plus.dispatchDiag.group.trendCacheAvg', { rate: formatPct1(trendCacheAvg.value) })
)

const failures = computed(() => data.value?.failures ?? [])
const failureTotalCount = computed(() => failures.value.reduce((acc, s) => acc + s.count, 0))
const attributions = computed(() => data.value?.account_attributions ?? [])
const realtimeUsers = computed(() => data.value?.realtime_users ?? [])
const sortedWindowUsers = computed(() => {
  const list = [...(data.value?.window_users ?? [])]
  if (windowUserSort.value === 'errors') {
    return list.sort((a, b) => b.errors - a.errors || b.cost_usd - a.cost_usd || a.user_id - b.user_id).slice(0, 20)
  }
  return list.sort((a, b) => b.cost_usd - a.cost_usd || b.errors - a.errors || a.user_id - b.user_id).slice(0, 20)
})

function blockReasonLabel(reason: string): string {
  const k = blockReasonI18nKey(reason)
  return k ? t(k) : reason
}

function laneFailRate(l: GroupLane): number | null {
  const total = l.ok + l.fail
  if (total === 0) return null
  if (l.client_fail_rate != null) return l.client_fail_rate
  return Math.round((l.fail * 1000) / total) / 10
}

function openProbe(accountId: number, itemId: number) {
  if (itemId <= 0) return
  probe.value = { accountId, itemId }
}

async function load() {
  const id = groupId.value
  const reqWin = win.value
  if (!id || !Number.isFinite(id)) return
  loading.value = true
  try {
    const v = await dispatchApi.overviewGroup(id, reqWin)
    if (id !== groupId.value || reqWin !== win.value) return
    data.value = v
    // 第一次进这个分组：最需要看的那条线路默认展开；刷新时不改变已经展开的
    if (loadedId !== id) {
      loadedId = id
      const first = v.lanes[0]
      open.value = new Set(first?.bad ? [first.model] : [])
      if (!userTabTouched.value) {
        userTab.value = (v.realtime_users ?? []).some((u) => u.waiting > 0) ? 'realtime' : 'window'
      }
    }
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  } finally {
    loading.value = false
    autoRefresh.resetCountdown()
  }
}

const autoRefresh = useAutoRefresh({
  storageKey: 'plus-dispatch-group-autorefresh',
  intervals: [10, 15, 30, 60],
  defaultInterval: 30,
  defaultEnabled: true,
  onRefresh: load,
  shouldPause: () =>
    (typeof document !== 'undefined' && document.hidden) || !!weight.value || !!explain.value || !!probe.value
})

onMounted(() => {
  autoRefresh.setEnabled(autoRefresh.enabled.value)
})

watch(
  [groupId, win],
  ([newId], [oldId]) => {
    if (newId !== oldId) {
      data.value = null
      userTabTouched.value = false
    }
    void load()
  },
  { immediate: true }
)

watch(
  () => route.query.window,
  (q) => {
    const next = normalizeWindowSec(q)
    if (next !== win.value) {
      win.value = next
    }
  }
)

function setWindow(w: WindowSec) {
  if (win.value === w) return
  win.value = w
  void router.replace({ query: { ...route.query, window: String(w) } })
}

function onIntervalChange(ev: Event) {
  const n = Number((ev.target as HTMLSelectElement).value)
  if (Number.isFinite(n) && n > 0) {
    autoRefresh.setInterval(n)
  }
}

function toggle(model: string) {
  const s = new Set(open.value)
  if (s.has(model)) s.delete(model)
  else {
    s.add(model)
    if (!hist.value[model]) void loadHist(model)
  }
  open.value = s
}

async function loadHist(model: string) {
  const gid = data.value?.group.id
  if (!gid) return
  histBusy.value = model
  try {
    const v = await dispatchApi.allocHistory(gid, model, 24)
    hist.value = { ...hist.value, [model]: v }
    histError.value = ''
  } catch (e) {
    delete hist.value[model]
    histError.value = extractApiErrorMessage(e)
  } finally {
    histBusy.value = ''
  }
}

const pctFmt = (v: number) => `${Math.round(v)}%`
const CHART_COLORS = ['#6366f1', '#22c55e', '#f59e0b', '#ef4444', '#06b6d4', '#a855f7', '#84cc16', '#f97316']

function chartOf(model: string): { labels: string[]; lines: ChartLine[] } {
  const h = hist.value[model]
  if (!h || !h.points.length) return { labels: [], lines: [] }
  const times = [...new Set(h.points.map((p) => p.at))].sort()
  const per = new Map<number, Map<string, number>>()
  for (const p of h.points) {
    if (!per.has(p.account_id)) per.set(p.account_id, new Map())
    per.get(p.account_id)!.set(p.at, Math.round(p.share * 1000) / 10)
  }
  const lines: ChartLine[] = [...per.entries()].map(([id, vals], i) => ({
    id,
    name: h.names.accounts[String(id)] ?? `#${id}`,
    color: CHART_COLORS[i % CHART_COLORS.length],
    values: times.map((tm) => vals.get(tm) ?? null)
  }))
  return {
    labels: times.map((tm) => new Date(tm).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })),
    lines
  }
}

async function restore(r: Rule) {
  try {
    await dispatchApi.restore(r.account_id, r.group_id, r.model)
    appStore.showSuccess(t('plus.dispatchDiag.group.restoreSuccess'))
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}

function chips(l: GroupLane): { text: string; tone: 'red' | 'amber' | 'gray' }[] {
  const out: { text: string; tone: 'red' | 'amber' | 'gray' }[] = []
  if (l.dead) out.push({ text: '整条线路没有成功请求', tone: 'red' })
  else if (l.failing) out.push({ text: `${l.failing} 个账号调用失败多`, tone: 'red' })
  if (l.guarded) out.push({ text: `${l.guarded} 个账号故障保护中`, tone: 'amber' })
  if (l.only_zero) out.push({ text: '只有零权重账号兜底', tone: 'amber' })
  if (l.rows.some((r) => r.recent)) out.push({ text: '权重刚调整，份额偏差待观察', tone: 'gray' })
  if (l.max_dev >= 10) out.push({ text: `份额偏差最大 ${Math.round(l.max_dev)} 个百分点`, tone: 'gray' })
  return out
}
</script>
