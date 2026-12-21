<!-- [plus] 状态条：每格一小时（或一天），颜色和渠道状态一致；调整发生的那一格下面标一个小三角 -->
<template>
  <div>
    <div class="relative flex items-stretch" :class="tall ? 'h-9 gap-[3px]' : 'h-[18px] gap-[2px]'">
      <div
        v-for="s in bars"
        :key="s.t"
        class="relative rounded-[2px] hover:opacity-60"
        :class="[
          STATUS_META[s.status].bar,
          fixed ? 'w-[5px] flex-none' : 'min-w-[2px] flex-1',
          tall ? 'rounded-[3px]' : '',
          isSlotClickable(s) ? 'cursor-pointer' : ''
        ]"
        :tabindex="isSlotClickable(s) ? 0 : undefined"
        @mouseenter="onEnter($event, s)"
        @mouseleave="clearHover"
        @focus="onEnter($event, s)"
        @blur="clearHover"
        @click="onSlotClick($event, s)"
        @keydown.enter.stop.prevent="onSlotKey($event, s)"
      >
        <i
          v-if="s.n > 0 && s.status === 'unknown' && (s.failed ?? 0) > 0"
          data-testid="status-bar-sample-fail-dot"
          class="pointer-events-none absolute bottom-[2px] left-1/2 h-1 w-1 -translate-x-1/2 rounded-full bg-red-500"
        />
        <i v-if="marked.has(s.t)" class="pointer-events-none absolute -bottom-[7px] left-1/2 -ml-[3.5px] border-x-[3.5px] border-b-[4px] border-x-transparent border-b-gray-800 dark:border-b-gray-200" />
      </div>
    </div>
    <div v-if="axisTicks.length" data-testid="status-bar-axis" class="mt-2.5 flex justify-between text-xs tabular-nums text-gray-400">
      <span v-for="tk in axisTicks" :key="tk.pos">{{ tk.label }}</span>
    </div>
    <Teleport to="body">
      <div
        v-if="hovered && hoverRect"
        data-testid="status-bar-popover"
        class="pointer-events-none fixed z-[100000020] w-max max-w-[280px] rounded-xl border border-gray-200 bg-white/95 px-3 py-2 text-xs text-gray-700 shadow-lg backdrop-blur dark:border-dark-600 dark:bg-dark-900/95 dark:text-dark-100"
        :style="popoverStyle"
      >
        <div class="font-medium text-gray-900 dark:text-white">
          {{ slotRangeText(hovered.t, gran) }} · {{ STATUS_META[hovered.status].label }}<template v-if="hovered.score != null"> · 健康分 {{ hovered.score }}</template>
        </div>
        <div v-if="hovered.n === 0" class="mt-1 text-gray-500 dark:text-dark-300">
          无真实请求（未分配流量或无调用）
        </div>
        <div v-else-if="hovered.status === 'unknown'" class="mt-1 text-gray-600 dark:text-dark-200">
          样本不足未计分（{{ hovered.n }} 次请求，失败 {{ hovered.failed ?? 0 }} 次）
        </div>
        <div v-else class="mt-1 tabular-nums text-gray-600 dark:text-dark-200">
          {{ hovered.n }} 次请求 · 失败 {{ hovered.failed ?? 0 }} 次<template v-if="hovered.err_pct != null"> · 失败率 {{ hovered.err_pct }}%</template><template v-if="hovered.ttft != null"> · 首字 {{ hovered.ttft }} 秒</template>
        </div>
        <div v-if="(hovered.failed ?? 0) > 0 && hovered.reasons?.length" class="mt-1 text-red-600 dark:text-red-400">
          异常原因：{{ hovered.reasons.join(' · ') }}
        </div>
        <div v-if="marked.has(hovered.t)" class="mt-1 text-primary-600 dark:text-primary-400">
          这段时间调整过权重
        </div>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { Gran, Slot } from '../api'
import { STATUS_META, slotRangeText } from './format'

const props = withDefaults(
  defineProps<{
    bars: Slot[]
    gran?: Gran
    marks?: string[]
    fixed?: boolean
    tall?: boolean
    showAxis?: boolean
    clickable?: boolean
  }>(),
  {
    gran: 'hour',
    marks: () => [],
    fixed: false,
    tall: false,
    showAxis: false,
    clickable: false
  }
)

const emit = defineEmits<{ 'select-slot': [slot: Slot] }>()

const hovered = ref<Slot | null>(null)
const hoverRect = ref<DOMRect | null>(null)

function onEnter(e: Event, s: Slot) {
  const el = e.currentTarget as HTMLElement | null
  if (!el) return
  hovered.value = s
  hoverRect.value = el.getBoundingClientRect()
}

function clearHover() {
  hovered.value = null
  hoverRect.value = null
}

const isSlotClickable = (s: Slot) => props.clickable && (s.failed ?? 0) > 0

function onSlotClick(e: MouseEvent, s: Slot) {
  if (!isSlotClickable(s)) return
  e.stopPropagation()
  emit('select-slot', s)
}

function onSlotKey(e: KeyboardEvent, s: Slot) {
  if (!isSlotClickable(s)) return
  e.stopPropagation()
  emit('select-slot', s)
}

const popoverStyle = computed(() => {
  const r = hoverRect.value
  if (!r) return {}
  const vw = typeof window !== 'undefined' && window.innerWidth > 0 ? window.innerWidth : 1024
  const pad = 8
  const estHalf = 130
  const centerX = r.left + r.width / 2
  const left = vw > estHalf * 2 + pad * 2
    ? Math.min(Math.max(centerX, pad + estHalf), vw - pad - estHalf)
    : vw / 2
  const below = r.top < 140
  return {
    left: `${left}px`,
    top: below ? `${r.bottom + 8}px` : `${r.top - 8}px`,
    transform: below ? 'translate(-50%, 0)' : 'translate(-50%, -100%)'
  }
})

const pad2 = (n: number) => String(n).padStart(2, '0')
const axisTicks = computed(() => {
  if (!props.showAxis || !props.bars.length) return []
  const n = props.bars.length
  const indices = [0, Math.floor((n - 1) / 4), Math.floor((n - 1) / 2), Math.floor(((n - 1) * 3) / 4), n - 1]
  let prevDayKey = ''
  return indices.map((idx, pos) => {
    if (pos === 4) return { pos, label: '现在' }
    const d = new Date(props.bars[idx].t * 1000)
    const md = `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`
    if (props.gran === 'day') return { pos, label: md }
    const hh = `${pad2(d.getHours())}:00`
    const showDate = pos === 0 || md !== prevDayKey
    prevDayKey = md
    return { pos, label: showDate ? `${md} ${hh}` : hh }
  })
})

watch(() => props.bars, clearHover)

onMounted(() => {
  window.addEventListener('scroll', clearHover, { passive: true, capture: true })
  window.addEventListener('resize', clearHover, { passive: true })
})

onBeforeUnmount(() => {
  window.removeEventListener('scroll', clearHover, { capture: true })
  window.removeEventListener('resize', clearHover)
})

// 调整时间落在哪一格
const marked = computed(() => {
  const out = new Set<number>()
  const starts = props.bars.map((b) => b.t)
  for (const m of props.marks) {
    const t = new Date(m).getTime() / 1000
    let hit = -1
    for (const s of starts) if (s <= t) hit = s
    if (hit >= 0) out.add(hit)
  }
  return out
})
</script>
