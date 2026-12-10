<!-- [plus] 上游调度台 · 调度总览：平台 → 分组，加上待处理事项。数字都是近 24 小时；点平台卡片看这个平台，点分组进分组页 -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-overview">
      <div class="flex items-center gap-3 text-sm text-gray-500">
        <span>近 24 小时<template v-if="data"> · 数据截至 {{ dt(data.as_of) }}</template></span>
        <span class="flex-1" />
        <MasterSwitch @changed="load" />
        <button type="button" class="btn btn-secondary" :disabled="loading" title="刷新" @click="load"><Icon name="refresh" size="md" :class="loading ? 'animate-spin' : ''" /></button>
      </div>
      <ApplyOff v-if="data && !data.apply" :rules="0" @changed="load" />
      <div v-if="!data" class="py-16 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
      <template v-else>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <button
            v-for="p in data.platforms" :key="p.platform" type="button" class="card px-5 py-4 text-left"
            :class="p.platform === platform ? 'ring-2 ring-gray-900 dark:ring-white' : ''" data-testid="dispatch-platform" @click="pick(p.platform)"
          >
            <div class="flex items-center gap-2 text-sm text-gray-500">
              <i class="h-2 w-2 rounded-full" :class="STATUS_META[rateStatus(rateOf(p))].dot" />{{ platformName(p.platform) }}<span class="text-xs text-gray-400">· {{ p.accounts }} 个账号</span>
            </div>
            <div class="mt-1.5 text-3xl font-semibold tabular-nums" :class="rateTone(rateOf(p))">{{ rateText(rateOf(p)) }}</div>
            <div class="text-xs text-gray-500">成功率 · {{ num(p.ok + p.fail) }} 次请求</div>
            <div class="mt-3 flex flex-wrap gap-1.5">
              <Tag v-for="k in statesOf(p)" :key="k" :text="`${STATE_META[k].label} ${p.states[k]}`" :tone="STATE_META[k].tone" :tip="STATE_META[k].tip" />
            </div>
          </button>
        </div>

        <DetectHealthCard v-if="health" :health="health" />

        <div class="flex items-center gap-2 px-1 pt-2 text-sm text-gray-500">
          待处理事项 · {{ platformName(platform) }}
          <span class="badge" :class="todo.length ? 'badge-danger' : 'badge-success'">{{ todo.length }}</span>
          <span v-if="data.snoozed" class="text-xs text-gray-400">另有 {{ data.snoozed }} 个账号标了「已知」，暂不列出</span>
        </div>
        <div class="card divide-y divide-gray-100 p-0 dark:divide-dark-700">
          <div v-for="t in todo" :key="`${t.account_id}-${t.kind}-${t.model ?? ''}`" class="flex items-center gap-4 px-5 py-3" data-testid="dispatch-todo">
            <div class="w-36 shrink-0"><Tag :text="t.kind" :tone="t.level === 'bad' ? 'red' : 'amber'" /></div>
            <div class="min-w-0 flex-1">
              <div class="font-semibold">{{ t.name }}<span class="ml-2 text-sm font-normal text-gray-500">{{ groupsText(t.groups) }}</span></div>
              <div class="text-xs text-gray-500">{{ t.detail }}</div>
            </div>
            <router-link :to="t.group_id && !t.account_id ? `${DISPATCH_BASE}/group/${t.group_id}` : `${DISPATCH_BASE}/account/${t.account_id}`" class="btn btn-secondary btn-sm">{{ t.group_id && !t.account_id ? '看线路' : '去处理' }}</router-link>
          </div>
          <div v-if="!todo.length" class="py-8 text-center text-sm text-gray-400">没有待处理事项</div>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">分组 · {{ platformName(platform) }}</div>
        <div v-if="guardedHere.length" class="card px-5 py-3 text-sm" data-testid="dispatch-guarded">
          <div class="mb-1.5 text-gray-500">故障保护中的账号 · {{ guardedHere.length }} 个<span class="ml-2 text-xs text-gray-400">故障保护按「账号 × 模型」算，同一个账号会出现在它所在的每个分组里，下面按账号只列一次</span></div>
          <div v-for="g in guardedHere" :key="g.account_id" class="flex flex-wrap items-center gap-x-2 gap-y-1 py-0.5" data-testid="dispatch-guarded-row">
            <router-link :to="`${DISPATCH_BASE}/account/${g.account_id}`" class="font-semibold hover:underline">{{ aname(g.account_id) }}</router-link>
            <Tag :text="g.paused ? STATE_META.paused.label : STATE_META.reduced.label" :tone="g.paused ? STATE_META.paused.tone : STATE_META.reduced.tone" :tip="g.paused ? STATE_META.paused.tip : STATE_META.reduced.tip" />
            <span class="font-mono text-xs text-gray-600 dark:text-dark-300">{{ g.models.join('、') }}</span>
            <span class="text-xs text-gray-400">· 涉及 {{ g.groups }} 个分组</span>
          </div>
        </div>
        <div class="card overflow-x-auto p-0">
          <table class="table">
            <thead><tr><th>分组</th><th>在岗账号</th><th>24 小时请求</th><th>成功率</th><th>零权重账号</th><th>故障保护中</th></tr></thead>
            <tbody>
              <tr v-for="g in groups" :key="g.id" class="cursor-pointer" data-testid="dispatch-group-row" @click="openGroup(g.id)">
                <td class="font-semibold">{{ g.name }}</td>
                <td class="tabular-nums">{{ g.serving }}</td>
                <td class="tabular-nums">{{ num(g.ok + g.fail) }}</td>
                <td class="font-medium tabular-nums" :class="rateTone(rateOf(g))">{{ rateText(rateOf(g)) }}</td>
                <td><Tag v-if="g.zero_accounts" :text="`${g.zero_accounts} 个`" tone="gray" :tip="STATE_META.zero.tip" /><span v-else class="text-gray-400">—</span></td>
                <td>
                  <span v-if="g.guarded_accounts.length" class="text-sm text-amber-700 dark:text-amber-400" :title="guardedTip(g.guarded_accounts)" data-testid="dispatch-group-guarded">{{ guardedNames(g.guarded_accounts) }}</span>
                  <span v-else class="text-gray-400">—</span>
                </td>
              </tr>
              <tr v-if="!groups.length"><td colspan="6" class="py-10 text-center text-sm text-gray-400">这个平台近 24 小时没有流量的分组</td></tr>
            </tbody>
          </table>
        </div>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type DetectHealth, type GuardedAcc, type Overview, type OverviewPlatform } from '../api'
import { DISPATCH_BASE } from '../routes'
import ApplyOff from '../shared/ApplyOff.vue'
import DetectHealthCard from '../shared/DetectHealthCard.vue'
import MasterSwitch from '../shared/MasterSwitch.vue'
import Tag from '../shared/Tag.vue'
import { STATE_META, STATE_ORDER } from '../shared/stateMeta'
import { STATUS_META, dt, num, platformName } from '../shared/format'
import { okRate, rateStatus, rateText, rateTone } from '../shared/rate'

const PLATFORM_KEY = 'plus-dispatch-overview-platform'

const route = useRoute()
const router = useRouter()
const data = ref<Overview | null>(null)
const health = ref<DetectHealth | null>(null)
const error = ref('')
const loading = ref(false)
const platform = ref(typeof route.query.platform === 'string' ? route.query.platform : (readPlatform() ?? ''))

// 记住上次看的平台：存不了（无痕模式等）也照常显示
function readPlatform(): string | null {
  try {
    return localStorage.getItem(PLATFORM_KEY)
  } catch {
    return null
  }
}

async function load() {
  loading.value = true
  try {
    const [ov, h] = await Promise.all([dispatchApi.overview(), dispatchApi.detectHealth().catch(() => null)])
    data.value = ov
    health.value = h
    if (!data.value.platforms.some((p) => p.platform === platform.value)) platform.value = data.value.platforms[0]?.platform ?? ''
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  } finally {
    loading.value = false
  }
}
void load()

function pick(p: string) {
  platform.value = p
  try {
    localStorage.setItem(PLATFORM_KEY, p)
  } catch {
    // 存不了就不记，不影响显示
  }
}

const rateOf = (x: { ok: number; fail: number }) => okRate(x.ok, x.fail)
const statesOf = (p: OverviewPlatform) => STATE_ORDER.filter((k) => p.states[k])
const todo = computed(() => data.value?.todo.filter((t) => t.platform === platform.value) ?? [])
const groups = computed(() => data.value?.groups.filter((g) => g.platform === platform.value) ?? [])
const guardedHere = computed(() => data.value?.guarded.filter((g) => g.platform === platform.value) ?? [])
const aname = (id: number) => data.value?.names.accounts[String(id)] ?? `#${id}`
const guardedNames = (list: GuardedAcc[]) => (list.length > 2 ? `${list.slice(0, 2).map((g) => aname(g.account_id)).join('、')} 等 ${list.length} 个` : list.map((g) => aname(g.account_id)).join('、'))
const guardedTip = (list: GuardedAcc[]) => list.map((g) => `${aname(g.account_id)}（${g.paused ? '暂停分配' : '故障降权'}）：${g.models.join('、')}`).join('\n')
const groupsText = (names: string[]) => (names.length > 1 ? `${names[0]} 等 ${names.length} 个分组` : (names[0] ?? '没有分组'))
const openGroup = (id: number) => router.push(`${DISPATCH_BASE}/group/${id}`)
</script>
