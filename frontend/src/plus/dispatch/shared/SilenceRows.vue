<!-- [plus] 账号「为什么没有流量」的行：每条线路现在会不会分到、为什么不会（和调度解释同一份决策链） -->
<template>
  <div class="space-y-1.5" data-testid="dispatch-silence-lanes">
    <div v-if="view.note" class="text-xs text-amber-600 dark:text-amber-400">{{ view.note }}</div>
    <div v-if="!view.lanes.length" class="text-sm text-gray-500">账号还没有加入任何分组，或者没有可测的模型。</div>
    <div v-for="l in view.lanes" :key="`${l.group_id}-${l.model}`" class="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm" data-testid="dispatch-silence-lane">
      <span class="font-mono font-semibold">{{ l.model }}</span>
      <span class="text-xs text-gray-400">{{ l.group_name }}</span>
      <Tag :text="GATE_TEXT[l.gate].label" :tone="GATE_TEXT[l.gate].tone" />
      <span class="text-gray-600 dark:text-dark-300">{{ why(l) }}</span>
      <span class="text-xs text-gray-400">如果现在来流量，能分到 {{ l.share }}%</span>
    </div>
    <div v-if="view.last_seen" class="text-xs text-gray-400">网关最近一次请求：{{ dt(view.last_seen) }}</div>
  </div>
</template>

<script setup lang="ts">
import type { SilenceLane, SilenceView } from '../api'
import { dt } from './format'
import { GATE_TEXT, evidenceText } from './reasonText'
import Tag from './Tag.vue'

defineProps<{ view: SilenceView }>()

const why = (l: SilenceLane) => {
  if (!l.reason) return '没有额外限制，会正常参与分配'
  const ev = evidenceText(l.reason)
  return ev ? `${l.reason.detail}（${ev}）` : l.reason.detail
}
</script>
