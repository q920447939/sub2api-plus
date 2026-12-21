<!-- [plus] 上游调度台 · 操作日志：谁、什么时候、改了什么（写清前 → 后），按类型筛选、搜索 -->
<template>
  <AppLayout>
    <TablePageLayout>
      <template #filters>
        <div class="flex flex-wrap items-center gap-3" data-testid="dispatch-audit">
          <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
            <button v-for="k in KINDS" :key="k.k" type="button" class="rounded-md px-3 py-1 text-sm" :class="kind === k.k ? 'bg-white font-medium shadow-sm dark:bg-dark-900' : 'text-gray-500'" @click="kind = k.k; page = 1">
              {{ k.n }}<span class="ml-1 text-xs text-gray-400">{{ k.k ? counts[k.k] ?? 0 : total0 }}</span>
            </button>
          </div>
          <div class="relative ml-auto w-64">
            <Icon name="search" size="md" class="absolute left-3 top-1/2 -translate-y-1/2 text-gray-400" />
            <input v-model="kw" class="input pl-10" placeholder="搜索内容或操作人" />
          </div>
        </div>
      </template>
      <template #table>
        <div class="table-wrapper">
          <table class="table">
            <thead class="sticky top-0 z-10">
              <tr>
                <th class="w-36">时间</th>
                <th class="w-44">操作人</th>
                <th class="w-28 whitespace-nowrap">类型</th>
                <th>内容</th>
              </tr>
            </thead>
            <tbody>
              <template v-for="x in list" :key="x.id">
                <tr
                  :class="hasDetail(x) ? 'cursor-pointer hover:bg-gray-50/60 dark:hover:bg-dark-700/40' : ''"
                  @click="toggleExpand(x)"
                >
                  <td class="whitespace-nowrap text-sm tabular-nums text-gray-500">{{ dt(x.created_at) }}</td>
                  <td class="whitespace-nowrap">{{ x.operator || '系统' }}</td>
                  <td class="whitespace-nowrap">
                    <Tag :text="KIND_NAME[x.target_type] ?? x.target_type" :tone="KIND_TONE[x.target_type] ?? 'gray'" />
                  </td>
                  <td class="whitespace-normal break-words text-sm">
                    <span>{{ x.summary }}</span>
                    <router-link
                      v-if="accountTargetId(x)"
                      :to="`${DISPATCH_BASE}/account/${accountTargetId(x)}`"
                      class="ml-2 text-xs text-primary-600 hover:underline dark:text-primary-400"
                      data-testid="audit-account-link"
                      @click.stop
                    >查看账号</router-link>
                    <button
                      v-if="hasDetail(x)"
                      type="button"
                      class="ml-2 text-xs text-gray-500 hover:text-gray-800 dark:text-dark-300 dark:hover:text-white"
                      data-testid="audit-expand-btn"
                      @click.stop="toggleExpand(x)"
                    >{{ expandedId === x.id ? '收起明细' : '查看变更' }}</button>
                  </td>
                </tr>
                <tr v-if="expandedId === x.id && hasDetail(x)" data-testid="audit-detail-row" class="bg-gray-50/70 dark:bg-dark-900/40">
                  <td colspan="4" class="whitespace-normal !py-3">
                    <div class="grid gap-3" :class="x.before != null && x.after != null ? 'md:grid-cols-2' : ''">
                      <div v-if="x.before != null" class="min-w-0">
                        <div class="mb-1 text-xs font-medium text-gray-500 dark:text-dark-300">变更前 (before)</div>
                        <pre class="max-h-60 overflow-auto rounded-lg bg-white p-2.5 font-mono text-xs text-gray-700 ring-1 ring-gray-200 dark:bg-dark-800 dark:text-gray-200 dark:ring-dark-700">{{ formatJson(x.before) }}</pre>
                      </div>
                      <div v-if="x.after != null" class="min-w-0">
                        <div class="mb-1 text-xs font-medium text-gray-500 dark:text-dark-300">变更后 (after)</div>
                        <pre class="max-h-60 overflow-auto rounded-lg bg-white p-2.5 font-mono text-xs text-gray-700 ring-1 ring-gray-200 dark:bg-dark-800 dark:text-gray-200 dark:ring-dark-700">{{ formatJson(x.after) }}</pre>
                      </div>
                    </div>
                  </td>
                </tr>
              </template>
              <tr v-if="!list.length"><td colspan="4" class="py-14 text-center text-sm text-gray-400">{{ error || '没有记录' }}</td></tr>
            </tbody>
          </table>
        </div>
      </template>
      <template #pagination>
        <Pagination v-if="total > pageSize" :total="total" :page="page" :page-size="pageSize" @update:page="page = $event" @update:page-size="pageSize = $event; page = 1" />
      </template>
    </TablePageLayout>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import Pagination from '@/components/common/Pagination.vue'
import Icon from '@/components/icons/Icon.vue'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type AuditEntry } from '../api'
import { DISPATCH_BASE } from '../routes'
import { dt } from '../shared/format'
import Tag from '../shared/Tag.vue'

const KINDS = [{ k: '', n: '全部' }, { k: 'weight', n: '权重' }, { k: 'detect', n: '检测' }, { k: 'config', n: '配置' }]
const KIND_NAME: Record<string, string> = { weight: '权重', detect: '检测', config: '配置' }
const KIND_TONE: Record<string, 'tint' | 'green' | 'gray'> = { weight: 'tint', detect: 'green', config: 'gray' }
const ACCOUNT_CONFIG_ACTIONS = new Set(['gate_ack', 'gate_clear_ack', 'snooze', 'unsnooze'])

const list = ref<AuditEntry[]>([])
const total = ref(0)
const counts = ref<Record<string, number>>({})
const error = ref('')
const kind = ref('')
const kw = ref('')
const q = ref('')
const page = ref(1)
const pageSize = ref(50)
const expandedId = ref<number | null>(null)
const total0 = computed(() => Object.values(counts.value).reduce((s, n) => s + n, 0))

const hasDetail = (x: AuditEntry) => x.before != null || x.after != null
function toggleExpand(x: AuditEntry) {
  if (!hasDetail(x)) return
  expandedId.value = expandedId.value === x.id ? null : x.id
}
function accountTargetId(x: AuditEntry): number | null {
  const id = Number(x.target_id)
  if (!Number.isInteger(id) || id <= 0) return null
  if (x.target_type === 'weight') return id
  if (x.target_type === 'config' && ACCOUNT_CONFIG_ACTIONS.has(x.action)) return id
  return null
}
function formatJson(val: unknown): string {
  try {
    return JSON.stringify(val, null, 2)
  } catch {
    return String(val)
  }
}

async function load() {
  try {
    const r = await dispatchApi.audit({ kind: kind.value, q: q.value, page: page.value, page_size: pageSize.value })
    list.value = r.list
    total.value = r.total
    counts.value = r.counts ?? {}
    expandedId.value = null
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  }
}
let timer: ReturnType<typeof setTimeout> | undefined
watch(kw, (v) => {
  clearTimeout(timer)
  timer = setTimeout(() => {
    q.value = v.trim()
    page.value = 1
  }, 300)
})
watch([kind, q, page, pageSize], load, { immediate: true })
</script>
