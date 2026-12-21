<!-- [plus] 分组策略：自动权重按分组覆盖全局默认。只改这里列出来的分组，没设的继承全局。
     用弹层 + 保存/取消：分组策略直接改变流量分配，点错一个下拉框就生效不合适。
     分组改名不影响（设置按分组 ID 存）；被删掉的分组不在这里列出，保存时它的旧设置一起清掉。 -->
<template>
  <BaseDialog :show="show" title="分组策略" width="wide" @close="close">
    <div data-testid="dispatch-group-strategy-dialog">
      <div class="text-sm text-gray-500">
        自动权重按「等待时间」和「倍率」给账号打分。默认所有分组用全局策略
        <b class="text-gray-900 dark:text-white">{{ STRATEGY_TEXT[global] }}</b>；需要区别对待的分组在下面单独选。
      </div>
      <div v-if="!groups.length" class="py-8 text-center text-sm text-gray-400">拿不到分组列表，先到调度总览确认分组在不在</div>
      <template v-else>
        <div class="mt-4 grid grid-cols-[minmax(0,1fr)_14rem] gap-x-5 border-b border-gray-100 px-0.5 pb-2 text-xs text-gray-400 dark:border-dark-700">
          <span>分组</span><span class="text-right">策略</span>
        </div>
        <div class="max-h-[50vh] overflow-y-auto">
          <div
            v-for="g in groups" :key="g.id"
            class="grid grid-cols-[minmax(0,1fr)_14rem] items-center gap-x-5 border-b border-gray-100 px-0.5 py-2.5 last:border-0 dark:border-dark-700"
            data-testid="dispatch-group-strategy-row"
          >
            <div class="min-w-0">
              <div class="truncate text-sm font-semibold">{{ g.name }}</div>
              <div v-if="!draft[String(g.id)]" class="text-xs text-gray-400">继承全局（{{ STRATEGY_TEXT[global] }}）</div>
            </div>
            <Select :model-value="draft[String(g.id)] ?? ''" :options="options" class="w-56 justify-self-end" :data-testid="`dispatch-group-strategy-${g.id}`" @update:model-value="setOne(g.id, $event)" />
          </div>
        </div>
      </template>
    </div>
    <template #footer>
      <div class="flex justify-end gap-3">
        <button type="button" class="btn btn-secondary" @click="close">取消</button>
        <button type="button" class="btn btn-primary" :disabled="!groups.length" data-testid="dispatch-group-strategy-save" @click="save">保存</button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import type { AutoStrategy } from '../api'
import { STRATEGY_TEXT } from './laneText'

const props = defineProps<{
  show: boolean
  groups: { id: number; name: string }[]
  strategies: Record<string, AutoStrategy>
  global: AutoStrategy
}>()
const emit = defineEmits<{ close: []; save: [strategies: Record<string, AutoStrategy> | undefined] }>()

const draft = ref<Record<string, string>>({})
const options = computed(() => [
  { value: '', label: `继承全局（${STRATEGY_TEXT[props.global]}）` },
  { value: 'balanced', label: '均衡' },
  { value: 'quality', label: '质量优先' },
  { value: 'cost', label: '成本优先' }
])

// 每次打开都按当前设置重建草稿；只认还在的分组（已删分组留下的旧键不显示）
watch(
  () => props.show,
  (on) => {
    if (!on) return
    const ids = new Set(props.groups.map((g) => String(g.id)))
    const next: Record<string, string> = {}
    for (const [k, v] of Object.entries(props.strategies ?? {})) if (ids.has(k) && v) next[k] = v
    draft.value = next
  },
  { immediate: true }
)

function setOne(id: number, v: string | number | boolean | null) {
  const s = v === 'quality' || v === 'cost' || v === 'balanced' ? v : ''
  if (s) draft.value = { ...draft.value, [String(id)]: s }
  else {
    const next = { ...draft.value }
    delete next[String(id)]
    draft.value = next
  }
}

function save() {
  const out: Record<string, AutoStrategy> = {}
  for (const [k, v] of Object.entries(draft.value)) {
    if (v === 'balanced' || v === 'quality' || v === 'cost') out[k] = v
  }
  emit('save', Object.keys(out).length ? out : undefined)
  emit('close')
}

function close() {
  emit('close')
}
</script>
