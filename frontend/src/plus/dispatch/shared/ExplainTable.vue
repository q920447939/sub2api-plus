<!-- [plus] 统一解释表：一条线路（或一个账号的所有线路）上每个账号为什么是现在这个结果。
     结果（正常分配 / 仅兜底 / 不分配）、份额、最重要的原因；悬停看完整依据（每条原因的证据、每个策略层做了什么）。 -->
<template>
  <div data-testid="dispatch-explain-table">
    <div v-if="!view" class="py-12 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
    <template v-else>
      <div v-if="view.lane_dead" class="mb-3 rounded-lg border border-red-200 bg-red-50 px-4 py-2.5 text-sm text-red-700 dark:border-red-900/40 dark:bg-red-900/20 dark:text-red-300" data-testid="dispatch-explain-dead">
        这条线路现在没有可分配的账号：下面每个账号都被停用、人工全停或故障保护排除。请求会直接失败，需要人工处理。
      </div>
      <div v-else-if="view.mode === 'fallback'" class="mb-3 rounded-lg border border-amber-200 bg-amber-50 px-4 py-2.5 text-sm text-amber-700 dark:border-amber-900/40 dark:bg-amber-900/20 dark:text-amber-300" data-testid="dispatch-explain-fallback">
        这条线路只剩零权重账号兜底：正常参与分配的账号都不可用，请求会落到最后那几个账号上，成功率可能很低。
      </div>
      <div v-if="!view.rows.length" class="py-10 text-center text-sm text-gray-400">没有可解释的账号</div>
      <div v-else class="overflow-x-auto">
        <table class="table min-w-[760px]">
          <thead>
            <tr>
              <th>账号</th>
              <th v-if="mixedGroup">分组</th>
              <th v-if="mixedModel">模型</th>
              <th>结果</th>
              <th>目标份额</th>
              <th>基准份额</th>
              <th>原因</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in view.rows" :key="`${r.account_id}-${r.group_id}-${r.model}`" :data-testid="`dispatch-explain-row`">
              <td class="whitespace-nowrap">
                <router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="font-semibold hover:underline">{{ aname(r) }}</router-link>
              </td>
              <td v-if="mixedGroup" class="whitespace-nowrap text-sm">{{ gname(r.group_id) }}</td>
              <td v-if="mixedModel" class="whitespace-nowrap font-mono text-sm">{{ r.model }}</td>
              <td><Tag :text="GATE_TEXT[r.gate].label" :tone="GATE_TEXT[r.gate].tone" /></td>
              <td class="font-semibold tabular-nums">{{ r.included ? shareText(r.pct) : '—' }}</td>
              <td class="tabular-nums text-gray-500">{{ shareText(r.base_pct) }}</td>
              <td class="max-w-[420px] text-sm" :title="rowTip(r)">
                <Tag v-if="r.reason" :text="REASON_TEXT[r.reason.code]?.label ?? r.reason.code" :tone="REASON_TEXT[r.reason.code]?.tone ?? 'gray'" />
                <span class="ml-2 text-gray-600 dark:text-dark-300">{{ rowReason(r) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ExplainRow, ExplainView } from '../api'
import { DISPATCH_BASE } from '../routes'
import Tag from './Tag.vue'
import { shareText } from './rate'
import { GATE_TEXT, REASON_TEXT, rowReason, rowTip } from './reasonText'

const props = defineProps<{ view: ExplainView | null; error?: string }>()

const aname = (r: ExplainRow) => props.view?.names.accounts[String(r.account_id)] || r.account_name || `#${r.account_id}`
const gname = (id: number) => props.view?.names.groups[String(id)] || `#${id}`
const mixedGroup = computed(() => new Set(props.view?.rows.map((r) => r.group_id)).size > 1)
const mixedModel = computed(() => new Set(props.view?.rows.map((r) => r.model)).size > 1)
</script>
