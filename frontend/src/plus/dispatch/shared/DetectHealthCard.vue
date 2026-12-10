<!-- [plus] 调度总览 · 检测健康卡：当前队列、计划是否到期、覆盖多少钱个账号 × 模型。只读，数字和「待处理事项」同一套口径 -->
<template>
  <div class="card px-5 py-4" data-testid="dispatch-detect-health">
    <div class="flex flex-wrap items-center gap-2 text-sm">
      <span class="font-semibold">检测健康</span>
      <Tag :text="health.enabled ? '定时检测已打开' : '定时检测已关闭'" :tone="health.enabled ? 'green' : 'gray'" />
      <span class="text-gray-500">正在跑 {{ health.running }} 个，排队 {{ health.queued }} 个<template v-if="health.oldest_wait_seconds">（最久等了 {{ waitText(health.oldest_wait_seconds) }}）</template></span>
      <span class="flex-1" />
      <span class="text-xs text-gray-400">近 24 小时 {{ health.runs_24h }} 次检测，{{ health.faults_24h }} 次出错</span>
    </div>
    <div class="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-gray-600 dark:text-dark-300">
      <span>覆盖 <b class="tabular-nums">{{ health.coverage.tested }}</b> / {{ health.coverage.total }} 个 账号 × 模型</span>
      <span>启用中的计划 {{ health.plans.enabled }} 个</span>
      <span v-if="health.fault_rate_24h >= 0.3" class="text-red-600 dark:text-red-400">出错率 {{ Math.round(health.fault_rate_24h * 100) }}%：先查账号直连和 Key，再手动重测</span>
    </div>
    <div v-if="health.plans.overdue.length" class="mt-2 space-y-1 text-sm" data-testid="dispatch-detect-overdue">
      <div v-for="p in health.plans.overdue.slice(0, 3)" :key="p.id" class="flex flex-wrap items-center gap-2">
        <Tag text="到期没跑" tone="amber" />
        <span>「{{ p.item_name }}」· {{ platformName(p.platform) }} · 每 {{ p.interval_minutes }} 分钟一次，已经晚了 {{ waitText(p.late_seconds) }}</span>
      </div>
      <div class="text-xs text-gray-400">检测队列可能卡住，或计划被停用；去「检测配置」看看开关和并发。</div>
    </div>
    <div v-else-if="health.plans.enabled" class="mt-2 text-xs text-gray-400">启用中的计划都在按时跑，没有到期没跑的。</div>
  </div>
</template>

<script setup lang="ts">
import type { DetectHealth } from '../api'
import { platformName } from './format'
import Tag from './Tag.vue'

defineProps<{ health: DetectHealth }>()

const waitText = (sec: number) =>
  sec >= 3600 ? `${Math.floor(sec / 3600)} 小时 ${Math.floor((sec % 3600) / 60)} 分` : sec >= 60 ? `${Math.floor(sec / 60)} 分钟` : `${sec} 秒`
</script>
