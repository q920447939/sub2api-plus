<!-- [plus] 流量分配 · 每条线路（分组 × 模型）上每个账号「为什么是这个比例」：人工基准 → 系统调整 → 最终比例，原因逐条写出来。
     数据来自 /allocation，和线上选号用的是同一个分配策略（只是打开了解释） -->
<template>
  <div class="space-y-3" data-testid="dispatch-lanes">
    <div class="flex flex-wrap items-center gap-3 px-1 text-sm text-gray-500">
      <span>每条线路现在怎么分</span>
      <span class="text-xs text-gray-400">只列近 24 小时有请求的线路；最终分配比例 = 人工基准 × 系统分配系数，再受分配上限约束</span>
      <label class="ml-auto inline-flex cursor-pointer items-center gap-1.5 text-xs">
        <input v-model="onlyAdjusted" type="checkbox" class="rounded" />只看系统调整过的
      </label>
    </div>
    <div v-for="l in shown" :key="`${l.group_id}|${l.model}`" class="card overflow-x-auto p-0" data-testid="dispatch-lane">
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-gray-100 px-5 py-2.5 dark:border-dark-700">
        <span class="font-semibold">{{ gname(l.group_id) }}</span>
        <span class="font-mono text-sm">{{ l.model || '全部模型' }}</span>
        <span class="text-xs text-gray-500">近 24 小时 {{ l.requests }} 次请求</span>
        <span v-if="l.mode === 'fallback'" class="badge badge-warning">只剩暂停的账号在兜底</span>
        <span v-else-if="l.mode === 'dead'" class="badge badge-danger">没有账号可用</span>
      </div>
      <table class="table">
        <thead>
          <tr><th>账号</th><th>人工基准</th><th>系统调整</th><th>最终分配比例</th><th>依据</th><th></th></tr>
        </thead>
        <tbody>
          <tr v-for="r in l.rows" :key="r.account_id">
            <td class="whitespace-nowrap font-semibold">
              <router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="hover:underline">{{ aname(r.account_id) }}</router-link>
            </td>
            <td class="whitespace-nowrap text-sm tabular-nums">
              权重 {{ weightText(r.weight) }} · {{ r.base_pct }}%
              <span v-if="r.locked" class="ml-1 text-xs text-primary-600">已锁定</span>
            </td>
            <td class="whitespace-nowrap text-sm">
              <template v-if="adjustments(r).length">
                <span v-for="a in adjustments(r)" :key="a.text" class="badge mr-1" :class="a.cls">{{ a.text }}</span>
              </template>
              <span v-else class="text-gray-400">—</span>
            </td>
            <td class="whitespace-nowrap font-semibold tabular-nums">{{ r.pct }}%</td>
            <td class="text-xs text-gray-500">
              <div v-for="(s, i) in r.steps" :key="i">{{ s.layer === BASE_LAYER ? s.note : `${s.layer}：${s.note}` }}</div>
            </td>
            <td class="whitespace-nowrap text-right">
              <button type="button" class="btn btn-secondary btn-sm" data-testid="dispatch-lane-adjust" @click="emit('adjust', { accountId: r.account_id, model: l.model })">调整权重</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="!lanes.length" class="card py-10 text-center text-sm text-gray-400">没有符合的线路</div>
    <button v-if="more > 0" type="button" class="btn btn-secondary btn-sm" @click="all = true">还有 {{ more }} 条线路，显示全部</button>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import type { AllocationView, AllocRow } from '../api'
import { DISPATCH_BASE } from '../routes'

const props = defineProps<{ view: AllocationView }>()
const emit = defineEmits<{ adjust: [target: { accountId: number; model: string }] }>()

// 基准层在解释里的层名（后端 alloc.BaseTable.Name）；其余层都算「系统调整」
const BASE_LAYER = '人工基准'
const LIMIT = 8

const onlyAdjusted = ref(false)
const all = ref(false)

const pct = (x: number) => Math.round(x * 100)
const weightText = (w: number) => String(Math.round(w * 100) / 100)
const aname = (id: number) => props.view.names.accounts[String(id)] ?? `#${id}`
const gname = (id: number) => props.view.names.groups[String(id)] ?? `#${id}`
const touched = (r: AllocRow) => r.steps.some((s) => s.layer !== BASE_LAYER)

function adjustments(r: AllocRow): { text: string; cls: string }[] {
  const out: { text: string; cls: string }[] = []
  if (r.gate === 'block') out.push({ text: '暂停分配', cls: 'badge-danger' })
  else if (r.gate === 'fallback') out.push({ text: '仅兜底', cls: 'badge-warning' })
  if (r.factor < 1) out.push({ text: `分配系数 ${pct(r.factor)}%`, cls: 'badge-warning' })
  if (r.cap < 1) out.push({ text: `分配上限 ${pct(r.cap)}%`, cls: 'badge-warning' })
  return out
}

// 系统调整过的线路排前面，其次按请求数
const lanes = computed(() => {
  const ls = props.view.lanes.filter((l) => !onlyAdjusted.value || l.rows.some(touched))
  return [...ls].sort((a, b) => Number(b.rows.some(touched)) - Number(a.rows.some(touched)) || b.requests - a.requests)
})
const shown = computed(() => (all.value ? lanes.value : lanes.value.slice(0, LIMIT)))
const more = computed(() => lanes.value.length - shown.value.length)
</script>
