<!-- [plus] 上游调度台 · 账号详情：一排大数字 + 大状态条；模型列表（同一套列，点开看指标、检测、趋势和同类对比）；
     所在分组（都是这个账号自己在各分组的数据，点开看它在每条线路上的权重来源和原因）；履历（系统处置 + 人工调整，按时间排） -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-account">
      <div class="flex items-center gap-1.5 text-sm text-gray-500">
        <router-link :to="`${DISPATCH_BASE}/board`" class="text-primary-600 hover:underline">上游账号</router-link>
        <template v-if="d"><span class="text-gray-400">›</span><span>{{ a.name }}</span></template>
      </div>
      <div v-if="!d" class="py-16 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
      <template v-else>
        <div class="flex flex-wrap items-start gap-3">
          <div>
            <h1 class="text-2xl font-bold text-gray-900 dark:text-white">{{ a.name }}</h1>
            <div class="mb-2.5 mt-1 text-sm text-gray-500">{{ platformName(a.platform) }} · {{ groupsText }} · 最近请求 {{ lastText(a.last_at, a.last_hour) }}</div>
            <Tags :rules="a.rules" :probes="a.probes" :groups="a.group_ids.length" :group-name="gname" :is-new="a.is_new" :created-at="a.created_at" :fail-models="a.fail_models" :guard="a.guard" :state="a.state" :fail-reason="a.fail_reason" :billing="a.billing" :gate="a.gate" @probe="probe = { accountId: a.id, itemId: $event }" />
            <div v-if="a.lock_until" class="mt-1.5 text-xs text-gray-500">已锁定 · {{ snoozeText(a.lock_until) }} 前系统不自动调整</div>
            <div v-if="a.snooze_until" class="mt-1.5 text-xs text-gray-500">已知 · {{ snoozeText(a.snooze_until) }} 前不提醒 <button type="button" class="text-primary-600 hover:underline" @click="snooze(false)">取消</button></div>
            <button v-else-if="a.needs" type="button" class="btn btn-secondary btn-sm mt-1.5" title="看过了（比如额度用完、等充值）：24 小时内这个账号不再亮「需要处理」，也不列进调度总览的待处理事项；不影响流量分配和故障保护，到期后问题还在会再提醒" data-testid="dispatch-snooze" @click="snooze(true)">标为已知</button>
          </div>
          <div class="ml-auto flex items-center gap-3">
            <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
              <button v-for="g in GRANS" :key="g.v" type="button" class="rounded-md px-3 py-1 text-sm" :class="gran === g.v ? 'bg-white font-medium shadow-sm dark:bg-dark-900' : 'text-gray-500'" @click="gran = g.v">{{ g.n }}</button>
            </div>
            <router-link
              :to="{ path: '/admin/ops', query: buildOpsLinkQuery({ platform: a.platform, accountId: a.id, windowSec: 86400 }) }"
              class="btn btn-secondary"
              data-testid="dispatch-account-ops"
            >
              错误日志
            </router-link>
            <button type="button" class="btn" :class="a.rules.length ? 'btn-secondary' : 'btn-primary'" @click="weight = { accountId: a.id }">权重 · {{ flowText(a.rules, a.group_ids.length, null).text }}</button>
          </div>
        </div>

        <ApplyOff v-if="!applyOn && a.rules.length" :rules="a.rules.length" @changed="load" />

        <div class="card grid grid-flow-col auto-cols-fr divide-x divide-gray-100 dark:divide-dark-700">
          <Kpi label="健康分" :value="String(c.score ?? '--')" :sub="STATUS_META[c.status].label" :tone="LV.score(c.score)" />
          <Kpi label="24 小时请求" :value="num(c.n24)" />
          <Kpi label="错误率" :value="pct1(c.err_pct)" :sub="times(c.failed)" :tone="LV.err(c.err_pct)" />
          <Kpi label="首字耗时" :value="c.ttft == null ? '—' : `${c.ttft.toFixed(1)} 秒`" :tone="LV.ttft(c.ttft)" />
          <Kpi label="输出速度" :value="c.tps == null ? '—' : String(Math.round(c.tps))" :sub="c.tps == null ? '' : 'tok/s'" />
          <Kpi label="缓存命中" :value="c.cache == null ? '—' : `${c.cache.toFixed(1)}%`" :sub="c.cache_read ? tok(c.cache_read) : ''" :tone="LV.cache(c.cache)" />
          <Kpi label="7 天成功" :value="num(a.week_ok)" :sub="`失败 ${num(a.week_fail)}`" />
        </div>
        <div class="card px-5 py-4">
          <StatusBar :bars="a.bars" :gran="gran" :marks="a.marks" tall />
          <div class="mt-2.5 flex justify-between text-xs text-gray-400"><span>{{ gran === 'day' ? '30 天前' : '48 小时前' }}</span><span>现在</span></div>
        </div>

        <div v-if="d.billing" class="card px-5 py-4" data-testid="dispatch-billing">
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
            <div class="text-sm font-semibold">上游余额和实际倍率</div>
            <span class="text-xs text-gray-500">{{ KIND_TEXT[d.billing.kind] }}<template v-if="d.billing.plan"> · {{ d.billing.plan }}</template></span>
            <span class="flex-1" />
            <span class="text-xs text-gray-400">{{ billingWhen }}</span>
            <button type="button" class="btn btn-secondary btn-sm" :disabled="reading" data-testid="dispatch-billing-read" @click="readBilling">{{ reading ? '读取中…' : '立即读取' }}</button>
          </div>
          <div v-if="d.billing.message" class="mt-1.5 text-xs" :class="d.billing.status === 'failed' ? 'text-red-600' : 'text-gray-500'">{{ d.billing.message }}</div>
          <div v-if="d.billing.kind === 'sub2api' || d.billing.kind === 'newapi'" class="mt-3 grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-4">
            <div>
              <div class="text-xs text-gray-500">剩余额度</div>
              <div class="text-lg font-semibold tabular-nums" :class="billingTone">{{ d.billing.balance != null ? usd(d.billing.balance) : d.billing.unlimited ? '不限' : '拿不到' }}</div>
              <div class="text-xs text-gray-400">{{ balanceSub }}</div>
            </div>
            <div>
              <div class="text-xs text-gray-500">预计还能用</div>
              <div class="text-lg font-semibold tabular-nums" :class="billingTone">{{ d.billing.empty ? '已用完' : d.billing.hours_left != null ? `约 ${hoursText(d.billing.hours_left)}` : '—' }}</div>
              <div class="text-xs text-gray-400">{{ burnText }}</div>
            </div>
            <div>
              <div class="text-xs text-gray-500">实际倍率 · 近 24 小时</div>
              <div class="text-lg font-semibold tabular-nums" data-testid="dispatch-billing-rate">{{ bRate(d.billing.rate) }}</div>
              <div class="text-xs text-gray-400">{{ rateSub }}</div>
            </div>
            <div>
              <div class="text-xs text-gray-500">对照</div>
              <div class="text-sm tabular-nums">上游声明 {{ bRate(d.billing.declared_rate) }} · 账号倍率 {{ bRate(d.billing.account_rate) }}</div>
              <div v-if="suggest" class="text-xs text-amber-600">账号倍率和实测相差两成以上，建议在账号管理改成 {{ bRate(d.billing.rate) }}</div>
            </div>
          </div>
        </div>

        <div v-if="d.gate" class="card px-5 py-4" data-testid="dispatch-gate">
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
            <div class="text-sm font-semibold">余额与 Key 失效保护</div>
            <Tag :text="gateMeta.text" :tone="gateMeta.tone" data-testid="dispatch-gate-tag" />
            <span class="text-xs text-gray-500">{{ gateWhen }}</span>
            <span class="flex-1" />
            <button type="button" class="btn btn-secondary btn-sm" :disabled="gateBusy" data-testid="dispatch-gate-probe" @click="probeGate">{{ gateBusy ? '读取中…' : '立即读取余额' }}</button>
            <button v-if="gateAcked" type="button" class="btn btn-secondary btn-sm" :disabled="gateBusy" data-testid="dispatch-gate-clear" @click="clearGateAck">取消确认</button>
            <button v-else type="button" class="btn btn-primary btn-sm" :disabled="gateBusy" data-testid="dispatch-gate-ack" @click="ackGate">确认已充值 · 恢复分配</button>
          </div>
          <div class="mt-1.5 text-xs" :class="d.gate.blocked ? 'text-red-600' : 'text-gray-500'">{{ gateText }}</div>
        </div>

        <div v-if="d && noTraffic" class="card px-5 py-4" data-testid="dispatch-silence">
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
            <div class="text-sm font-semibold">为什么没有流量</div>
            <span class="text-xs text-gray-500">这个账号最近没有一次请求。下面是每条线路现在会不会分到、为什么不会</span>
            <span class="flex-1" />
            <button type="button" class="btn btn-secondary btn-sm" :disabled="silenceBusy" data-testid="dispatch-silence-refresh" @click="loadSilence">{{ silenceBusy ? '检查中…' : '重新检查' }}</button>
          </div>
          <SilenceRows v-if="silence" :view="silence" class="mt-2" />
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">模型</div>
        <div class="card overflow-x-auto p-0">
          <table class="table min-w-[1250px]">
            <thead><tr><th class="sticky left-0 z-10">模型</th><th>{{ gran === 'day' ? '近 30 天' : '近 48 小时' }}</th><th>状态</th><ColHeads /><th class="sticky right-0 z-10">权重</th></tr></thead>
            <tbody>
              <template v-for="m in d.models" :key="m.model">
                <tr class="cursor-pointer" :class="openModel === m.model ? 'bg-gray-50 dark:bg-dark-800' : ''" data-testid="dispatch-model-row" @click="openModel = openModel === m.model ? '' : m.model">
                  <td class="sticky left-0 z-[1] whitespace-nowrap bg-white dark:bg-dark-900"><span class="mr-1.5 inline-block text-gray-400 transition-transform" :class="openModel === m.model ? 'rotate-90' : ''">›</span><span class="font-mono font-semibold">{{ m.model }}</span></td>
                  <td class="min-w-[300px]"><StatusBar :bars="m.bars" :gran="gran" :marks="marksOf(m.model)" /></td>
                  <td @click.stop><Tags :rules="a.rules" :probes="m.probes" :groups="a.group_ids.length" :group-name="gname" :model="m.model" :fail-models="m.fail ? [m.fail] : []" :guard="a.guard" @probe="probe = { accountId: a.id, itemId: $event, model: m.model }" /></td>
                  <ColCells :c="m.cols" />
                  <td class="sticky right-0 z-[1] bg-white dark:bg-dark-900" @click.stop><FlowButton :rules="a.rules" :groups="a.group_ids.length" :model="m.model" @click="weight = { accountId: a.id, model: m.model }" /></td>
                </tr>
                <tr v-if="openModel === m.model">
                  <td colspan="9" class="bg-gray-50/60 dark:bg-dark-800/40">
                    <ModelPanel :account-id="a.id" :model="m.model" :account-name="a.name" :marks="marksOf(m.model)" @probe="probe = { accountId: a.id, itemId: $event, model: m.model }" @open-account="openAccount" />
                  </td>
                </tr>
              </template>
              <tr v-if="!d.models.length"><td colspan="9" class="py-10 text-center text-sm text-gray-400">近 24 小时没有请求，也没有检测过</td></tr>
            </tbody>
          </table>
        </div>
        <div v-if="d.quiet" class="px-1 text-xs text-gray-400">另有 {{ d.quiet }} 个模型请求很少</div>

        <div class="px-1 pt-2 text-sm text-gray-500">所在分组<span class="ml-2 text-xs text-gray-400">都是这个账号自己在各分组的数据，点开看它在每条线路上为什么是现在这样；分组整体和同组账号的对比在分组页</span></div>
        <div class="card overflow-x-auto p-0">
          <table class="table min-w-[1000px]">
            <thead><tr><th>分组</th><th>它的近 24 小时</th><th>请求 · 成功率</th><th>目标 / 实际份额（最近）</th><th>状态</th><th></th></tr></thead>
            <tbody>
              <template v-for="g in d.groups" :key="g.group_id">
                <tr class="cursor-pointer" :class="openGroups.has(g.group_id) ? 'bg-gray-50 dark:bg-dark-800' : ''" data-testid="dispatch-account-group" @click="toggleGroup(g.group_id)">
                  <td class="whitespace-nowrap font-semibold"><span class="mr-1.5 inline-block text-gray-400 transition-transform" :class="openGroups.has(g.group_id) ? 'rotate-90' : ''">›</span>{{ g.name }}<div v-if="strategiesDiffer && g.strategy" class="text-xs font-normal text-gray-500" data-testid="dispatch-account-group-strategy">这个分组的份额按{{ stratText(g.strategy) }}算</div></td>
                  <td class="min-w-[200px]"><StatusBar :bars="g.bars" fixed /></td>
                  <td class="whitespace-nowrap tabular-nums">{{ num(g.ok + g.fail) }} 次 · <b :class="rateTone(okRate(g.ok, g.fail))">{{ rateText(okRate(g.ok, g.fail)) }}</b></td>
                  <td class="whitespace-nowrap tabular-nums" :title="ACTUAL_TIP"><b>{{ shareText(g.target) }}</b> <span class="text-gray-400">/</span> {{ shareText(g.actual) }}<div class="text-xs text-gray-400">24 小时 {{ shareText(g.actual_24h) }}</div></td>
                  <td>
                    <div class="flex flex-wrap gap-1.5">
                      <Tag v-for="s in g.states" :key="s" :text="STATE_META[s].label" :tone="STATE_META[s].tone" :tip="STATE_META[s].tip" :sub="modelsOf(g, s)" />
                      <span v-if="!g.states.length" class="text-xs text-gray-400">近 24 小时在这个分组没有流量</span>
                    </div>
                  </td>
                  <td class="whitespace-nowrap text-right" @click.stop>
                    <button type="button" class="btn btn-secondary btn-sm" data-testid="dispatch-account-group-adjust" @click="weight = { accountId: a.id, groupId: g.group_id }">调整权重</button>
                    <router-link :to="`${DISPATCH_BASE}/group/${g.group_id}`" class="btn btn-secondary btn-sm ml-2">分组页 ›</router-link>
                  </td>
                </tr>
                <tr v-if="openGroups.has(g.group_id)">
                  <td colspan="6" class="bg-gray-50/60 p-0 dark:bg-dark-800/40">
                    <table class="table" data-testid="dispatch-account-lanes">
                      <thead><tr><th>模型</th><th>基准权重</th><th>状态</th><th>目标份额</th><th>实际份额</th><th>成功 / 失败</th><th>说明</th></tr></thead>
                      <tbody>
                        <tr v-for="r in g.lanes" :key="r.model" data-testid="dispatch-account-lane">
                          <td class="font-mono text-sm">{{ r.model }}</td>
                          <td><div class="font-semibold tabular-nums">权重 {{ weightText(r.weight) }}</div><div class="text-xs text-gray-500" :title="sourceTip(r.base_source)">{{ sourceText(r.base_source) }}<template v-if="r.expires_at"> · {{ expiresText(r.expires_at) }}</template></div><div v-if="r.auto" class="text-xs text-gray-400" :title="autoTip(r.auto)">{{ autoText(r.auto) }}</div></td>
                          <td><Tag :text="STATE_META[r.state].label" :tone="STATE_META[r.state].tone" :tip="STATE_META[r.state].tip" /></td>
                          <td class="tabular-nums">{{ shareText(r.target) }}<div v-if="Math.abs(r.base_pct - r.target) >= 0.5" class="text-xs text-gray-500">基准 {{ shareText(r.base_pct) }}</div></td>
                          <td class="tabular-nums" :title="`近 24 小时 ${shareText(r.actual_24h)}`">{{ shareText(r.actual) }}</td>
                          <td class="whitespace-nowrap tabular-nums">{{ num(r.ok) }} <span class="text-gray-400">/</span> <span :class="r.fail && !r.ok ? 'text-red-600' : ''">{{ num(r.fail) }}</span></td>
                          <td class="text-xs text-gray-500">
                            <div>{{ whyText(r) }}</div>
                            <button type="button" class="mt-1 text-primary-600 hover:underline" :data-testid="`dispatch-lane-why-${r.model}`" @click.stop="explain = { accountId: a.id, groupId: g.group_id, model: r.model }">为什么</button>
                          </td>
                        </tr>
                        <tr v-if="!g.lanes.length"><td colspan="7" class="py-4 text-center text-sm text-gray-400">近 24 小时它在这个分组没有流量</td></tr>
                      </tbody>
                    </table>
                  </td>
                </tr>
              </template>
              <tr v-if="!d.groups.length"><td colspan="6" class="py-8 text-center text-sm text-gray-400">没有分组</td></tr>
            </tbody>
          </table>
        </div>

        <div class="flex flex-wrap items-center gap-3 px-1 pt-2 text-sm text-gray-500">
          <span>履历<span class="ml-2 text-xs text-gray-400">系统自动处置（暂停分配、压到最低、反复暂停）和人工调整，按时间排</span></span>
          <span class="flex-1" />
          <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
            <button v-for="n in HIST_DAYS" :key="n" type="button" class="rounded-md px-3 py-1 text-xs" :class="histDays === n ? 'bg-white font-medium shadow-sm dark:bg-dark-900' : 'text-gray-500'" @click="histDays = n">近 {{ n }} 天</button>
          </div>
        </div>
        <div class="card overflow-hidden p-0" data-testid="dispatch-history">
          <template v-for="h in history" :key="h.key">
            <RecordCard v-if="h.rec" :rec="h.rec" :names="d.names" @undo="undo" @move-away="moveAway" />
            <div v-else-if="h.ev" class="flex items-start gap-3 border-b border-gray-100 px-5 py-2.5 text-sm last:border-0 dark:border-dark-700" data-testid="dispatch-history-event">
              <span class="w-24 shrink-0 pt-0.5 text-xs tabular-nums text-gray-500">{{ dt(h.ev.at) }}</span>
              <Tag :text="EVENT_TEXT[h.ev.kind] ?? h.ev.kind" :tone="h.ev.kind === 'escalate' ? 'red' : h.ev.kind === 'avoid' ? 'dark' : 'amber'" />
              <span class="shrink-0 pt-0.5 font-mono text-xs text-gray-600 dark:text-dark-300">{{ h.ev.model }}</span>
              <span class="min-w-0 flex-1 text-gray-700 dark:text-dark-200">{{ h.ev.summary }}</span>
            </div>
          </template>
          <div v-if="!history.length" class="py-8 text-center text-sm text-gray-400">{{ histError || `近 ${histDays} 天没有系统处置，也没有人工调整` }}</div>
        </div>
      </template>
    </div>
    <WeightDialog :target="weight" @close="weight = null" @saved="load" />
    <ExplainDialog :target="explain" @close="explain = null" />
    <ProbeDialog :target="probe" @close="probe = null" @changed="load" @open-run="runId = $event" />
    <RunDialog :run-id="runId" @close="runId = null" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type AccountDetail, type DispatchState, type Gran, type GroupRow, type RecordView, type SilenceView, type TimelineEntry } from '../api'
import { DISPATCH_BASE } from '../routes'
import ApplyOff from '../shared/ApplyOff.vue'
import ColCells from '../shared/ColCells.vue'
import ColHeads from '../shared/ColHeads.vue'
import ExplainDialog, { type ExplainTarget } from '../shared/ExplainDialog.vue'
import FlowButton from '../shared/FlowButton.vue'
import Kpi from '../shared/Kpi.vue'
import ModelPanel from '../shared/ModelPanel.vue'
import ProbeDialog from '../shared/ProbeDialog.vue'
import RecordCard from '../shared/RecordCard.vue'
import RunDialog from '../shared/RunDialog.vue'
import SilenceRows from '../shared/SilenceRows.vue'
import StatusBar from '../shared/StatusBar.vue'
import Tag from '../shared/Tag.vue'
import Tags from '../shared/Tags.vue'
import WeightDialog, { type WeightTarget } from '../shared/WeightDialog.vue'
import { STATE_META } from '../shared/stateMeta'
import { buildOpsLinkQuery } from '../shared/diagText'
import { ACTUAL_TIP, STRATEGY_TEXT, autoText, autoTip, expiresText, sourceText, sourceTip, whyText } from '../shared/laneText'
import { okRate, rateText, rateTone, shareText, weightText } from '../shared/rate'
import { LV, STATUS_META, dt, flowText, lastText, num, pct1, platformName, times, tok } from '../shared/format'
import { KIND_TEXT, hoursText, rateText as bRate, readToast, urgent, usd } from '../shared/billingText'

const GRANS = [{ v: 'hour' as const, n: '按小时' }, { v: 'day' as const, n: '按天' }]
const HIST_DAYS = [7, 30, 180] as const
const EVENT_TEXT: Record<string, string> = { avoid: '暂停分配', reduce: '压到最低', escalate: '反复暂停' }
const route = useRoute()
const router = useRouter()
const appStore = useAppStore()
const d = ref<AccountDetail | null>(null)
const error = ref('')
const gran = ref<Gran>('hour')
const openModel = ref('')
const openGroups = ref<Set<number>>(new Set())
const applyOn = ref(true)
const weight = ref<WeightTarget | null>(null)
const explain = ref<ExplainTarget | null>(null)
const probe = ref<{ accountId: number; itemId: number; model?: string } | null>(null)
const runId = ref<number | null>(null)
const histDays = ref<(typeof HIST_DAYS)[number]>(30)
const events = ref<TimelineEntry[]>([])
const histError = ref('')
const reading = ref(false)
const gateBusy = ref(false)
const silence = ref<SilenceView | null>(null)
const silenceBusy = ref(false)

// 余额 / Key 闸门
const gate = computed(() => d.value?.gate)
const gateAcked = computed(() => {
  const at = gate.value?.state?.ack_until
  return !!at && new Date(at).getTime() > Date.now()
})
const gateMeta = computed(() => {
  const g = gate.value
  if (!g) return { text: '—', tone: 'gray' as const }
  if (g.blocked) return g.state?.kind === 'key' ? { text: 'Key 失效 · 已停分配', tone: 'red' as const } : { text: '余额用完 · 已停分配', tone: 'red' as const }
  if (gateAcked.value) return { text: '余额用完 · 已确认', tone: 'amber' as const }
  if (g.state?.state === 'empty') return { text: '余额用完 · 读取已过期', tone: 'amber' as const }
  if (g.state?.state === 'ok') return { text: '余额正常', tone: 'green' as const }
  return { text: '还没读到余额', tone: 'gray' as const }
})
const GATE_SOURCE: Record<string, string> = { poll: '余额轮询', hot_path: '调用结果', probe: '手动读取', manual: '人工确认' }
const gateWhen = computed(() => {
  const s = gate.value?.state
  if (!s) return '还没有读到上游余额；读到用完，或调用被上游拒绝后才会停分配'
  const at = new Date(s.observed_at).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })
  return `${GATE_SOURCE[s.source] ?? s.source} · ${at}${s.balance != null ? ` · 余额 ${usd(s.balance)}` : ''}`
})
const gateText = computed(() => {
  const g = gate.value
  if (!g) return ''
  if (gateAcked.value) return `已人工确认恢复：${new Date(g.state!.ack_until!).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })} 前不再按之前的读取结果停分配；之后再有新的余额用完记录会重新停。`
  if (g.blocked) return g.state?.kind === 'key' ? '上游 Key 认证失败：换 Key 之前它的请求都会失败。换好后点「确认已充值 · 恢复分配」，或等下一次读到正常的余额。' : '上游余额已用完：不再给它分份额（默认仅兜底）。充值后点「确认已充值 · 恢复分配」；下一轮余额读取读到正常也会自动解除。'
  return '没有停分配：读到余额正常、调用成功，或上次读取已经太早。'
})
async function probeGate() {
  gateBusy.value = true
  try {
    d.value!.gate = await dispatchApi.gateProbe(id.value)
    d.value!.billing = await dispatchApi.billing(id.value)
    toastReading(d.value!.billing)
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    gateBusy.value = false
  }
}
async function ackGate() {
  gateBusy.value = true
  try {
    d.value!.gate = await dispatchApi.gateAck(id.value)
    appStore.showSuccess('已确认恢复分配')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    gateBusy.value = false
  }
}
async function clearGateAck() {
  gateBusy.value = true
  try {
    d.value!.gate = await dispatchApi.gateClearAck(id.value)
    appStore.showSuccess('已取消确认')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    gateBusy.value = false
  }
}

// 上游余额和实际倍率
const bill = computed(() => d.value?.billing)
const billingTone = computed(() => (!bill.value?.low ? '' : urgent(bill.value) ? 'text-red-600' : 'text-amber-600'))
const billingWhen = computed(() => {
  const b = bill.value
  if (!b?.at) return '还没读过'
  return `最近读取 ${dt(b.at)}${b.next_at ? ` · 下次 ${dt(b.next_at)}` : ''}`
})
const balanceSub = computed(() => {
  const b = bill.value
  if (!b) return ''
  if (b.balance_at && b.balance_at !== b.at) return `${dt(b.balance_at)} 读到的`
  return b.kind === 'newapi' && b.balance != null ? '上游这个用户的钱包余额' : ''
})
const burnText = computed(() => {
  const b = bill.value
  if (!b?.burn_per_hour) return '还没有两次可比较的读数'
  return `每小时约 ${usd(b.burn_per_hour)}，${b.burn_source === 'balance' ? '按余额下降算（含上游同一用户的其他 Key）' : '只按这个 Key 的扣费算'}`
})
const rateSub = computed(() => {
  const b = bill.value
  if (!b) return ''
  return b.rate != null ? `按原价 ${usd(b.rate_sample)} 的请求算` : (b.rate_note ?? '')
})
const suggest = computed(() => {
  const b = bill.value
  return !!b && b.rate != null && b.rate > 0 && b.account_rate != null && Math.abs(b.account_rate - b.rate) / b.rate > 0.2
})

// 「立即读取」：用账号自己的 Key 只读读一次它的上游（一分钟内读过就直接给结果）
async function readBilling() {
  if (!d.value) return
  reading.value = true
  try {
    d.value.billing = await dispatchApi.billingRead(id.value)
    toastReading(d.value.billing)
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    reading.value = false
  }
}

const id = computed(() => Number(route.params.id))
const a = computed(() => d.value!.account)
const c = computed(() => d.value!.account.cols)
const gname = (gid: number) => d.value?.names.groups[String(gid)] ?? `#${gid}`
// 读余额的结果如实说：读失败 / 没去读不能让页面显示「已读取」
function toastReading(b: { status?: string; message?: string }) {
  const t = readToast(b)
  if (t.kind === 'success') appStore.showSuccess(t.text)
  else if (t.kind === 'warning') appStore.showWarning(t.text)
  else appStore.showInfo(t.text)
}
// 这个账号所在的几个分组策略不同时，分组名下面写清这个分组按哪个策略算（一样就不啰嗦）
const stratText = (v?: GroupRow['strategy']) => (v ? STRATEGY_TEXT[v] : '')
const strategiesDiffer = computed(() => {
  const set = new Set((d.value?.groups ?? []).map((g) => g.strategy ?? ''))
  return set.size > 1
})
// 零流量：显示范围内的请求条全为 0（新账号、停用后一直没请求、或者全被系统层拦下）
const noTraffic = computed(() => {
  const v = d.value
  if (!v) return false
  return v.models.every((m) => m.bars.every((b) => !b.n))
})
async function loadSilence() {
  if (!d.value) return
  silenceBusy.value = true
  try {
    silence.value = await dispatchApi.silence(d.value.account.id)
  } catch {
    silence.value = null
  } finally {
    silenceBusy.value = false
  }
}
const groupsText = computed(() => {
  const ids = a.value.group_ids
  return ids.length > 1 ? `${gname(ids[0])} 等 ${ids.length} 个分组` : ids.length ? gname(ids[0]) : '没有分组'
})
const marksOf = (model: string) => (d.value?.records ?? []).filter((r) => !r.model || r.model === model).map((r) => r.created_at)

// 状态标签下面写是哪些模型（零权重、故障降权这类只在部分线路上的）
function modelsOf(g: GroupRow, s: DispatchState): string | undefined {
  if (s === 'normal') return undefined
  const ms = g.lanes.filter((r) => r.state === s).map((r) => r.model)
  if (!ms.length) return undefined
  return ms.length > 2 ? `${ms.slice(0, 2).join('、')} 等 ${ms.length} 个模型` : ms.join('、')
}

function toggleGroup(gid: number) {
  const s = new Set(openGroups.value)
  if (s.has(gid)) s.delete(gid)
  else s.add(gid)
  openGroups.value = s
}

// 履历：系统处置（账号履历）和人工调整（调整记录）按时间合在一起
const history = computed(() => {
  const since = Date.now() - histDays.value * 24 * 3600 * 1000
  const recs = (d.value?.records ?? []).filter((r) => new Date(r.created_at).getTime() >= since)
  const out: { key: string; at: number; rec?: RecordView; ev?: TimelineEntry }[] = [
    ...recs.map((r) => ({ key: `r${r.id}`, at: new Date(r.created_at).getTime(), rec: r })),
    ...events.value.map((e) => ({ key: `e${e.id}`, at: new Date(e.at).getTime(), ev: e }))
  ]
  return out.sort((x, y) => y.at - x.at)
})

async function load() {
  try {
    const [detail, cfg] = await Promise.all([dispatchApi.account(id.value, gran.value), dispatchApi.config()])
    d.value = detail
    applyOn.value = cfg.config.apply
    error.value = ''
    if (noTraffic.value) void loadSilence()
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  }
}
watch([id, gran], () => {
  if (route.params.id) void load()
}, { immediate: true })

async function loadEvents() {
  try {
    events.value = await dispatchApi.timeline(id.value, histDays.value)
    histError.value = ''
  } catch (e) {
    events.value = []
    histError.value = extractApiErrorMessage(e)
  }
}
watch([id, histDays], () => {
  if (route.params.id) void loadEvents()
}, { immediate: true })

function openAccount(aid: number) {
  openModel.value = ''
  void router.push(`${DISPATCH_BASE}/account/${aid}`)
}

async function undo(rid: number) {
  try {
    await dispatchApi.undo(rid)
    appStore.showSuccess('已恢复原样')
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}

// 「已知，24 小时内不提醒」：看过了（额度用完、等充值之类），到期前这个账号不再亮「需要处理」，到期后问题还在会再亮
async function snooze(on: boolean) {
  try {
    await dispatchApi.snooze(id.value, on)
    appStore.showSuccess(on ? '已记下，24 小时内不再提醒' : '已取消，重新提醒')
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}
const snoozeText = (iso: string) => new Date(iso).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })

function moveAway(p: { accountId: number; models: string[] }) {
  weight.value = { accountId: p.accountId, model: p.models[0], also: p.models.slice(1), note: '这些模型在它身上全部失败', pauseAll: true }
}
</script>
