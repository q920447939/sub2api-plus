<!-- [plus] 上游调度台 · 调度总览：窗口切换（15m / 1h / 24h）+ 平台健康卡片 + 待处理事项 + 9 列分组诊断矩阵 -->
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
            v-for="p in data.platforms"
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
                :text="`${STATE_META[k].label} ${p.states[k]}`"
                :tone="STATE_META[k].tone"
                :tip="STATE_META[k].tip"
              />
            </div>
          </button>
        </div>

        <DetectHealthCard v-if="health" :health="health" />

        <!-- 待处理事项 -->
        <div class="flex items-center gap-2 px-1 pt-2 text-sm text-gray-500">
          {{ t('plus.dispatchDiag.overview.todoTitle') }} · {{ platformLabel(platform) }}
          <span class="badge" :class="todo.length ? 'badge-danger' : 'badge-success'">{{ todo.length }}</span>
          <span v-if="data.snoozed" class="text-xs text-gray-400">
            {{ t('plus.dispatchDiag.overview.snoozedTip', { count: data.snoozed }) }}
          </span>
        </div>
        <div class="card divide-y divide-gray-100 p-0 dark:divide-dark-700">
          <div
            v-for="item in todo"
            :key="`${item.account_id}-${item.kind}-${item.model ?? ''}`"
            class="flex items-center gap-4 px-5 py-3"
            data-testid="dispatch-todo"
          >
            <div class="w-36 shrink-0">
              <Tag :text="item.kind" :tone="item.level === 'bad' ? 'red' : 'amber'" />
            </div>
            <div class="min-w-0 flex-1">
              <div class="font-semibold">
                {{ item.name }}
                <span class="ml-2 text-sm font-normal text-gray-500">{{ groupsText(item.groups) }}</span>
              </div>
              <div class="text-xs text-gray-500">{{ item.detail }}</div>
            </div>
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
          <div v-if="!todo.length" class="py-8 text-center text-sm text-gray-400">
            {{ t('plus.dispatchDiag.overview.noTodo') }}
          </div>
        </div>

        <!-- 故障保护中的账号（按账号去重） -->
        <div class="px-1 pt-2 text-sm text-gray-500">
          {{ t('plus.dispatchDiag.overview.groupsTitle') }} · {{ platformLabel(platform) }}
        </div>
        <div v-if="guardedHere.length" class="card px-5 py-3 text-sm" data-testid="dispatch-guarded">
          <div class="mb-1.5 text-gray-500">
            {{ t('plus.dispatchDiag.overview.guardedTitle', { count: guardedHere.length }) }}
            <span class="ml-2 text-xs text-gray-400">{{ t('plus.dispatchDiag.overview.guardedSubtitle') }}</span>
          </div>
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
            <span class="font-mono text-xs text-gray-600 dark:text-dark-300">{{ g.models.join('、') }}</span>
            <span class="text-xs text-gray-400">· {{ t('plus.dispatchDiag.overview.involvingGroups', { count: g.groups ?? 0 }) }}</span>
          </div>
        </div>

        <!-- 9 列分组诊断矩阵 -->
        <div class="card overflow-x-auto p-0">
          <table class="table min-w-[960px]" data-testid="dispatch-diag-matrix">
            <thead>
              <tr>
                <th>{{ t('plus.dispatchDiag.overview.colGroup') }}</th>
                <th>{{ t('plus.dispatchDiag.overview.colFailRate') }}</th>
                <th>{{ t('plus.dispatchDiag.overview.colRescued') }}</th>
                <th>{{ t('plus.dispatchDiag.overview.colTtft') }}</th>
                <th>{{ t('plus.dispatchDiag.overview.colTps') }}</th>
                <th>{{ t('plus.dispatchDiag.overview.colCache') }}</th>
                <th>{{ t('plus.dispatchDiag.overview.colServing') }}</th>
                <th>{{ t('plus.dispatchDiag.overview.colConcurrency') }}</th>
                <th>{{ t('plus.dispatchDiag.overview.colVerdict') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="g in groups"
                :key="g.id"
                class="cursor-pointer transition-colors hover:bg-gray-50 dark:hover:bg-dark-800/70"
                data-testid="dispatch-group-row"
                @click="openGroup(g.id)"
              >
                <!-- 1. 分组名 + 等级色条 + 账号在岗概况 -->
                <td class="relative pl-4">
                  <span
                    class="absolute bottom-2 left-1.5 top-2 w-1 rounded-full"
                    :class="diagStripeClass(g.level)"
                  />
                  <div class="font-semibold text-gray-900 dark:text-white">{{ g.name }}</div>
                  <div class="text-xs text-gray-400">
                    {{ t('plus.dispatchDiag.overview.servingBrief', { accounts: groupAccountsTotal(g), serving: g.serving }) }}
                    <template v-if="g.zero_accounts > 0">
                      · {{ t('plus.dispatchDiag.overview.zeroBrief', { count: g.zero_accounts }) }}
                    </template>
                  </div>
                </td>

                <!-- 2. 客户失败率 -->
                <td class="tabular-nums">
                  <div class="font-semibold" :class="failRateTone(g.client_fail_rate)">
                    {{ formatPct1(g.client_fail_rate) }}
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

                <!-- 3. 已救回 -->
                <td class="tabular-nums">
                  <div class="font-semibold">{{ formatPct1(g.rescue_rate) }}</div>
                  <div class="text-xs text-gray-400">
                    {{ t('plus.dispatchDiag.common.times', { count: num(g.rescued ?? 0) }) }}
                  </div>
                </td>

                <!-- 4. 首字 P90 -->
                <td class="tabular-nums">
                  <div class="font-semibold" :class="ttftTone(g.ttft_p90_ms)">
                    {{ formatTtftMs(g.ttft_p90_ms) }}
                  </div>
                  <div class="text-xs text-gray-400">
                    {{ t('plus.dispatchDiag.common.samples', { count: num(g.ttft_samples ?? 0) }) }}
                  </div>
                </td>

                <!-- 5. 生成速度 -->
                <td class="tabular-nums">
                  <div class="font-semibold" :class="tpsTone(g.tps, g.tps_samples)">
                    {{ formatTps(g.tps, g.tps_samples) }}
                  </div>
                  <div class="text-xs text-gray-400">
                    {{ t('plus.dispatchDiag.common.samples', { count: num(g.tps_samples ?? 0) }) }}
                  </div>
                </td>

                <!-- 6. 缓存率 + 1h ΔCache -->
                <td class="tabular-nums">
                  <div class="font-semibold">{{ formatPct1(g.cache_rate) }}</div>
                  <div
                    v-if="g.cache_delta != null"
                    class="text-xs"
                    :class="cacheDeltaTone(g.cache_delta, g.cache_alert)"
                  >
                    {{
                      Math.abs(g.cache_delta) < 0.05
                        ? t('plus.dispatchDiag.overview.cacheFlat')
                        : t('plus.dispatchDiag.overview.cacheDelta1h', { delta: cacheDeltaText(g.cache_delta) })
                    }}
                  </div>
                  <div v-else class="text-xs text-gray-400">—</div>
                </td>

                <!-- 7. 真正在岗 / 总账号 -->
                <td class="tabular-nums">
                  <div class="font-semibold">{{ g.serving }} / {{ groupAccountsTotal(g) }}</div>
                  <div class="text-xs text-gray-400">
                    {{ t('plus.dispatchDiag.overview.zeroAccountsCount', { count: g.zero_accounts }) }}
                    <template v-if="(g.blocked_accounts ?? 0) > 0">
                      · {{ t('plus.dispatchDiag.overview.blockedAccountsCount', { count: g.blocked_accounts }) }}
                    </template>
                  </div>
                </td>

                <!-- 8. 并发 / 容量 -->
                <td class="tabular-nums">
                  <div class="font-semibold" :class="concurrencyTone(g.concurrency ?? 0, g.capacity ?? 0)">
                    {{ num(g.concurrency ?? 0) }} / {{ num(g.capacity ?? 0) }}
                  </div>
                  <div class="text-xs text-gray-400">
                    {{
                      t('plus.dispatchDiag.overview.concurrencyMeta', {
                        pct: groupLoadPct(g),
                        users: num(g.users ?? 0),
                        keys: num(g.keys ?? 0)
                      })
                    }}
                  </div>
                </td>

                <!-- 9. 结论 + 病因摘要 -->
                <td class="max-w-[220px]">
                  <div class="flex items-center gap-1.5">
                    <Tag :text="g.verdict || t('plus.dispatchDiag.common.noData')" :tone="diagLevelTone(g.level)" />
                  </div>
                  <div v-if="g.summary" class="mt-1 truncate text-xs text-gray-500" :title="g.summary">
                    {{ g.summary }}
                  </div>
                  <div
                    v-if="g.guarded_accounts.length"
                    class="mt-0.5 truncate text-[11px] text-amber-700 dark:text-amber-400"
                    :title="guardedTip(g.guarded_accounts)"
                    data-testid="dispatch-group-guarded"
                  >
                    {{ guardedNames(g.guarded_accounts) }}
                  </div>
                </td>
              </tr>

              <tr v-if="!groups.length">
                <td colspan="9" class="py-10 text-center text-sm text-gray-400">
                  {{ t('plus.dispatchDiag.overview.emptyGroups') }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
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
import { extractApiErrorMessage } from '@/utils/apiError'
import {
  dispatchApi,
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
  cacheDeltaText,
  cacheDeltaTone,
  concurrencyTone,
  diagLevelTone,
  diagStripeClass,
  failRateTone,
  formatPct1,
  formatTps,
  formatTtftMs,
  normalizeWindowSec,
  tpsTone,
  ttftTone
} from '../shared/diagText'
import { STATUS_META, dt, num, platformName } from '../shared/format'
import { okRate, rateStatus, rateText, rateTone } from '../shared/rate'
import { STATE_META, STATE_ORDER } from '../shared/stateMeta'

const PLATFORM_KEY = 'plus-dispatch-overview-platform'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const data = ref<Overview | null>(null)
const health = ref<DetectHealth | null>(null)
const error = ref('')
const loading = ref(false)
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

function groupAccountsTotal(g: OverviewGroup): number {
  return g.accounts != null ? g.accounts : g.serving
}

function groupLoadPct(g: OverviewGroup): number {
  if (!g.capacity || g.capacity <= 0) return 0
  return Math.round(((g.concurrency ?? 0) * 100) / g.capacity)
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
    if (!data.value.platforms.some((p) => p.platform === platform.value)) {
      platform.value = data.value.platforms[0]?.platform ?? ''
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
const statesOf = (p: OverviewPlatform) => STATE_ORDER.filter((k) => p.states[k])
const todo = computed(() => data.value?.todo.filter((item) => item.platform === platform.value) ?? [])
const groups = computed(() => data.value?.groups.filter((g) => g.platform === platform.value) ?? [])
const guardedHere = computed(() => data.value?.guarded.filter((g) => g.platform === platform.value) ?? [])
const aname = (id: number) => data.value?.names.accounts[String(id)] ?? `#${id}`

const guardedNames = (list: GuardedAcc[]) =>
  list.length > 2
    ? t('plus.dispatchDiag.overview.moreCount', {
        names: list
          .slice(0, 2)
          .map((g) => aname(g.account_id))
          .join('、'),
        count: list.length
      })
    : list.map((g) => aname(g.account_id)).join('、')

const guardedTip = (list: GuardedAcc[]) =>
  list
    .map(
      (g) =>
        `${aname(g.account_id)}（${g.paused ? t('plus.dispatchDiag.overview.guardedPaused') : t('plus.dispatchDiag.overview.guardedReduced')}）：${g.models.join('、')}`
    )
    .join('\n')

const groupsText = (names: string[]) =>
  names.length > 1
    ? t('plus.dispatchDiag.overview.moreGroups', { first: names[0], count: names.length })
    : (names[0] ?? t('plus.dispatchDiag.overview.noGroupName'))

const openGroup = (id: number) =>
  router.push({ path: `${DISPATCH_BASE}/group/${id}`, query: { window: String(win.value) } })
</script>
