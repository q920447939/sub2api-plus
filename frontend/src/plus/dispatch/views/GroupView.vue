<!-- [plus] 上游调度台 · 分组页：先看每个账号在这个分组承接多少（摘要），再按线路看（目录，有问题的排前面，点开看每个账号的目标份额 / 实际份额 / 份额偏差） -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-group">
      <router-link :to="`${DISPATCH_BASE}/overview`" class="inline-block text-sm text-primary-600 hover:underline">‹ 调度总览</router-link>
      <div v-if="!data" class="py-16 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
      <template v-else>
        <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h1 class="text-2xl font-bold">{{ data.group.name }}</h1>
          <span class="text-sm text-gray-500">{{ platformName(data.group.platform) }} · 在岗账号 {{ data.group.serving }} · 近 24 小时 {{ num(data.group.ok + data.group.fail) }} 次 · 成功率 <b :class="rateTone(rate)">{{ rateText(rate) }}</b></span>
          <span class="flex-1" />
          <button type="button" class="btn btn-secondary" :disabled="loading" title="刷新" @click="load"><Icon name="refresh" size="md" :class="loading ? 'animate-spin' : ''" /></button>
        </div>
        <ApplyOff v-if="!data.apply" :rules="0" @changed="load" />

        <div class="px-1 text-sm text-gray-500">账号 · 在这个分组承接多少<span class="ml-2 text-xs text-gray-400">按各线路请求量折算；目标份额按基准权重和故障保护算出</span></div>
        <div class="card overflow-x-auto p-0">
          <table class="table">
            <thead><tr><th>账号</th><th>状态</th><th>目标份额</th><th>实际份额</th><th>份额偏差</th><th>成功 / 失败</th><th>偏差 ≥10% 的线路</th></tr></thead>
            <tbody>
              <tr v-for="a in data.accounts" :key="a.account_id" data-testid="dispatch-group-account">
                <td class="whitespace-nowrap font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${a.account_id}`" class="hover:underline">{{ aname(a.account_id) }}</router-link></td>
                <td><div class="flex flex-wrap gap-1.5"><Tag v-for="s in a.states" :key="s" :text="STATE_META[s].label" :tone="STATE_META[s].tone" :tip="STATE_META[s].tip" /></div></td>
                <td class="font-semibold tabular-nums">{{ shareText(a.target) }}</td>
                <td class="font-semibold tabular-nums">{{ shareText(a.actual) }}</td>
                <td class="font-semibold tabular-nums" :class="a.recent ? 'text-gray-400' : devTone(a.dev)" :title="a.recent ? '权重刚调整过，近 24 小时的实际份额还含调整前的流量，偏差先不判断' : undefined">{{ a.recent ? '刚调整' : devText(a.dev) }}</td>
                <td class="whitespace-nowrap tabular-nums">{{ num(a.ok) }} <span class="text-gray-400">/</span> <span :class="a.fail && !a.ok ? 'text-red-600' : ''">{{ num(a.fail) }}</span></td>
                <td><Tag v-if="a.off_lanes" :text="`${a.off_lanes} / ${a.lanes}`" tone="amber" /><span v-else class="text-gray-400 tabular-nums">0 / {{ a.lanes }}</span></td>
              </tr>
            </tbody>
          </table>
        </div>

        <div class="px-1 text-sm text-gray-500">人工设定 · {{ data.manual.length }}<span class="ml-2 text-xs text-gray-400">只列人设的权重；切换时生成的初始基线在各线路的「基准权重」里查看，不能撤销</span></div>
        <div class="card overflow-x-auto p-0" data-testid="dispatch-group-manual">
          <table v-if="data.manual.length" class="table">
            <thead><tr><th>账号</th><th>模型</th><th>设置</th><th>谁 · 什么时候 · 为什么</th><th></th></tr></thead>
            <tbody>
              <tr v-for="r in data.manual" :key="`${r.account_id}-${r.model}`" data-testid="dispatch-group-rule">
                <td class="whitespace-nowrap font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="hover:underline">{{ aname(r.account_id) }}</router-link></td>
                <td :class="r.model ? 'font-mono text-sm' : 'text-gray-500'">{{ r.model || '全部模型' }}</td>
                <td><FlowButton :rules="[r]" :groups="1" :model="r.model" @click="weight = { accountId: r.account_id, model: r.model }" /></td>
                <td class="max-w-[360px] truncate text-xs text-gray-500">{{ [r.operator?.split('@')[0], dt(r.created_at), r.note].filter(Boolean).join(' · ') }}</td>
                <td class="text-right"><button type="button" class="btn btn-secondary btn-sm" @click="restore(r)">撤销设定</button></td>
              </tr>
            </tbody>
          </table>
          <div v-else class="py-6 text-center text-sm text-gray-400">这个分组里没有人工设定</div>
        </div>

        <div class="px-1 text-sm text-gray-500">线路 · {{ data.lanes.length }} 条<span class="ml-2 text-xs text-gray-400">有问题的排前面，点开看每个账号；只列近 24 小时有请求的线路</span></div>
        <div class="card divide-y divide-gray-100 p-0 dark:divide-dark-700">
          <div v-for="l in data.lanes" :key="l.model">
            <div class="flex cursor-pointer flex-wrap items-center gap-3 px-5 py-3 hover:bg-gray-50 dark:hover:bg-dark-800" data-testid="dispatch-lane-head" @click="toggle(l.model)">
              <span class="inline-block w-3 text-gray-400 transition-transform" :class="open.has(l.model) ? 'rotate-90' : ''">›</span>
              <span class="font-mono text-sm font-semibold">{{ l.model }}</span>
              <span class="text-xs text-gray-500">近 24 小时 {{ num(l.ok + l.fail) }} 次 · 成功率 <b :class="rateTone(okRate(l.ok, l.fail))">{{ rateText(okRate(l.ok, l.fail)) }}</b></span>
              <span class="flex-1" />
              <Tag v-for="c in chips(l)" :key="c.text" :text="c.text" :tone="c.tone" />
            </div>
            <LaneTable v-if="open.has(l.model)" :lane="l" :names="data.names" class="border-t border-gray-100 dark:border-dark-700" />
          </div>
        </div>
      </template>
    </div>
  <WeightDialog :target="weight" @close="weight = null" @saved="load" />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type GroupDetail, type GroupLane, type Rule } from '../api'
import { DISPATCH_BASE } from '../routes'
import ApplyOff from '../shared/ApplyOff.vue'
import FlowButton from '../shared/FlowButton.vue'
import LaneTable from '../shared/LaneTable.vue'
import Tag from '../shared/Tag.vue'
import WeightDialog, { type WeightTarget } from '../shared/WeightDialog.vue'
import { STATE_META } from '../shared/stateMeta'
import { dt, num, platformName } from '../shared/format'
import { devText, devTone, okRate, rateText, rateTone, shareText } from '../shared/rate'

const route = useRoute()
const appStore = useAppStore()
const data = ref<GroupDetail | null>(null)
const error = ref('')
const loading = ref(false)
const open = ref<Set<string>>(new Set())
const weight = ref<WeightTarget | null>(null)
let loadedId = 0

const groupId = computed(() => Number(route.params.id))
const rate = computed(() => (data.value ? okRate(data.value.group.ok, data.value.group.fail) : null))
const aname = (id: number) => data.value?.names.accounts[String(id)] ?? `#${id}`

async function load() {
  const id = groupId.value
  loading.value = true
  try {
    const v = await dispatchApi.overviewGroup(id)
    if (id !== groupId.value) return
    data.value = v
    // 第一次进这个分组：最需要看的那条线路默认展开；刷新时不改变已经展开的
    if (loadedId !== id) {
      loadedId = id
      const first = v.lanes[0]
      open.value = new Set(first?.bad ? [first.model] : [])
    }
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  } finally {
    loading.value = false
  }
}
watch(groupId, () => { data.value = null; void load() }, { immediate: true })

function toggle(model: string) {
  const s = new Set(open.value)
  if (s.has(model)) s.delete(model)
  else s.add(model)
  open.value = s
}

// 撤销一条人工设定（初始基线不在这个列表里，后端也会拒绝）
async function restore(r: Rule) {
  try {
    await dispatchApi.restore(r.account_id, r.group_id, r.model)
    appStore.showSuccess('已撤销设定')
    await load()
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}

// 线路目录里一行右边的标记：只写需要注意的
function chips(l: GroupLane): { text: string; tone: 'red' | 'amber' | 'gray' }[] {
  const out: { text: string; tone: 'red' | 'amber' | 'gray' }[] = []
  if (l.dead) out.push({ text: '整条线路没有成功请求', tone: 'red' })
  else if (l.failing) out.push({ text: `${l.failing} 个账号调用失败多`, tone: 'red' })
  if (l.guarded) out.push({ text: `${l.guarded} 个账号故障保护中`, tone: 'amber' })
  if (l.only_zero) out.push({ text: '只有零权重账号在接', tone: 'amber' })
  if (l.rows.some((r) => r.recent)) out.push({ text: '权重刚调整，份额偏差待观察', tone: 'gray' })
  if (l.max_dev >= 10) out.push({ text: `份额偏差最大 ${Math.round(l.max_dev)}%`, tone: 'gray' })
  return out
}
</script>
