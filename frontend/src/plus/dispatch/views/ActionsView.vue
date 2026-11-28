<!-- [plus] 上游调度台 · 自动处置：系统自动降低分配比例、暂停分配了哪些账号 × 模型，原因，何时恢复；最近 24 小时的处置记录。处置规则在「调度配置 → 故障保护」里设置 -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-runtime">
      <ApplyOff v-if="v && !v.apply" :rules="0" @changed="load" />

      <!-- 结论 -->
      <div v-if="v" class="card flex flex-wrap items-center gap-x-6 gap-y-2 px-5 py-4">
        <div class="text-lg font-semibold" :class="headline.tone">{{ headline.text }}</div>
        <div class="text-sm text-gray-500">近 {{ v.config.escalate_minutes }} 分钟暂停分配 {{ pausedRecent }} 次 · 近 24 小时 {{ pausedDay }} 次</div>
        <span class="flex-1" />
        <router-link :to="`${DISPATCH_BASE}/config`" class="text-sm text-primary-600 hover:underline">处置规则设置</router-link>
        <span class="text-sm text-gray-500">故障保护</span>
        <Toggle :model-value="v.config.enabled" @update:model-value="save({ enabled: $event })" />
      </div>

      <!-- 当前状态 -->
      <div class="px-1 text-sm text-gray-500">当前状态</div>
      <div class="card overflow-x-auto p-0">
        <table class="table">
          <thead>
            <tr><th>账号</th><th>模型</th><th>当前状态</th><th>近期请求</th><th>近 {{ v?.config.escalate_minutes ?? 60 }} 分钟暂停分配</th><th>最近失败原因</th><th>最近请求</th></tr>
          </thead>
          <tbody>
            <tr v-for="x in items" :key="`${x.account_id}-${x.model}`">
              <td class="whitespace-nowrap font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${x.account_id}`" class="hover:underline">{{ aname(x.account_id) }}</router-link></td>
              <td class="font-mono text-sm">{{ x.model }}</td>
              <td class="whitespace-nowrap"><span class="badge" :class="now(x).cls">{{ now(x).text }}</span></td>
              <td class="whitespace-nowrap tabular-nums">
                <template v-if="x.attempts">{{ x.attempts - x.failures }} 成功 · <span :class="x.failures ? 'font-semibold text-red-600' : ''">{{ x.failures }} 失败</span><span class="ml-1 text-xs text-gray-400">（近 {{ spanText(x) }}）</span></template>
                <span v-else class="text-gray-400">没有请求</span>
              </td>
              <td class="tabular-nums">
                <span :class="x.avoids_hour ? 'font-semibold' : 'text-gray-400'">{{ x.avoids_hour }} 次</span>
                <span v-if="x.escalated_at" class="badge badge-danger ml-2">建议转入受限</span>
              </td>
              <td class="text-sm text-gray-500">{{ x.last_cause || '—' }}</td>
              <td class="whitespace-nowrap text-sm text-gray-500">{{ ago(x.last_seen) }}</td>
            </tr>
            <tr v-if="!items.length"><td colspan="7" class="py-14 text-center text-sm text-gray-400">{{ error || '服务启动以来还没有请求' }}</td></tr>
          </tbody>
        </table>
      </div>
      <div class="px-1 text-xs text-gray-400">只统计真实请求，数据保存在内存中，服务重启后重新累计；客户端主动取消的请求不计入。首字超时类故障依赖网关配置 gateway.openai_first_output_timeout_seconds，该项为 0（关闭）时，系统看不到卡住的请求。</div>

      <!-- 份额被压低的：失败率比同线路其他账号高，或者在恢复期里；暂停分配的见上面「当前状态」 -->
      <template v-if="v?.squeezed?.length">
        <div class="px-1 text-sm text-gray-500">份额被压低的</div>
        <div class="card overflow-x-auto p-0">
          <table class="table" data-testid="dispatch-squeezed">
            <thead>
              <tr><th>账号</th><th>分组</th><th>模型</th><th>分配比例</th><th>原因</th></tr>
            </thead>
            <tbody>
              <tr v-for="x in v.squeezed" :key="`${x.account_id}-${x.group_id}-${x.model}`">
                <td class="whitespace-nowrap font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${x.account_id}`" class="hover:underline">{{ aname(x.account_id) }}</router-link></td>
                <td class="whitespace-nowrap text-sm">{{ gname(x.group_id) }}</td>
                <td class="font-mono text-sm">{{ x.model }}</td>
                <td class="whitespace-nowrap tabular-nums"><span class="text-gray-400">{{ x.base_pct }}%</span> → <b>{{ x.pct }}%</b></td>
                <td class="text-xs text-gray-500">{{ x.why }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>

      <!-- 最近 24 小时 -->
      <div class="px-1 text-sm text-gray-500">最近 24 小时的处置记录</div>
      <div class="card overflow-x-auto p-0">
        <table class="table">
          <thead><tr><th class="w-36">时间</th><th>账号</th><th>模型</th><th>处置内容</th></tr></thead>
          <tbody>
            <tr v-for="e in v?.events ?? []" :key="e.id">
              <td class="whitespace-nowrap text-sm tabular-nums text-gray-500">{{ dt(e.at) }}</td>
              <td class="whitespace-nowrap font-semibold">{{ aname(e.account_id) }}</td>
              <td class="font-mono text-sm">{{ e.model || '全部模型' }}</td>
              <td class="text-sm"><span v-if="e.kind === 'escalate'" class="badge badge-danger mr-2">反复暂停</span>{{ e.summary }}</td>
            </tr>
            <tr v-if="!v?.events.length"><td colspan="4" class="py-10 text-center text-sm text-gray-400">最近 24 小时没有暂停分配过任何账号</td></tr>
          </tbody>
        </table>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import Toggle from '@/components/common/Toggle.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type RuntimeConfig, type RuntimeItem, type RuntimeView } from '../api'
import ApplyOff from '../shared/ApplyOff.vue'
import { DISPATCH_BASE } from '../routes'
import { dt } from '../shared/format'

const appStore = useAppStore()
const v = ref<RuntimeView | null>(null)
const error = ref('')
let timer: ReturnType<typeof setInterval> | undefined

const pct = (x: number) => Math.round(x * 100)
const aname = (id: number) => v.value?.names.accounts[String(id)] ?? `#${id}`
const gname = (id: number) => v.value?.names.groups[String(id)] ?? `#${id}`

// 次数和失败数实际往前看了多久：请求多的账号就是统计窗口，请求少的账号会往前多看一会儿凑够证据
const spanText = (x: RuntimeItem) => {
  const s = x.span_seconds || v.value?.config.window_seconds || 120
  return s % 60 === 0 ? `${s / 60} 分钟` : `${s} 秒`
}
// 份额被压低的账号 × 模型（在任一分组里被压低就算）：状态列不能还写「正常」
const squeezedKeys = computed(() => new Set((v.value?.squeezed ?? []).map((x) => `${x.account_id}|${x.model}`)))

// 只列有处置动作的和近 10 分钟有请求的，其余的太多会淹没有问题的
const items = computed(() => {
  const all = v.value?.items ?? []
  const fresh = Date.now() - 10 * 60 * 1000
  return all.filter((x) => x.avoid_until || x.ramping || x.avoids_hour > 0 || new Date(x.last_seen).getTime() >= fresh)
})
const paused = computed(() => (v.value?.items ?? []).filter((x) => x.avoid_until).length)
// 已降低分配比例的账号 × 模型：恢复期里的，加上因为失败率比同线路高而被压低份额的（同一个账号 × 模型只算一次）
const reduced = computed(() => {
  const keys = new Set<string>()
  for (const x of v.value?.items ?? []) if (!x.avoid_until && x.ramping) keys.add(`${x.account_id}|${x.model}`)
  for (const x of v.value?.squeezed ?? []) keys.add(`${x.account_id}|${x.model}`)
  return keys.size
})
const pausedRecent = computed(() => (v.value?.items ?? []).reduce((s, x) => s + x.avoids_hour, 0))
const pausedDay = computed(() => (v.value?.events ?? []).filter((e) => e.kind === 'avoid').length)

const headline = computed(() => {
  if (!v.value) return { text: '', tone: '' }
  if (!v.value.config.enabled) return { text: '故障保护已关闭', tone: 'text-gray-500' }
  if (!v.value.apply) return { text: '「权重设置生效」已关闭，故障保护不起作用', tone: 'text-amber-600' }
  if (paused.value) return { text: `${paused.value} 个账号 × 模型暂停分配中${reduced.value ? `，${reduced.value} 个已降低分配比例` : ''}`, tone: 'text-red-600' }
  if (reduced.value) return { text: `${reduced.value} 个账号 × 模型已降低分配比例`, tone: 'text-amber-600' }
  return { text: '运行正常，没有账号被降低或暂停分配', tone: 'text-emerald-600' }
})

function now(x: RuntimeItem): { text: string; cls: string } {
  if (x.avoid_until) return { text: `暂停分配至 ${clock(x.avoid_until)}`, cls: 'badge-danger' }
  if (x.ramping && x.stalled) return { text: `恢复期 第 ${x.tier}/${x.tiers} 档（${pct(x.tier_cap ?? 1)}%）· 久未升档，需要人处理`, cls: 'badge-danger' }
  if (x.ramping) return { text: `恢复期 第 ${x.tier}/${x.tiers} 档 · 分配上限 ${pct(x.tier_cap ?? 1)}%`, cls: 'badge-warning' }
  if (squeezedKeys.value.has(`${x.account_id}|${x.model}`)) return { text: '份额被压低（见下表）', cls: 'badge-warning' }
  return { text: '正常', cls: 'badge-success' }
}

const two = (n: number) => String(n).padStart(2, '0')
function clock(iso: string) {
  const d = new Date(iso)
  return `${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}`
}
function ago(iso: string) {
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000))
  if (s < 60) return `${s} 秒前`
  if (s < 3600) return `${Math.round(s / 60)} 分钟前`
  return `${Math.round(s / 3600)} 小时前`
}

async function load() {
  try {
    v.value = await dispatchApi.runtime()
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  }
}

async function save(patch: Partial<RuntimeConfig>) {
  try {
    const c = await dispatchApi.config()
    await dispatchApi.saveConfig({ ...c.config, runtime: { ...c.config.runtime, ...patch } }, c.version)
    appStore.showSuccess('已保存，立即生效')
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}

onMounted(() => {
  void load()
  timer = setInterval(load, 5000)
})
onBeforeUnmount(() => clearInterval(timer))
</script>
