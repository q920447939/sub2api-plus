<!-- [plus] 上游调度台 · 分组页：先看每个账号在这个分组承接多少（摘要），再按线路看（目录，有问题的排前面，点开看每个账号的目标份额 / 实际份额 / 份额偏差） -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-group">
      <div class="flex items-center gap-1.5 text-sm text-gray-500" data-testid="dispatch-crumb">
        <router-link :to="`${DISPATCH_BASE}/overview`" class="text-primary-600 hover:underline">调度总览</router-link>
        <template v-if="data">
          <span class="text-gray-400">›</span>
          <router-link :to="{ path: `${DISPATCH_BASE}/overview`, query: { platform: data.group.platform } }" class="text-primary-600 hover:underline">{{ platformName(data.group.platform) }}</router-link>
          <span class="text-gray-400">›</span><span>{{ data.group.name }}</span>
        </template>
      </div>
      <div v-if="!data" class="py-16 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
      <template v-else>
        <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h1 class="text-2xl font-bold">{{ data.group.name }}</h1>
          <span class="text-sm text-gray-500">{{ platformName(data.group.platform) }} · 在岗账号 {{ data.group.serving }} · 近 24 小时 {{ num(data.group.ok + data.group.fail) }} 次 · 成功率 <b :class="rateTone(rate)">{{ rateText(rate) }}</b></span>
          <span v-if="data.strategy" class="text-xs text-gray-500" :title="data.strategy_inherited ? '没给这个分组单独设策略，用的是全局默认；在「处置规则设置」里可以按分组改' : '这个分组单独设了策略；在「处置规则设置」里可以改回继承全局'" data-testid="dispatch-group-strategy">
            自动权重策略：{{ strategyLabel }}<span v-if="data.strategy_inherited" class="text-gray-400">（继承全局）</span>
          </span>
          <span class="flex-1" />
          <button type="button" class="btn btn-secondary" :disabled="loading" title="刷新" @click="load"><Icon name="refresh" size="md" :class="loading ? 'animate-spin' : ''" /></button>
        </div>
        <ApplyOff v-if="!data.apply" :rules="0" @changed="load" />

        <div class="px-1 text-sm text-gray-500">账号 · 在这个分组承接多少<span class="ml-2 text-xs text-gray-400">按各线路请求量折算；目标份额按基准权重和故障保护算出</span></div>
        <div class="card overflow-x-auto p-0">
          <table class="table">
            <thead><tr><th>账号</th><th>状态</th><th>目标份额</th><th :title="ACTUAL_TIP">实际份额<span class="font-normal text-gray-400">（最近）</span></th><th :title="DEV_TIP">份额偏差<span class="font-normal text-gray-400">（百分点）</span></th><th>成功 / 失败</th><th></th></tr></thead>
            <tbody>
              <tr v-for="a in data.accounts" :key="a.account_id" data-testid="dispatch-group-account">
                <td class="whitespace-nowrap font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${a.account_id}`" class="hover:underline">{{ aname(a.account_id) }}</router-link></td>
                <td><div class="flex flex-wrap gap-1.5"><Tag v-for="s in a.states" :key="s" :text="STATE_META[s].label" :tone="STATE_META[s].tone" :tip="STATE_META[s].tip" /></div></td>
                <td class="font-semibold tabular-nums">{{ a.no_recent ? '—' : shareText(a.target) }}</td>
                <td class="tabular-nums"><div class="font-semibold">{{ a.no_recent ? '—' : shareText(a.actual) }}</div><div class="text-xs text-gray-400">24 小时 {{ shareText(a.actual_24h) }}</div></td>
                <td class="font-semibold tabular-nums" :class="a.no_recent || a.recent ? 'text-gray-400' : devTone(a.dev)" :title="a.no_recent ? '最近一个窗口没有请求，目标份额算不出来，偏差也先不判断' : a.recent ? '权重刚调整过（不到 2 小时），实际份额还含调整前的流量，偏差先不判断' : DEV_TIP">{{ a.no_recent ? '—' : a.recent ? '刚调整' : devText(a.dev) }}</td>
                <td class="whitespace-nowrap tabular-nums">{{ num(a.ok) }} <span class="text-gray-400">/</span> <span :class="a.fail && !a.ok ? 'text-red-600' : ''">{{ num(a.fail) }}</span></td>
                <td class="text-right"><button type="button" class="btn btn-secondary btn-sm whitespace-nowrap" data-testid="dispatch-group-adjust" @click="weight = { accountId: a.account_id, groupId: data.group.id }">调整权重</button></td>
              </tr>
            </tbody>
          </table>
        </div>

        <div class="px-1 text-sm text-gray-500">人工设定（例外）· {{ data.manual.length }}<span class="ml-2 text-xs text-gray-400">平时不用管：系统每 10 分钟按真实流量算自动权重。需要例外时在上面账号表或下面线路明细里点「调整」；人工设定优先于自动权重，到期后自动回到自动权重</span></div>
        <div class="card overflow-x-auto p-0" data-testid="dispatch-group-manual">
          <table v-if="data.manual.length" class="table">
            <thead><tr><th>账号</th><th>模型</th><th>设置</th><th>到期</th><th>谁 · 什么时候 · 为什么</th><th></th></tr></thead>
            <tbody>
              <tr v-for="r in data.manual" :key="`${r.account_id}-${r.model}`" data-testid="dispatch-group-rule">
                <td class="whitespace-nowrap font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="hover:underline">{{ aname(r.account_id) }}</router-link></td>
                <td :class="r.model ? 'font-mono text-sm' : 'text-gray-500'">{{ r.model || '全部模型' }}</td>
                <td><FlowButton :rules="[r]" :groups="1" :model="r.model" @click="weight = { accountId: r.account_id, model: r.model }" /></td>
                <td class="whitespace-nowrap text-xs" :class="r.expires_at ? 'text-gray-600' : 'text-amber-600'" data-testid="dispatch-group-rule-expires">{{ r.expires_at ? expiresText(r.expires_at) : '一直有效' }}</td>
                <td class="max-w-[360px] truncate text-xs text-gray-500">{{ [r.operator?.split('@')[0], dt(r.created_at), r.note].filter(Boolean).join(' · ') }}</td>
                <td class="text-right"><button type="button" class="btn btn-secondary btn-sm" @click="restore(r)">撤销设定</button></td>
              </tr>
            </tbody>
          </table>
          <div v-else class="py-6 text-center text-sm text-gray-400">这个分组里没有人工设定</div>
        </div>

        <div class="px-1 text-sm text-gray-500">线路 · {{ data.lanes.length }} 条<span class="ml-2 text-xs text-gray-400">有问题的排前面，点开看每个账号；只列近 24 小时有请求的线路</span></div>
        <div class="card divide-y divide-gray-100 p-0 dark:divide-dark-700">
          <div v-for="l in data.lanes" :key="l.model">
            <div class="flex cursor-pointer flex-wrap items-center gap-3 px-5 py-3 hover:bg-gray-50 dark:hover:bg-dark-800" data-testid="dispatch-lane-head" @click="toggle(l.model)">
              <span class="inline-block w-3 text-gray-400 transition-transform" :class="open.has(l.model) ? 'rotate-90' : ''">›</span>
              <span class="font-mono text-sm font-semibold">{{ l.model }}</span>
              <span class="text-xs text-gray-500">近 24 小时 {{ num(l.ok + l.fail) }} 次 · 成功率 <b :class="rateTone(okRate(l.ok, l.fail))">{{ rateText(okRate(l.ok, l.fail)) }}</b></span>
              <span class="flex-1" />
              <Tag v-for="c in chips(l)" :key="c.text" :text="c.text" :tone="c.tone" />
              <button type="button" class="text-xs text-primary-600 hover:underline" :data-testid="`dispatch-lane-why-${l.model}`" @click.stop="explain = { groupId: data.group.id, model: l.model }">为什么</button>
            </div>
            <div v-if="open.has(l.model)" class="border-t border-gray-100 px-5 py-3 dark:border-dark-700">
              <div class="mb-1 flex items-center gap-2 text-xs text-gray-500">
                份额走势 · 近 24 小时
                <span class="text-gray-400">每次自动分配写下的目标份额</span>
                <span class="flex-1" />
                <button type="button" class="text-primary-600 hover:underline" :disabled="histBusy === l.model" :data-testid="`dispatch-lane-history-${l.model}`" @click.stop="loadHist(l.model)">{{ histBusy === l.model ? '读取中…' : '刷新' }}</button>
              </div>
              <div v-if="hist[l.model]" data-testid="dispatch-lane-history-chart">
                <LineChart :lines="chartOf(l.model).lines" :labels="chartOf(l.model).labels" :fmt="pctFmt" :height="160" />
              </div>
              <div v-else class="py-3 text-center text-xs text-gray-400">{{ histError || '展开后点「刷新」读取份额走势' }}</div>
            </div>
            <LaneTable v-if="open.has(l.model)" :lane="l" :names="data.names" class="border-t border-gray-100 dark:border-dark-700" @adjust="weight = { accountId: $event, model: l.model, groupId: data.group.id }" />
          </div>
        </div>
      </template>
    </div>
  <WeightDialog :target="weight" @close="weight = null" @saved="load" />
  <ExplainDialog :target="explain" @close="explain = null" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type AllocHistory, type GroupDetail, type GroupLane, type Rule } from '../api'
import { DISPATCH_BASE } from '../routes'
import ApplyOff from '../shared/ApplyOff.vue'
import ExplainDialog, { type ExplainTarget } from '../shared/ExplainDialog.vue'
import FlowButton from '../shared/FlowButton.vue'
import LaneTable from '../shared/LaneTable.vue'
import LineChart, { type ChartLine } from '../shared/LineChart.vue'
import Tag from '../shared/Tag.vue'
import WeightDialog, { type WeightTarget } from '../shared/WeightDialog.vue'
import { STATE_META } from '../shared/stateMeta'
import { ACTUAL_TIP, DEV_TIP, STRATEGY_TEXT, expiresText } from '../shared/laneText'
import { dt, num, platformName } from '../shared/format'
import { devText, devTone, okRate, rateText, rateTone, shareText } from '../shared/rate'

const route = useRoute()
const appStore = useAppStore()
const data = ref<GroupDetail | null>(null)
const error = ref('')
const loading = ref(false)
const open = ref<Set<string>>(new Set())
const weight = ref<WeightTarget | null>(null)
const explain = ref<ExplainTarget | null>(null)
const hist = ref<Record<string, AllocHistory>>({})
const histBusy = ref('')
const histError = ref('')
let loadedId = 0

const groupId = computed(() => Number(route.params.id))
const rate = computed(() => (data.value ? okRate(data.value.group.ok, data.value.group.fail) : null))
const aname = (id: number) => data.value?.names.accounts[String(id)] ?? `#${id}`
const strategyLabel = computed(() => (data.value?.strategy ? STRATEGY_TEXT[data.value.strategy] : ''))

async function load() {
  const id = groupId.value
  loading.value = true
  try {
    const v = await dispatchApi.overviewGroup(id)
    if (id !== groupId.value) return
    data.value = v
    // 第一次进这个分组：最需要看的那条线路默认展开；刷新时不改变已经展开的
    if (loadedId !== id) {
      loadedId = id
      const first = v.lanes[0]
      open.value = new Set(first?.bad ? [first.model] : [])
    }
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  } finally {
    loading.value = false
  }
}
watch(groupId, () => { data.value = null; void load() }, { immediate: true })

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

// 把快照点按时间排成折线：每个账号一条，值是目标份额（%）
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
    values: times.map((t) => vals.get(t) ?? null)
  }))
  return { labels: times.map((t) => new Date(t).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })), lines }
}

// 撤销一条人工设定，这条线路回到自动权重（自动权重不在这个列表里，后端也会拒绝）
async function restore(r: Rule) {
  try {
    await dispatchApi.restore(r.account_id, r.group_id, r.model)
    appStore.showSuccess('已撤销设定')
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}

// 线路目录里一行右边的标记：只写需要注意的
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
