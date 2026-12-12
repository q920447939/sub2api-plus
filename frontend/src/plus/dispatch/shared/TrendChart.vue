<!-- [plus] 24 小时趋势图：直接复用系统内置的 vue-chartjs（LineChart.vue），按浏览器本地时间展示刻度 -->
<template>
  <div class="grid grid-cols-1 items-center gap-3 sm:grid-cols-[170px_minmax(0,1fr)]" data-testid="dispatch-trend-chart">
    <div class="min-w-0">
      <div class="text-xs text-gray-500 dark:text-dark-300">{{ title }}</div>
      <div class="mt-0.5 flex flex-wrap items-baseline gap-x-2">
        <span class="text-lg font-bold tabular-nums" :class="toneClass">{{ currentText }}</span>
        <span v-if="subText" class="text-xs text-gray-400 tabular-nums">{{ subText }}</span>
      </div>
      <div v-if="peakLabel" class="text-[11px] text-gray-400 tabular-nums">{{ peakLabel }}</div>
    </div>

    <div class="min-w-0">
      <div
        v-if="!hasValidPoints"
        class="flex h-24 items-center justify-center rounded-lg border border-dashed border-gray-200 text-xs text-gray-400 dark:border-dark-700"
      >
        {{ emptyText || t('plus.dispatchDiag.noTrendData') }}
      </div>
      <LineChart
        v-else
        :lines="chartLines"
        :labels="chartLabels"
        :fmt="formatAxisValue"
        :legend="false"
        :area="true"
        :zero-based="true"
        :height="104"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TrendPoint } from '../api'
import LineChart, { type ChartLine } from './LineChart.vue'

const props = withDefaults(
  defineProps<{
    points: TrendPoint[]
    metric: 'fail_rate' | 'ttft' | 'cache'
    title: string
    currentText: string
    subText?: string
    toneClass?: string
    color?: string
    emptyText?: string
  }>(),
  {
    subText: '',
    toneClass: '',
    color: '',
    emptyText: ''
  }
)

const { t } = useI18n()

const strokeColor = computed(() => {
  if (props.color) return props.color
  if (props.metric === 'fail_rate') return '#ef4444'
  if (props.metric === 'ttft') return '#f59e0b'
  return '#0d9488'
})

function metricValue(p: TrendPoint): number | null {
  if (props.metric === 'fail_rate') {
    const tot = p.client_total ?? p.requests + p.errors + p.limited
    return tot > 0 ? p.client_fail_rate : null
  }
  if (props.metric === 'ttft') {
    return p.ttft_p90_ms != null ? Math.round((p.ttft_p90_ms / 1000) * 10) / 10 : null
  }
  return (p.cache_total ?? 0) > 0 ? p.cache_rate : null
}

const values = computed(() => props.points.map(metricValue))

const hasValidPoints = computed(() => values.value.some((v) => v != null && Number.isFinite(v)))

const peakLabel = computed(() => {
  const valid = values.value.filter((v): v is number => v != null && Number.isFinite(v))
  if (!valid.length) return ''
  const peak = Math.max(...valid)
  return `${t('plus.dispatchDiag.peak')} ${formatAxisValue(peak)}`
})

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

const chartLabels = computed(() =>
  props.points.map((p) => {
    const d = new Date(p.t * 1000)
    return `${pad2(d.getHours())}:00`
  })
)

const chartLines = computed<ChartLine[]>(() => [
  {
    id: props.metric,
    name: props.title,
    color: strokeColor.value,
    values: values.value
  }
])

function formatAxisValue(v: number): string {
  if (!Number.isFinite(v)) return '—'
  if (props.metric === 'ttft') {
    return `${(Math.round(v * 10) / 10).toFixed(1)}s`
  }
  return `${(Math.round(v * 10) / 10).toFixed(1)}%`
}
</script>
