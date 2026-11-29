<!-- [plus] 调度记录 · 权重调整：每次调整一条，展开看调整前后的对比；可以恢复原样，也能把全部失败的模型从账号身上挪走。
     当前生效的人工设定在各分组页里看 -->
<template>
  <div class="space-y-4" data-testid="dispatch-records">
    <div class="flex flex-wrap items-center gap-3">
      <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
        <button v-for="w in WINDOWS" :key="w.k" type="button" class="rounded-md px-3 py-1 text-sm" :class="win === w.k ? 'bg-white font-medium shadow-sm dark:bg-dark-900' : 'text-gray-500'" @click="win = w.k">{{ w.n }}</button>
      </div>
      <span class="flex-1" />
      <button type="button" class="btn btn-secondary" :disabled="loading" title="刷新" @click="load"><Icon name="refresh" size="md" :class="loading ? 'animate-spin' : ''" /></button>
    </div>
    <div v-if="!data" class="py-16 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
    <div v-else class="card overflow-hidden p-0">
      <RecordCard v-for="(r, i) in data.records" :key="r.id" :rec="r" :names="data.names" :start-open="i === 0" @undo="undo" @move-away="moveAway" />
      <div v-if="!data.records.length" class="py-10 text-center text-sm text-gray-400">还没有调整</div>
    </div>
    <WeightDialog :target="weight" @close="weight = null" @saved="load" />
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type Changes } from '../api'
import RecordCard from './RecordCard.vue'
import WeightDialog, { type WeightTarget } from './WeightDialog.vue'

const WINDOWS = [{ k: 'auto', n: '调整后至今' }, { k: '1', n: '1 小时' }, { k: '6', n: '6 小时' }, { k: '24', n: '24 小时' }]
const appStore = useAppStore()
const data = ref<Changes | null>(null)
const error = ref('')
const loading = ref(false)
const win = ref('auto')
const weight = ref<WeightTarget | null>(null)

async function load() {
  loading.value = true
  try {
    data.value = await dispatchApi.changes(win.value)
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  } finally {
    loading.value = false
  }
}
watch(win, load, { immediate: true })

async function undo(id: number) {
  try {
    await dispatchApi.undo(id)
    appStore.showSuccess('已恢复原样')
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}

function moveAway(p: { accountId: number; models: string[] }) {
  weight.value = { accountId: p.accountId, model: p.models[0], also: p.models.slice(1), note: '这些模型在它身上全部失败', pauseAll: true }
}
</script>
