<!-- [plus] 上游调度台 · 调度总览：窗口切换（15m / 1h / 24h）+ 平台健康卡片 + 8 列分组诊断矩阵 + 待处理事项与故障保护 -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-overview">
      <!-- 顶部工具栏：时间窗口、自动刷新、总开关、手动刷新 -->
      <div class="flex flex-wrap items-center gap-3 text-sm text-gray-500">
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

        <span v-if="data" class="text-xs text-gray-400">
          {{ t('plus.dispatchDiag.common.asOf', { time: dt(data.as_of) }) }}
        </span>

        <span class="flex-1" />

        <!-- 自动刷新控制 -->
        <div class="flex items-center gap-2 rounded-lg border border-gray-200 px-2.5 py-1 text-xs dark:border-dark-700" data-testid="dispatch-autorefresh">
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

        <MasterSwitch @changed="load" />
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

      <ApplyOff v-if="data && !data.apply" :rules="0" @changed="load" />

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
        <!-- 平台卡片（含 composite 混合路由） -->
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <button
            v-for="p in data.platforms ?? []"
            :key="p.platform"
            type="button"
            class="card px-5 py-4 text-left transition-shadow hover:shadow-sm"
            :class="p.platform === platform ? 'ring-2 ring-gray-900 dark:ring-white' : ''"
            :data-testid="`dispatch-platform-${p.platform}`"
            data-platform-card
            @click="pick(p.platform)"
          >
            <div class="flex flex-wrap items-center gap-2 text-sm text-gray-500">
              <i class="h-2 w-2 rounded-full" :class="STATUS_META[rateStatus(rateOf(p))].dot" />
              <span class="font-medium text-gray-800 dark:text-gray-200">{{ platformLabel(p.platform) }}</span>
              <span class="text-xs text-gray-400">
                · {{ t('plus.dispatchDiag.overview.accountsCount', { count: p.accounts }) }}
                <template v-if="p.groups_count != null">
                  · {{ t('plus.dispatchDiag.overview.groupsCount', { count: p.groups_count }) }}
                </template>
              </span>
            </div>

            <!-- 需处理 / 关注角标 -->
            <div v-if="(p.bad_groups ?? 0) > 0 || (p.warn_groups ?? 0) > 0" class="mt-2 flex flex-wrap gap-1.5">
              <span
                v-if="(p.bad_groups ?? 0) > 0"
                class="inline-flex items-center rounded-full bg-red-100 px-2 py-0.5 text-xs font-semibold text-red-700 dark:bg-red-900/40 dark:text-red-300"
                data-testid="dispatch-platform-bad"
              >
                {{ t('plus.dispatchDiag.overview.badGroupsBadge', { count: p.bad_groups }) }}
              </span>
              <span
                v-if="(p.warn_groups ?? 0) > 0"
                class="inline-flex items-center rounded-full bg-amber-100 px-2 py-0.5 text-xs font-semibold text-amber-700 dark:bg-amber-900/40 dark:text-amber-300"
                data-testid="dispatch-platform-warn"
              >
                {{ t('plus.dispatchDiag.overview.warnGroupsBadge', { count: p.warn_groups }) }}
              </span>
            </div>

            <div class="mt-2 text-3xl font-semibold tabular-nums" :class="rateTone(rateOf(p))">
              {{ rateText(rateOf(p)) }}
            </div>
            <div class="text-xs text-gray-500">
              {{ t('plus.dispatchDiag.overview.successRate') }} · {{ num(p.ok + p.fail) }} {{ t('plus.dispatchDiag.common.requests') }}
            </div>

            <div v-if="statesOf(p).length" class="mt-3 flex flex-wrap gap-1.5">
              <Tag
                v-for="k in statesOf(p)"
                :key="k"
                :text="`${STATE_META[k].label} ${p.states?.[k] ?? 0}`"
                :tone="STATE_META[k].tone"
                :tip="STATE_META[k].tip"
              />
            </div>
          </button>
        </div>

        <!-- 待处理事项（位于平台卡片下方、分组表上方；无待办时完全隐藏不占空间） -->
        <template v-if="todo.length">
          <div class="flex items-center gap-2 px-1 pt-1 text-sm text-gray-500">
            {{ t('plus.dispatchDiag.overview.todoTitle') }} · {{ platformLabel(platform) }}
            <span class="badge badge-danger">{{ todo.length }}</span>
            <span v-if="data.snoozed" class="text-xs text-gray-400">
              {{ t('plus.dispatchDiag.overview.snoozedTip', { count: data.snoozed }) }}
            </span>
            <span class="flex-1" />
            <router-link
              :to="`${DISPATCH_BASE}/board`"
              class="text-xs font-medium text-primary-600 hover:underline dark:text-primary-400"
              data-testid="dispatch-todo-board-link"
            >
              {{ t('plus.dispatchDiag.overview.viewAccounts') }}
            </router-link>
          </div>
          <div class="card divide-y divide-gray-100 p-0 dark:divide-dark-700" data-testid="dispatch-todo-card">
            <div
              v-for="item in visibleTodos"
              :key="`${item.account_id}-${item.group_id ?? 0}-${item.kind}-${item.model ?? ''}`"
              class="flex items-center gap-3 px-4 py-2"
              data-testid="dispatch-todo"
            >
              <div class="w-36 shrink-0">
                <Tag :text="item.kind" :tone="item.level === 'bad' ? 'red' : 'amber'" />
              </div>
              <div class="min-w-0 flex-1">
                <div class="truncate text-sm font-semibold">
                  {{ item.name }}
                  <span class="ml-2 text-xs font-normal text-gray-500">{{ groupsText(item.groups) }}</span>
                </div>
                <div class="truncate text-xs text-gray-500">{{ item.detail }}</div>
              </div>
              <div class="flex shrink-0 items-center gap-2">
                <button
                  v-if="item.account_id > 0"
                  type="button"
                  class="btn btn-secondary btn-sm"
                  :disabled="snoozingId === item.account_id"
                  data-testid="dispatch-todo-snooze"
                  @click="snoozeTodo(item.account_id)"
                >
                  {{ t('plus.dispatchDiag.overview.snoozeTodo') }}
                </button>
                <router-link
                  :to="
                    item.group_id && !item.account_id
                      ? { path: `${DISPATCH_BASE}/group/${item.group_id}`, query: { window: String(win) } }
                      : `${DISPATCH_BASE}/account/${item.account_id}`
                  "
                  class="btn btn-secondary btn-sm"
                >
                  {{ item.group_id && !item.account_id ? t('plus.dispatchDiag.overview.viewLane') : t('plus.dispatchDiag.overview.handleNow') }}
                </router-link>
              </div>
            </div>
            <div v-if="todo.length > 5" class="px-4 py-2 text-center">
              <button
                type="button"
                class="text-xs font-medium text-primary-600 hover:underline dark:text-primary-400"
                data-testid="dispatch-todo-expand"
                @click="todoExpanded = !todoExpanded"
              >
                {{
                  todoExpanded
                    ? t('plus.dispatchDiag.overview.collapseTodo')
                    : t('plus.dispatchDiag.overview.expandAllTodo', { count: todo.length })
                }}
              </button>
            </div>
          </div>
        </template>

        <!-- 8 列分组诊断矩阵 -->
        <div class="flex flex-wrap items-center justify-between gap-2 px-1 pt-2 text-sm text-gray-500">
          <div>{{ t('plus.dispatchDiag.overview.groupsTitle') }} · {{ platformLabel(platform) }}</div>
          <button
            type="button"
            role="switch"
            :aria-checked="hideIdleGroups"
            class="inline-flex items-center gap-2 rounded-lg border border-gray-200 px-2.5 py-1 text-xs font-medium transition-colors hover:bg-gray-50 dark:border-dark-700 dark:hover:bg-dark-800"
            :class="hideIdleGroups ? 'text-primary-600 dark:text-primary-400' : 'text-gray-500 dark:text-dark-300'"
            data-testid="dispatch-toggle-hide-idle"
            @click="hideIdleGroups = !hideIdleGroups"
          >
            <span
              class="inline-block h-2 w-2 rounded-full"
              :class="hideIdleGroups ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-500'"
            />
            {{ t('plus.dispatchDiag.overview.hideIdleToggle', { count: hiddenIdleCount }) }}
          </button>
        </div>

        <div class="card overflow-x-auto p-0">
          <table class="table min-w-[960px]" data-testid="dispatch-diag-matrix">
            <thead>
              <tr>
                <th class="whitespace-nowrap">{{ t('plus.dispatchDiag.overview.colGroup') }}</th>
                <th class="whitespace-nowrap">{{ t('plus.dispatchDiag.overview.colRequests') }}</th>
                <th class="whitespace-nowrap">{{ t('plus.dispatchDiag.overview.colFailRate') }}</th>
                <th class="whitespace-nowrap">{{ t('plus.dispatchDiag.overview.colTtft') }}</th>
                <th class="whitespace-nowrap">{{ t('plus.dispatchDiag.overview.colTps') }}</th>
                <th class="whitespace-nowrap">{{ t('plus.dispatchDiag.overview.colCache') }}</th>
                <th class="whitespace-nowrap">{{ t('plus.dispatchDiag.overview.colServing') }}</th>
                <th class="whitespace-nowrap">{{ t('plus.dispatchDiag.overview.colVerdict') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="g in visibleGroups"
                :key="g.id"
                class="cursor-pointer transition-colors hover:bg-gray-50 dark:hover:bg-dark-800/70"
                data-testid="dispatch-group-row"
                @click="openGroup(g.id)"
              >
                <!-- 1. 分组名 + 策略标签 + 可用账号概况 -->
                <td class="relative pl-4">
                  <span
                    class="absolute bottom-2 left-1.5 top-2 w-1 rounded-full"
                    :class="diagStripeClass(g.level)"
                  />
                  <div class="font-semibold text-gray-900 dark:text-white">{{ g.name }}</div>
                  <div class="text-xs text-gray-400">
                    <template v-if="strategyLabel(g.strategy)">
                      {{ strategyLabel(g.strategy) }} ·
                    </template>
                    {{ t('plus.dispatchDiag.overview.servingBrief', { accounts: groupAccountsTotal(g), serving: g.serving }) }}
                    <template v-if="g.zero_accounts > 0">
                      · {{ t('plus.dispatchDiag.overview.zeroBrief', { count: g.zero_accounts }) }}
                    </template>
                  </div>
                </td>

                <!-- 2. 请求量 -->
                <td class="tabular-nums">
                  <div class="font-semibold">{{ num(groupClientTotal(g)) }}</div>
                  <div class="text-xs text-gray-400">
                    <template v-if="(g.concurrency ?? 0) > 0 || (g.users ?? 0) > 0">
                      {{
                        t('plus.dispatchDiag.overview.requestsActiveSub', {
                          concurrency: num(g.concurrency ?? 0),
                          users: num(g.users ?? 0)
                        })
                      }}
                    </template>
                    <template v-else-if="groupClientTotal(g) > 0">
                      {{
                        t('plus.dispatchDiag.overview.requestsOkFailSub', {
                          ok: num(g.ok),
                          fail: num(g.fail)
                        })
                      }}
                    </template>
                    <template v-else>
                      {{ t('plus.dispatchDiag.overview.requestsIdleSub') }}
                    </template>
                  </div>
                </td>

                <!-- 3. 客户失败率 -->
                <td class="tabular-nums">
                  <div
                    class="font-semibold"
                    :class="groupClientTotal(g) === 0 ? 'text-gray-400' : failRateTone(g.client_fail_rate)"
                  >
                    {{ groupClientTotal(g) === 0 ? '—' : formatPct1(g.client_fail_rate) }}
                  </div>
                  <div class="text-xs text-gray-400">
                    {{
                      t('plus.dispatchDiag.overview.failBreakdown', {
                        errors: num(g.errors ?? 0),
                        limited: num(g.limited ?? 0),
                        noAccount: num(g.no_account_503 ?? 0)
                      })
                    }}
                  </div>
                </td>

                <!-- 4. 首字耗时 -->
                <td class="tabular-nums" :title="formatModelTooltip(g.top_models)">
                  <div class="font-semibold" :class="ttftTone(g.ttft_ms, g.ttft_alert)">
                    {{ formatTtftMs(g.ttft_ms) }}
                  </div>
                  <div
                    v-if="g.ttft_alert && g.ttft_alert_text"
                    class="text-xs text-amber-600 dark:text-amber-400"
                  >
                    {{ g.ttft_alert_text }}
                  </div>
                  <div v-else class="text-xs text-gray-400">
                    {{ t('plus.dispatchDiag.common.samples', { count: num(g.ttft_samples ?? 0) }) }}
                  </div>
                </td>

                <!-- 5. 输出速度 -->
                <td class="tabular-nums" :title="formatModelTooltip(g.top_models)">
                  <div class="font-semibold" :class="tpsTone(g.tps, g.tps_samples, g.tps_alert)">
                    {{ formatTpsWithUnit(g.tps, g.tps_samples) }}
                  </div>
                  <div
                    v-if="g.tps_alert && g.tps_alert_text"
                    class="text-xs text-amber-600 dark:text-amber-400"
                  >
                    {{ g.tps_alert_text }}
                  </div>
                  <div v-else class="text-xs text-gray-400">
                    {{ t('plus.dispatchDiag.common.samples', { count: num(g.tps_samples ?? 0) }) }}
                  </div>
                </td>

                <!-- 6. 缓存命中率 -->
                <td class="tabular-nums" :title="formatModelTooltip(g.top_models)">
                  <div class="font-semibold" :class="g.cache_rate == null ? 'text-gray-400' : ''">
                    {{ formatPct1(g.cache_rate) }}
                  </div>
                  <div
                    v-if="g.cache_alert && g.cache_alert_text"
                    class="text-xs text-amber-600 dark:text-amber-400"
                  >
                    {{ g.cache_alert_text }}
                  </div>
                  <div v-else-if="g.cache_spread_text" class="text-xs text-gray-400">
                    {{ g.cache_spread_text }}
                  </div>
                  <div v-else-if="(g.cache_read ?? 0) > 0" class="text-xs text-gray-400">
                    {{ t('plus.dispatchDiag.overview.cacheReadSub', { read: tok(g.cache_read ?? 0) }) }}
                  </div>
                  <div v-else class="text-xs text-gray-400">—</div>
                </td>

                <!-- 7. 可用账号 -->
                <td class="tabular-nums">
                  <div
                    class="font-semibold"
                    :class="g.serving === 0 ? 'text-red-600 dark:text-red-400' : ''"
                  >
                    {{ g.serving }} / {{ groupAccountsTotal(g) }}
                  </div>
                  <div class="text-xs text-gray-400">
                    {{ servingSubtitle(g) }}
                  </div>
                </td>

                <!-- 8. 状态结论 -->
                <td class="max-w-[240px]">
                  <div class="flex items-center gap-1.5">
                    <Tag :text="g.verdict || t('plus.dispatchDiag.common.noData')" :tone="diagLevelTone(g.level)" />
                  </div>
                  <div v-if="g.summary" class="mt-1 truncate text-xs text-gray-500" :title="g.summary">
                    {{ g.summary }}
                  </div>
                  <div
                    v-if="(g.guarded_accounts ?? []).length"
                    class="mt-0.5 truncate text-[11px] text-amber-700 dark:text-amber-400"
                    :title="guardedTip(g.guarded_accounts)"
                    data-testid="dispatch-group-guarded"
                  >
                    {{ guardedNames(g.guarded_accounts) }}
                  </div>
                </td>
              </tr>

              <tr v-if="!groups.length">
                <td colspan="8" class="py-10 text-center text-sm text-gray-400">
                  {{ t('plus.dispatchDiag.overview.emptyGroups') }}
                </td>
              </tr>
              <tr v-else-if="!visibleGroups.length" data-testid="dispatch-hidden-idle-empty">
                <td colspan="8" class="py-10 text-center text-sm text-gray-400">
                  <span>{{ t('plus.dispatchDiag.overview.hiddenIdleNotice', { count: hiddenIdleCount }) }}</span>
                  <button
                    type="button"
                    class="ml-2 font-medium text-primary-600 hover:underline dark:text-primary-400"
                    data-testid="dispatch-show-all-groups"
                    @click="hideIdleGroups = false"
                  >
                    {{ t('plus.dispatchDiag.overview.showAllGroups') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <!-- 故障保护中的账号（默认折叠） -->
        <template v-if="guardedHere.length">
          <div class="flex items-center justify-between px-1 pt-2 text-sm text-gray-500">
            <div>
              {{ t('plus.dispatchDiag.overview.guardedTitle', { count: guardedHere.length }) }}
              <span class="ml-2 text-xs text-gray-400">{{ t('plus.dispatchDiag.overview.guardedSubtitle') }}</span>
            </div>
            <button
              type="button"
              class="text-xs font-medium text-primary-600 hover:underline dark:text-primary-400"
              data-testid="dispatch-guarded-toggle"
              @click="guardedExpanded = !guardedExpanded"
            >
              {{ guardedExpanded ? t('plus.dispatchDiag.overview.collapseGuarded') : t('plus.dispatchDiag.overview.expandGuarded') }}
            </button>
          </div>
          <div v-if="guardedExpanded" class="card px-5 py-3 text-sm" data-testid="dispatch-guarded">
            <div
              v-for="g in guardedHere"
              :key="g.account_id"
              class="flex flex-wrap items-center gap-x-2 gap-y-1 py-0.5"
              data-testid="dispatch-guarded-row"
            >
              <router-link :to="`${DISPATCH_BASE}/account/${g.account_id}`" class="font-semibold hover:underline">
                {{ aname(g.account_id) }}
              </router-link>
              <Tag
                :text="g.paused ? STATE_META.paused.label : STATE_META.reduced.label"
                :tone="g.paused ? STATE_META.paused.tone : STATE_META.reduced.tone"
                :tip="g.paused ? STATE_META.paused.tip : STATE_META.reduced.tip"
              />
              <span class="font-mono text-xs text-gray-600 dark:text-dark-300">{{ (g.models ?? []).join('、') }}</span>
              <span class="text-xs text-gray-400">· {{ t('plus.dispatchDiag.overview.involvingGroups', { count: g.groups ?? 0 }) }}</span>
            </div>
          </div>
        </template>

        <DetectHealthCard v-if="health" :health="health" />
      </template>
    </div>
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
import {
  dispatchApi,
  type AutoStrategy,
  type DetectHealth,
  type GuardedAcc,
  type Overview,
  type OverviewGroup,
  type OverviewPlatform,
  type WindowSec
} from '../api'
import { DISPATCH_BASE } from '../routes'
import ApplyOff from '../shared/ApplyOff.vue'
import DetectHealthCard from '../shared/DetectHealthCard.vue'
import MasterSwitch from '../shared/MasterSwitch.vue'
import Tag from '../shared/Tag.vue'
import {
  DIAG_WINDOWS,
  diagLevelTone,
  diagStripeClass,
  failRateTone,
  formatModelTooltip,
  formatPct1,
  formatTpsWithUnit,
  formatTtftMs,
  isHideableIdleGroup,
  normalizeWindowSec,
  tpsTone,
  ttftTone
} from '../shared/diagText'
import { STATUS_META, dt, num, platformName, tok } from '../shared/format'
import { STRATEGY_TEXT } from '../shared/laneText'
import { okRate, rateStatus, rateText, rateTone } from '../shared/rate'
import { STATE_META, STATE_ORDER } from '../shared/stateMeta'

const PLATFORM_KEY = 'plus-dispatch-overview-platform'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const appStore = useAppStore()

const data = ref<Overview | null>(null)
const health = ref<DetectHealth | null>(null)
const error = ref('')
const loading = ref(false)
const snoozingId = ref<number | null>(null)
const hideIdleGroups = ref(true)
const todoExpanded = ref(false)
const guardedExpanded = ref(false)
const win = ref<WindowSec>(normalizeWindowSec(route.query.window))
const platform = ref(typeof route.query.platform === 'string' ? route.query.platform : (readPlatform() ?? ''))

function readPlatform(): string | null {
  try {
    return localStorage.getItem(PLATFORM_KEY)
  } catch {
    return null
  }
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

function strategyLabel(strategy?: string): string {
  if (!strategy) return ''
  return STRATEGY_TEXT[strategy as AutoStrategy] ?? strategy
}

function groupAccountsTotal(g: OverviewGroup): number {
  return g.accounts != null ? g.accounts : g.serving
}

function groupClientTotal(g: OverviewGroup): number {
  return g.client_total ?? g.ok + g.fail
}

function servingSubtitle(g: OverviewGroup): string {
  const parts: string[] = []
  const blocked = g.blocked_accounts ?? 0
  const zero = g.zero_accounts ?? 0
  const dead = g.dead_lanes ?? 0
  if (blocked > 0) parts.push(t('plus.dispatchDiag.overview.blockedAccountsCount', { count: blocked }))
  if (zero > 0) parts.push(t('plus.dispatchDiag.overview.zeroAccountsCount', { count: zero }))
  if (dead > 0) parts.push(t('plus.dispatchDiag.overview.deadLanesCount', { count: dead }))
  if (parts.length > 0) return parts.join(' · ')
  const total = groupAccountsTotal(g)
  if (total === 0) return t('plus.dispatchDiag.overview.noBoundAccounts')
  if (g.serving < total) return t('plus.dispatchDiag.overview.disabledAccountsCount', { count: total - g.serving })
  return t('plus.dispatchDiag.overview.allAccountsServing')
}

async function snoozeTodo(accountId: number) {
  if (accountId <= 0 || snoozingId.value === accountId) return
  snoozingId.value = accountId
  try {
    await dispatchApi.snooze(accountId, true)
    appStore.showSuccess('已记下，24 小时内不再提醒')
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    snoozingId.value = null
  }
}

async function load() {
  const reqWin = win.value
  loading.value = true
  try {
    const [ov, h] = await Promise.all([
      dispatchApi.overview(reqWin),
      dispatchApi.detectHealth().catch(() => null)
    ])
    if (reqWin !== win.value) return
    data.value = ov
    health.value = h
    const plats = data.value.platforms ?? []
    if (!plats.some((p) => p.platform === platform.value)) {
      platform.value = plats[0]?.platform ?? ''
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
  storageKey: 'plus-dispatch-overview-autorefresh',
  intervals: [10, 15, 30, 60],
  defaultInterval: 30,
  defaultEnabled: true,
  onRefresh: load,
  shouldPause: () => typeof document !== 'undefined' && document.hidden
})

onMounted(() => {
  autoRefresh.setEnabled(autoRefresh.enabled.value)
  void load()
})

function setWindow(w: WindowSec) {
  if (win.value === w) return
  win.value = w
  void router.replace({ query: { ...route.query, window: String(w) } })
  void load()
}

watch(
  () => route.query.window,
  (q) => {
    const next = normalizeWindowSec(q)
    if (next !== win.value) {
      win.value = next
      void load()
    }
  }
)

function onIntervalChange(ev: Event) {
  const n = Number((ev.target as HTMLSelectElement).value)
  if (Number.isFinite(n) && n > 0) {
    autoRefresh.setInterval(n)
  }
}

function pick(p: string) {
  platform.value = p
  try {
    localStorage.setItem(PLATFORM_KEY, p)
  } catch {
    // 存不了就不记，不影响显示
  }
  void router.replace({ query: { ...route.query, platform: p, window: String(win.value) } })
}

const rateOf = (x: { ok: number; fail: number }) => okRate(x.ok, x.fail)
const statesOf = (p: OverviewPlatform) => STATE_ORDER.filter((k) => Boolean(p.states?.[k]))
const todo = computed(() => (data.value?.todo ?? []).filter((item) => item.platform === platform.value))
const visibleTodos = computed(() => (todoExpanded.value ? todo.value : todo.value.slice(0, 5)))
const groups = computed(() => (data.value?.groups ?? []).filter((g) => g.platform === platform.value))
const hiddenIdleCount = computed(() => groups.value.filter(isHideableIdleGroup).length)
const visibleGroups = computed(() =>
  hideIdleGroups.value ? groups.value.filter((g) => !isHideableIdleGroup(g)) : groups.value
)
const guardedHere = computed(() => (data.value?.guarded ?? []).filter((g) => g.platform === platform.value))
const aname = (id: number) => data.value?.names?.accounts?.[String(id)] ?? `#${id}`

const guardedNames = (list?: GuardedAcc[] | null) => {
  const items = list ?? []
  return items.length > 2
    ? t('plus.dispatchDiag.overview.moreCount', {
        names: items
          .slice(0, 2)
          .map((g) => aname(g.account_id))
          .join('、'),
        count: items.length
      })
    : items.map((g) => aname(g.account_id)).join('、')
}

const guardedTip = (list?: GuardedAcc[] | null) =>
  (list ?? [])
    .map(
      (g) =>
        `${aname(g.account_id)}（${g.paused ? t('plus.dispatchDiag.overview.guardedPaused') : t('plus.dispatchDiag.overview.guardedReduced')}）：${(g.models ?? []).join('、')}`
    )
    .join('\n')

const groupsText = (names?: string[] | null) => {
  const list = names ?? []
  return list.length > 1
    ? t('plus.dispatchDiag.overview.moreGroups', { first: list[0], count: list.length })
    : (list[0] ?? t('plus.dispatchDiag.overview.noGroupName'))
}

const openGroup = (id: number) =>
  router.push({ path: `${DISPATCH_BASE}/group/${id}`, query: { window: String(win.value) } })
</script>
