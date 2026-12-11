<!-- [plus] 上游调度台 · 调度诊断：按分组 + 模型看这条线路上每个账号为什么是现在这个结果；或按账号看它在所有线路上的结果。
     和热路径用同一个策略注册表，页面说的和实际调度的是一套。 -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-explain-view">
      <div class="flex flex-wrap items-center gap-3">
        <Select v-model="groupId" :options="groupOptions" placeholder="选择分组" class="w-56" data-testid="dispatch-explain-group" />
        <Select v-if="models.length" v-model="model" :options="modelOptions" placeholder="选择模型" class="w-64" data-testid="dispatch-explain-model" />
        <input v-else v-model.trim="model" class="input w-64 font-mono" placeholder="模型名（先选分组，或直接输入）" data-testid="dispatch-explain-model-input" />
        <input v-model.number="accountId" type="number" min="0" class="input w-44" placeholder="账号 ID（可选）" data-testid="dispatch-explain-account" />
        <button type="button" class="btn btn-primary" :disabled="!canLoad || loading" data-testid="dispatch-explain-load" @click="load">查看原因</button>
        <span class="flex-1" />
        <span class="text-xs text-gray-400">人工设定优先；系统给出的结论都写明了依据和看到的时间</span>
      </div>

      <div v-if="!view && !loading && !error" class="card px-5 py-12 text-center text-sm text-gray-400">
        选一个分组和模型，看这条线路上每个账号能分到多少、为什么；或者只填账号 ID，看它在所有线路上的结果
      </div>
      <div v-else class="card px-5 py-4">
        <div v-if="hint" class="mb-3 text-sm text-gray-500">{{ hint }}</div>
        <ExplainTable :view="view" :error="error" />
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import Select from '@/components/common/Select.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type ExplainView, type Group } from '../api'
import ExplainTable from '../shared/ExplainTable.vue'
import { num } from '../shared/format'

const route = useRoute()
const router = useRouter()
const groups = ref<Group[]>([])
const models = ref<string[]>([])
const groupId = ref(Number(route.query.group_id) || 0)
const model = ref(String(route.query.model ?? ''))
const accountId = ref(Number(route.query.account_id) || 0)
const view = ref<ExplainView | null>(null)
const error = ref('')
const loading = ref(false)
let seq = 0

const canLoad = computed(() => !!accountId.value || (groupId.value > 0 && !!model.value))
const groupOptions = computed(() => groups.value.map((g) => ({ value: g.id, label: g.name })))
const modelOptions = computed(() => models.value.map((m) => ({ value: m, label: m })))
const hint = computed(() => {
  const v = view.value
  if (!v) return ''
  if (v.group_id && v.model) return `这条线路 ${num(v.rows.length)} 个账号`
  return `${num(v.rows.length)} 条结果`
})

async function loadGroups() {
  try {
    const b = await dispatchApi.board('hour')
    groups.value = b.groups
  } catch {
    groups.value = []
  }
}

// 换分组后重新列出它的线路模型
async function loadModels() {
  if (!groupId.value) {
    models.value = []
    return
  }
  try {
    const g = await dispatchApi.overviewGroup(groupId.value)
    models.value = g.lanes.map((l) => l.model)
  } catch {
    models.value = []
  }
}

async function load() {
  if (!canLoad.value) return
  const n = ++seq
  loading.value = true
  error.value = ''
  void syncQuery()
  try {
    const v = groupId.value && model.value
      ? await dispatchApi.explainLane(groupId.value, model.value)
      : await dispatchApi.explainAccount(accountId.value, model.value)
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

function syncQuery() {
  const q: Record<string, string> = {}
  if (groupId.value) q.group_id = String(groupId.value)
  if (model.value) q.model = model.value
  if (accountId.value) q.account_id = String(accountId.value)
  void router.replace({ query: q })
}

// flush: 'sync' —— 从链接进来（route watcher 同时改 groupId 和 model）时，
// 换分组清空模型的逻辑必须立刻跑完，再让 route watcher 写入地址里的模型；
// 默认的异步 flush 会排在 route watcher 后面，把刚设好的模型又清掉。
watch(groupId, () => {
  model.value = ''
  void loadModels()
}, { flush: 'sync' })

watch(() => route.query, (q) => {
  // 从别的页面链接进来（或前进后退）：按地址里的条件重查
  const g = Number(q.group_id) || 0
  const m = String(q.model ?? '')
  const a = Number(q.account_id) || 0
  if (g === groupId.value && m === model.value && a === accountId.value) return
  groupId.value = g
  model.value = m
  accountId.value = a
  if (g) void loadModels()
  if (canLoad.value) void load()
})

void loadGroups()
if (groupId.value) void loadModels()
if (canLoad.value) void load()
</script>
