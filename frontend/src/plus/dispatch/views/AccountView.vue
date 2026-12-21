<!-- [plus] 上游调度台 · 账号详情：一排大数字 + 大状态条；模型列表（同一套列，点开看指标、检测、趋势和同类对比）；
     所在分组（都是这个账号自己在各分组的数据，点开看它在每条线路上的权重来源和原因）；履历（系统处置 + 人工调整，按时间排） -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-account">
      <div class="flex flex-wrap items-center gap-1.5 text-sm text-gray-500 [overflow-wrap:anywhere]">
        <router-link :to="`${DISPATCH_BASE}/board`" class="text-primary-600 hover:underline">上游账号</router-link>
        <template v-if="d"><span class="text-gray-400">›</span><span>{{ displayName(a.name, 'account') || label('account', { id: a.id }) }}</span></template>
      </div>
      <div v-if="!d" class="py-16 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
      <template v-else>
        <div class="flex flex-wrap items-start gap-3">
          <div class="min-w-0 max-w-full [overflow-wrap:anywhere]">
            <h1 class="text-2xl font-bold text-gray-900 dark:text-white">{{ displayName(a.name, 'account') || label('account', { id: a.id }) }}</h1>
            <div class="mb-2.5 mt-1 text-sm text-gray-500">{{ platformName(a.platform) }} · {{ groupsText }} · 最近请求 {{ lastText(a.last_at, a.last_hour) }}</div>
            <Tags :rules="a.rules" :probes="a.probes" :groups="a.group_ids.length" :group-name="gname" :is-new="a.is_new" :created-at="a.created_at" :fail-models="a.fail_models" :guard="a.guard" :state="a.state" :fail-reason="a.fail_reason" :billing="a.billing" :gate="a.gate" @probe="probe = { accountId: a.id, itemId: $event }" />
            <div v-if="a.lock_until" class="mt-1.5 text-xs text-gray-500">已锁定 · {{ lockText(a.lock_until) }} 前系统不自动调整</div>
          </div>
          <div class="ml-auto flex flex-wrap items-center gap-3">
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

        <IncidentPanel :items="d.incidents ?? []" :names="d.names" :account-id="a.id" @changed="load" />

        <ApplyOff v-if="!applyOn && a.rules.length" :rules="a.rules.length" @changed="load" />

        <div class="card grid grid-cols-2 divide-x sm:grid-cols-4 xl:grid-cols-7 divide-gray-100 dark:divide-dark-700">
          <Kpi label="健康分" :value="String(c.score ?? '--')" :sub="STATUS_META[c.status].label" :tone="LV.score(c.score)" />
          <Kpi label="24 小时请求" :value="num(c.n24)" />
          <Kpi label="错误率" :value="pct1(c.err_pct)" :sub="times(c.failed)" :tone="LV.err(c.err_pct)" />
          <Kpi label="首字耗时" :value="c.ttft == null ? '—' : `${c.ttft.toFixed(1)} 秒`" :tone="LV.ttft(c.ttft)" />
          <Kpi label="输出速度" :value="c.tps == null ? '—' : String(Math.round(c.tps))" :sub="c.tps == null ? '' : 'tok/s'" />
          <Kpi label="缓存命中" :value="c.cache == null ? '—' : `${c.cache.toFixed(1)}%`" :sub="c.cache_read ? tok(c.cache_read) : ''" :tone="LV.cache(c.cache)" />
          <Kpi label="7 天成功" :value="num(a.week_ok)" :sub="`失败 ${num(a.week_fail)}`" />
        </div>
        <div class="card px-5 py-4">
          <StatusBar :bars="a.bars" :gran="gran" :marks="a.marks" tall show-axis clickable @select-slot="onSelectSlot" />
        </div>

        <div v-if="d.billing && !billingUnsupported" class="card px-5 py-4" data-testid="dispatch-billing">
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1">
            <div class="text-sm font-semibold">上游余额和实际倍率</div>
            <span class="text-xs text-gray-500">{{ KIND_TEXT[d.billing.kind] }}<template v-if="d.billing.plan"> · {{ d.billing.plan }}</template></span>
            <span class="flex-1" />
            <span class="text-xs text-gray-400">{{ billingWhen }}</span>
            <button type="button" class="btn btn-secondary btn-sm" :disabled="reading" data-testid="dispatch-billing-read" @click="readBilling">{{ label(reading ? 'gateRead' : 'billing_read') }}</button>
          </div>
          <div v-if="d.billing.message" class="mt-1.5 text-xs" :class="d.billing.status === 'failed' ? 'text-red-600' : 'text-gray-500'">{{ d.billing.status === 'failed' ? label('billFailed') : displayName(d.billing.message) }}</div>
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
            <div class="text-sm font-semibold">{{ label('gateTitle') }}</div>
            <Tag :text="gateMeta.text" :tone="gateMeta.tone" data-testid="dispatch-gate-tag" />
            <span class="text-xs text-gray-500">{{ gateWhen }}</span>
            <span class="flex-1" />
            <button v-if="!billingUnsupported" type="button" class="btn btn-secondary btn-sm" :disabled="gateBusy" data-testid="dispatch-gate-probe" @click="probeGate">{{ label(gateBusy ? 'gateRead' : 'gate_probe') }}</button>
            <button v-if="gateAcked" type="button" class="btn btn-secondary btn-sm" :disabled="gateBusy" data-testid="dispatch-gate-clear" @click="clearGateAck">{{ label('gate_clear_ack') }}</button>
            <button v-else-if="d.gate.blocked || d.gate.state?.state === 'empty'" type="button" class="btn btn-primary btn-sm" :disabled="gateBusy" data-testid="dispatch-gate-ack" @click="restoreId = id">{{ restoreTitle }}</button>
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
          <span>履历<span class="ml-2 text-xs text-gray-400">系统处置、人工调整和最近 100 条事项事件，按时间排</span></span>
          <span class="flex-1" />
          <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
            <button v-for="n in HIST_DAYS" :key="n" type="button" class="rounded-md px-3 py-1 text-xs" :class="histDays === n ? 'bg-white font-medium shadow-sm dark:bg-dark-900' : 'text-gray-500'" @click="histDays = n">近 {{ n }} 天</button>
          </div>
        </div>
        <div class="card overflow-hidden p-0" data-testid="dispatch-history">
          <template v-for="h in history" :key="h.key">
            <RecordCard v-if="h.rec" :rec="h.rec" :names="d.names" @undo="undo" @move-away="moveAway" />
            <div v-else-if="h.ev" class="flex flex-wrap items-start gap-3 border-b border-gray-100 px-5 py-2.5 text-sm last:border-0 dark:border-dark-700" data-testid="dispatch-history-event">
              <span class="w-24 shrink-0 pt-0.5 text-xs tabular-nums text-gray-500">{{ dt(h.ev.at) }}</span>
              <Tag :text="EVENT_TEXT[h.ev.kind] ?? h.ev.kind" :tone="h.ev.kind === 'escalate' ? 'red' : h.ev.kind === 'avoid' ? 'dark' : 'amber'" />
              <span class="shrink-0 pt-0.5 font-mono text-xs text-gray-600 dark:text-dark-300">{{ h.ev.model }}</span>
              <span class="min-w-0 flex-1 basis-36 text-gray-700 [overflow-wrap:anywhere] dark:text-dark-200">{{ h.ev.summary }}</span>
            </div>
          </template>
          <div v-if="!history.length" class="py-8 text-center text-sm text-gray-400">{{ histError || `近 ${histDays} 天没有系统处置，也没有人工调整` }}</div>
          <div v-if="hasMoreEvents" class="border-t border-gray-100 px-5 py-3 text-center dark:border-dark-700">
            <button type="button" class="btn btn-secondary btn-sm" :disabled="loadingMoreEvents" data-testid="dispatch-history-load-more" @click="loadMoreEvents">
              {{ loadingMoreEvents ? '加载中…' : '加载更多' }}
            </button>
          </div>
        </div>
      </template>
    </div>
    <ConfirmDialog :show="restoreId !== null" :title="restoreTitle" :message="label('gateEffect')"
                   :confirm-text="restoreTitle" :cancel-text="label('cancel')" @cancel="restoreId = null" @confirm="ackGate">
      <p v-if="d" class="text-sm font-medium [overflow-wrap:anywhere]">{{ displayName(a.name, 'account') || label('account', { id: id }) }} · #{{ id }}</p>
    </ConfirmDialog>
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
import { dispatchApi, type AccountDetail, type DispatchState, type Gran, type GroupRow, type RecordView, type SilenceView, type Slot, type TimelineEntry } from '../api'
import { DISPATCH_BASE } from '../routes'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { useIncidentText, displayName } from '../shared/incidents'
import IncidentPanel from '../shared/IncidentPanel.vue'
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
const TIMELINE_PAGE_SIZE = 50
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
const hasMoreEvents = ref(false)
const loadingMoreEvents = ref(false)
const histError = ref('')
const reading = ref(false)
const gateBusy = ref(false)
const silence = ref<SilenceView | null>(null)
const silenceBusy = ref(false)

const billingUnsupported = computed(() => d.value?.billing?.kind === 'unsupported' || d.value?.billing?.status === 'skipped')

// 余额 / Key 闸门
const { label, actorText, actionText } = useIncidentText()
const restoreId = ref<number | null>(null)
const restoreTitle = computed(() => label(gate.value?.state?.kind === 'key' ? 'keyConfirm' : 'gateConfirm'))
const gate = computed(() => d.value?.gate)
const gateAcked = computed(() => {
  const at = gate.value?.state?.ack_until
  return !!at && new Date(at).getTime() > Date.now()
})
const gateMeta = computed(() => {
  const g = gate.value
  if (!g) return { text: '—', tone: 'gray' as const }
  if (g.blocked) return { text: label(g.state?.kind === 'key' ? 'KEY_INVALID' : 'emptyBalance'), tone: 'red' as const }
  if (gateAcked.value) return { text: label('override'), tone: 'amber' as const }
  if (g.state?.state === 'empty') return { text: label(g.state.kind === 'key' ? 'priorKey' : 'priorEmpty'), tone: 'amber' as const }
  if (g.state?.state === 'ok') return { text: label(billingUnsupported.value ? 'normalRequest' : 'normalBalance'), tone: 'green' as const }
  return { text: label(billingUnsupported.value ? 'unsupported' : 'noReading'), tone: 'gray' as const }
})
const gateWhen = computed(() => {
  const s = gate.value?.state
  if (!s) return billingUnsupported.value ? label('unsupportedHelp') : ''
  return [label(s.source), dt(s.observed_at), s.balance != null ? label('balance') + ' ' + usd(s.balance) : ''].filter(Boolean).join(' · ')
})
const gateText = computed(() => {
  const g = gate.value
  if (!g) return ''
  if (gateAcked.value) return label('gateUntil', { time: dt(g.state?.ack_until) })
  if (g.blocked) {
    const impact = label(g.config?.mode === 'block' ? 'gateBlock' : 'gateFallback')
    return impact + ' · ' + label(g.state?.kind === 'key' ? 'gateKeyAdvice' : 'gateBalanceAdvice')
  }
  if (billingUnsupported.value) return (g.state ? label('unsupportedHelp') + ' · ' : '') + label('unsupportedWait')
  return label('notBlocked')
})
async function probeGate() {
  gateBusy.value = true
  try {
    const account = id.value
    const result = await dispatchApi.gateProbe(account)
    const reading = await dispatchApi.billing(account)
    if (id.value !== account) return
    if (result.read_result === 'accepted') appStore.showInfo(label('accepted'))
    else toastReading(reading)
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    gateBusy.value = false
  }
}
async function ackGate() {
  if (restoreId.value !== id.value || gateBusy.value) return
  restoreId.value = null
  gateBusy.value = true
  try {
    const account = id.value
    await dispatchApi.gateAck(account)
    if (id.value !== account) return
    appStore.showSuccess(label('gateDone'))
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    gateBusy.value = false
  }
}
async function clearGateAck() {
  gateBusy.value = true
  try {
    const account = id.value
    await dispatchApi.gateClearAck(account)
    if (id.value !== account) return
    appStore.showSuccess(label('clearDone'))
    await load()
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
    const account = id.value
    const result = await dispatchApi.billingRead(account)
    if (id.value !== account) return
    if (result.read_result === 'accepted') appStore.showInfo(label('accepted'))
    else toastReading(result)
    await load()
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
  const { kind } = readToast(b)
  if (kind === 'success') appStore.showSuccess(label('billDone'))
  else if (kind === 'warning') appStore.showWarning(label('billFailed'))
  else appStore.showInfo(label('skipped'))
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
let silenceSerial = 0
async function loadSilence() {
  if (!d.value) return
  const token = ++silenceSerial
  silenceBusy.value = true
  try {
    const result = await dispatchApi.silence(d.value.account.id)
    if (token === silenceSerial) silence.value = result
  } catch {
    if (token === silenceSerial) silence.value = null
  } finally {
    if (token === silenceSerial) silenceBusy.value = false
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

function activityTitle(e: NonNullable<AccountDetail['incident_activity']>[number]) {
  if (e.type_code !== 'BALANCE_LOW') return label(e.type_code)
  if (e.member_priority === 'P0') return label('emptyBalance')
  if (e.member_priority === 'P1' || e.member_priority === 'P2') return label('BALANCE_LOW')
  return label('balanceActivity')
}

// 履历：系统处置（账号履历）和人工调整（调整记录）按时间合在一起
const history = computed(() => {
  const since = Date.now() - histDays.value * 24 * 3600 * 1000
  const recs = (d.value?.records ?? []).filter((r) => new Date(r.created_at).getTime() >= since)
  const out: { key: string; at: number; rec?: RecordView; ev?: TimelineEntry }[] = [
    ...recs.map((r) => ({ key: `r${r.id}`, at: new Date(r.created_at).getTime(), rec: r })),
    ...(d.value?.incident_activity ?? []).filter(e => new Date(e.at).getTime() >= since).map(e => ({
      key: 'i' + e.id,
      at: new Date(e.at).getTime(),
      ev: {
        id: e.id, at: e.at, account_id: id.value, kind: label('incident'), model: '', detail: {},
        summary: activityTitle(e) + ' · ' + actionText(e.action) + ' · ' + actorText(e)
      }
    })),
    ...events.value.map((e) => ({ key: `e${e.id}`, at: new Date(e.at).getTime(), ev: e }))
  ]
  return out.sort((x, y) => y.at - x.at)
})

let detailSerial = 0
let timelineSerial = 0
async function load() {
  const token = ++detailSerial
  try {
    const [detail, cfg] = await Promise.all([dispatchApi.account(id.value, gran.value), dispatchApi.config()])
    if (token !== detailSerial) return
    d.value = detail
    applyOn.value = cfg.config.apply
    error.value = ''
    if (noTraffic.value) void loadSilence()
  } catch (e) {
    if (token === detailSerial) error.value = extractApiErrorMessage(e)
  }
}
watch(id, () => {
  restoreId.value = null
  detailSerial++
  silenceSerial++
  d.value = null
  silence.value = null
  silenceBusy.value = false
  error.value = ''
})
watch([id, gran], () => {
  if (route.params.id) void load()
}, { immediate: true })

async function loadEvents() {
  const token = ++timelineSerial
  loadingMoreEvents.value = hasMoreEvents.value = false
  events.value = []
  try {
    const rows = await dispatchApi.timeline(id.value, histDays.value, undefined, TIMELINE_PAGE_SIZE)
    if (token !== timelineSerial) return
    events.value = rows
    hasMoreEvents.value = rows.length === TIMELINE_PAGE_SIZE
    histError.value = ''
  } catch (e) {
    if (token !== timelineSerial) return
    events.value = []
    hasMoreEvents.value = false
    histError.value = extractApiErrorMessage(e)
  }
}

async function loadMoreEvents() {
  if (loadingMoreEvents.value || !events.value.length) return
  const token = timelineSerial
  const minId = Math.min(...events.value.map((e) => e.id))
  loadingMoreEvents.value = true
  try {
    const rows = await dispatchApi.timeline(id.value, histDays.value, minId, TIMELINE_PAGE_SIZE)
    if (token !== timelineSerial) return
    const seen = new Set(events.value.map((e) => e.id))
    for (const r of rows) {
      if (!seen.has(r.id)) {
        events.value.push(r)
        seen.add(r.id)
      }
    }
    hasMoreEvents.value = rows.length === TIMELINE_PAGE_SIZE
  } catch (e) {
    if (token === timelineSerial) appStore.showError(extractApiErrorMessage(e))
  } finally {
    if (token === timelineSerial) loadingMoreEvents.value = false
  }
}

watch([id, histDays], () => {
  if (route.params.id) void loadEvents()
}, { immediate: true })

function onSelectSlot(s: Slot) {
  if (!(s.failed && s.failed > 0) || !d.value) return
  const startMs = s.t * 1000
  const endMs = (s.t + (gran.value === 'day' ? 86400 : 3600)) * 1000
  void router.push({
    path: '/admin/ops',
    query: {
      ...(a.value.platform ? { platform: a.value.platform } : {}),
      account_id: String(a.value.id),
      tr: 'custom',
      start_time: new Date(startMs).toISOString(),
      end_time: new Date(endMs).toISOString(),
      open_error_details: '1',
      error_type: 'upstream'
    }
  })
}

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

const lockText = (iso: string) => new Date(iso).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })

function moveAway(p: { accountId: number; models: string[] }) {
  weight.value = { accountId: p.accountId, model: p.models[0], also: p.models.slice(1), note: '这些模型在它身上全部失败', pauseAll: true }
}
</script>
