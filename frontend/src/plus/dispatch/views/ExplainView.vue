<!-- [plus] 上游调度台 · 调度诊断：按分组 + 模型看这条线路上每个账号为什么是现在这个结果；或按账号看它在所有线路上的结果。
     和热路径用同一个策略注册表，页面说的和实际调度的是一套。 -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-explain-view">
      <div class="flex flex-wrap items-center gap-3">
        <Select v-model="groupId" :options="groupOptions" :searchable="true" placeholder="选择分组" class="w-56" data-testid="dispatch-explain-group" />
        <Select
          v-if="models.length"
          v-model="modelSelectValue"
          :options="modelOptions"
          :searchable="true"
          :creatable="true"
          clearable
          placeholder="选择模型"
          search-placeholder="搜索或输入模型名"
          class="w-64"
          data-testid="dispatch-explain-model"
        />
        <input v-else v-model.trim="model" class="input w-64 font-mono" placeholder="模型名（先选分组，或直接输入）" data-testid="dispatch-explain-model-input" />
        <Select
          v-model="accountSelectValue"
          :options="accountOptions"
          :searchable="true"
          clearable
          placeholder="选择账号（可选）"
          search-placeholder="搜索账号名称或 ID"
          class="w-64"
          data-testid="dispatch-explain-account"
        >
          <template #option="{ option, selected }">
            <span class="select-option-label flex items-center justify-between gap-2">
              <span class="truncate">{{ option.label }}</span>
              <span v-if="option.description" class="shrink-0 font-mono text-xs text-gray-400">{{ option.description }}</span>
            </span>
            <Icon v-if="selected" name="check" size="sm" class="text-primary-500" :stroke-width="2" />
          </template>
        </Select>
        <button type="button" class="btn btn-primary" :disabled="!canLoad || loading" data-testid="dispatch-explain-load" @click="load">查看原因</button>
        <span class="flex-1" />
        <span class="text-xs text-gray-400">人工设定优先；系统给出的结论都写明了依据和看到的时间</span>
      </div>

      <div v-if="!view && !loading && !error" class="card px-5 py-12 text-center text-sm text-gray-400">
        选一个分组和模型，看这条线路上每个账号能分到多少、为什么；或者选一个账号，看它在所有线路上的结果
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
import Select, { type SelectOption } from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type ExplainView, type Group } from '../api'
import ExplainTable from '../shared/ExplainTable.vue'
import { num } from '../shared/format'

const route = useRoute()
const router = useRouter()
const groups = ref<Group[]>([])
const accounts = ref<Record<string, string>>({})
const servingAccountIds = ref<number[] | null>(null)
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
const modelSelectValue = computed<string | null>({
  get: () => model.value || null,
  set: (v) => {
    model.value = typeof v === 'string' ? v : ''
  }
})
const accountSelectValue = computed<number | null>({
  get: () => (accountId.value > 0 ? accountId.value : null),
  set: (v) => {
    const n = Number(v)
    accountId.value = Number.isFinite(n) && n > 0 ? n : 0
  }
})
const accountOptions = computed<SelectOption[]>(() => {
  const allowed = servingAccountIds.value !== null ? new Set(servingAccountIds.value) : null
  const opts: SelectOption[] = Object.entries(accounts.value)
    .map(([id, name]) => ({ id: Number(id), name }))
    .filter((a) => Number.isFinite(a.id) && a.id > 0 && (!allowed || allowed.has(a.id)))
    .sort((a, b) => a.name.localeCompare(b.name, 'zh-Hans-CN') || a.id - b.id)
    .map((a) => ({ value: a.id, label: a.name, description: `#${a.id}` }))
  if (accountId.value > 0 && !opts.some((o) => o.value === accountId.value)) {
    const name = accounts.value[String(accountId.value)]
    opts.unshift({
      value: accountId.value,
      label: name || `#${accountId.value}`,
      ...(name ? { description: `#${accountId.value}` } : {})
    })
  }
  return opts
})
const hint = computed(() => {
  const v = view.value
  if (!v) return ''
  if (v.group_id && v.model) return `这条线路 ${num(v.rows.length)} 个账号`
  return `${num(v.rows.length)} 条结果`
})

async function loadGroups() {
  try {
    const ov = await dispatchApi.overview(86400)
    groups.value = ov.groups.map((g) => ({ id: g.id, name: g.name, platform: g.platform }))
    accounts.value = ov.names?.accounts ?? {}
    servingAccountIds.value = ov.serving_account_ids ?? null
  } catch {
    groups.value = []
    accounts.value = {}
    servingAccountIds.value = null
  }
}

// 换分组后重新列出它近 24 小时出现的线路模型（含归因 top_model 与分组热门模型）
async function loadModels() {
  const targetGroupId = groupId.value
  if (!targetGroupId) {
    models.value = []
    return
  }
  try {
    const g = await dispatchApi.overviewGroup(targetGroupId, 86400)
    if (groupId.value !== targetGroupId) return
    const seen = new Set<string>()
    const add = (m?: string | null) => {
      const s = (m ?? '').trim()
      if (s && !seen.has(s)) seen.add(s)
    }
    for (const l of g.lanes ?? []) add(l.model)
    for (const a of g.account_attributions ?? []) add(a.top_model)
    for (const m of g.group?.top_models ?? []) add(m.model)
    models.value = Array.from(seen)
  } catch {
    if (groupId.value === targetGroupId) models.value = []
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
  const prevG = groupId.value
  groupId.value = g
  model.value = m
  accountId.value = a
  if (g && g === prevG && !models.value.length) void loadModels()
  if (canLoad.value) void load()
})

void loadGroups()
if (groupId.value) void loadModels()
if (canLoad.value) void load()
</script>
