<!-- [plus] 「为什么」弹层：一条线路上每个账号为什么是现在这个结果；只看一个账号时列出它在所有线路上的结果。
     和调度解释页同一个表和同一套文案。 -->
<template>
  <BaseDialog :show="!!target" :title="title" width="wide" @close="emit('close')">
    <div v-if="target" data-testid="dispatch-explain">
      <div class="mb-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-gray-500">
        <span v-if="target.groupId && target.model">{{ gname(target.groupId) }} <span class="text-gray-400">·</span> <span class="font-mono">{{ target.model }}</span></span>
        <span v-else-if="target.accountId">{{ aname }}</span>
        <span class="flex-1" />
        <button type="button" class="btn btn-secondary btn-sm" :disabled="loading" data-testid="dispatch-explain-refresh" @click="load">刷新</button>
        <router-link v-if="link" :to="link" class="text-sm text-primary-600 hover:underline" @click="emit('close')">在调度诊断页打开 ›</router-link>
      </div>
      <ExplainTable :view="view" :error="error" />
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type ExplainView } from '../api'
import { DISPATCH_BASE } from '../routes'
import ExplainTable from './ExplainTable.vue'

export interface ExplainTarget {
  accountId?: number
  groupId?: number
  model?: string
}

const props = defineProps<{ target: ExplainTarget | null }>()
const emit = defineEmits<{ close: [] }>()

const view = ref<ExplainView | null>(null)
const error = ref('')
const loading = ref(false)
let seq = 0

const title = computed(() => (props.target?.groupId && props.target?.model ? '为什么是这个结果 · 这条线路' : '为什么是这个结果'))
const aname = computed(() => {
  const id = props.target?.accountId
  return id ? view.value?.names.accounts[String(id)] ?? `#${id}` : ''
})
const gname = (id: number) => view.value?.names.groups[String(id)] || `#${id}`
// 解释页按同样条件打开（账号概览没有单独的查询参数，统一成 group + model）
const link = computed(() => {
  const t = props.target
  if (!t) return ''
  const q: Record<string, string> = {}
  if (t.groupId) q.group_id = String(t.groupId)
  if (t.model) q.model = t.model
  if (t.accountId) q.account_id = String(t.accountId)
  return `${DISPATCH_BASE}/explain?${new URLSearchParams(q).toString()}`
})

async function load() {
  const t = props.target
  if (!t) return
  const n = ++seq
  loading.value = true
  error.value = ''
  try {
    const v = t.groupId && t.model
      ? await dispatchApi.explainLane(t.groupId, t.model)
      : t.accountId
        ? await dispatchApi.explainAccount(t.accountId, t.model ?? '')
        : null
    if (n === seq) view.value = v
  } catch (e) {
    if (n === seq) {
      view.value = null
      error.value = extractApiErrorMessage(e)
    }
  } finally {
    if (n === seq) loading.value = false
  }
}

watch(() => props.target, (t) => {
  if (!t) return
  view.value = null
  void load()
}, { immediate: true })
</script>
