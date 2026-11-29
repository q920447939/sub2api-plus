<!-- [plus] 调度记录 · 故障处置：系统自动压低份额、暂停分配了哪些账号 × 模型，原因，何时恢复；最近 24 小时的处置记录。每 5 秒刷新。
     总开关在调度总览，处置规则在「调度配置 → 故障保护」里设置 -->
<template>
  <div class="space-y-4" data-testid="dispatch-runtime">
    <div v-if="v" class="card flex flex-wrap items-center gap-x-6 gap-y-2 px-5 py-4">
      <div class="text-lg font-semibold" :class="sum.tone">{{ sum.headline }}</div>
      <div class="text-sm text-gray-500">近 {{ v.config.escalate_minutes }} 分钟暂停分配 {{ sum.pausedRecent }} 次 · 近 24 小时 {{ sum.pausedDay }} 次</div>
      <span class="flex-1" />
      <router-link :to="`${DISPATCH_BASE}/config`" class="text-sm text-primary-600 hover:underline">处置规则设置</router-link>
    </div>

    <div class="px-1 text-sm text-gray-500">当前状态</div>
    <div class="card overflow-x-auto p-0">
      <table class="table">
        <thead>
          <tr><th>账号</th><th>模型</th><th>当前状态</th><th>近 24 小时请求</th><th>近 {{ v?.config.escalate_minutes ?? 60 }} 分钟暂停分配</th><th>最近失败原因</th><th>最近请求</th></tr>
        </thead>
        <tbody>
          <tr v-for="x in items" :key="`${x.account_id}-${x.model}`">
            <td class="whitespace-nowrap font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${x.account_id}`" class="hover:underline">{{ aname(x.account_id) }}</router-link></td>
            <td class="font-mono text-sm">{{ x.model }}</td>
            <td class="whitespace-nowrap"><span class="badge" :class="nowState(x, squeezed).cls">{{ nowState(x, squeezed).text }}</span></td>
            <td class="whitespace-nowrap tabular-nums">
              <template v-if="x.ok24 + x.fail24 > 0">{{ x.ok24 }} 成功 · <span :class="x.fail24 ? 'font-semibold text-red-600' : ''">{{ x.fail24 }} 失败</span></template>
              <span v-else class="text-gray-400">没有请求</span>
              <div class="text-xs text-gray-400"><template v-if="x.attempts">实时窗口：{{ x.attempts - x.failures }} 成功 · {{ x.failures }} 失败（近 {{ spanText(x, v?.config.window_seconds) }}）</template><template v-else>实时窗口里没有请求</template></div>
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

    <template v-if="v?.squeezed?.length">
      <div class="px-1 text-sm text-gray-500">故障降权</div>
      <div class="card overflow-x-auto p-0">
        <table class="table" data-testid="dispatch-squeezed">
          <thead><tr><th>账号</th><th>分组</th><th>模型</th><th>分配比例</th><th>原因</th></tr></thead>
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
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type RuntimeItem, type RuntimeView } from '../api'
import { DISPATCH_BASE } from '../routes'
import { dt } from './format'
import { ago, nowState, runtimeSummary, spanText, squeezedKeys } from './runtimeText'

const v = ref<RuntimeView | null>(null)
const error = ref('')
let timer: ReturnType<typeof setInterval> | undefined

const aname = (id: number) => v.value?.names.accounts[String(id)] ?? `#${id}`
const gname = (id: number) => v.value?.names.groups[String(id)] ?? `#${id}`
const sum = computed(() => runtimeSummary(v.value))
const squeezed = computed(() => squeezedKeys(v.value))

// 只列有处置动作的和近 10 分钟有请求的，其余的太多会淹没有问题的
const items = computed<RuntimeItem[]>(() => {
  const fresh = Date.now() - 10 * 60 * 1000
  return (v.value?.items ?? []).filter((x) => x.avoid_until || x.ramping || x.avoids_hour > 0 || new Date(x.last_seen).getTime() >= fresh)
})

async function load() {
  try {
    v.value = await dispatchApi.runtime()
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  }
}

onMounted(() => {
  void load()
  timer = setInterval(load, 5000)
})
onBeforeUnmount(() => clearInterval(timer))
</script>
