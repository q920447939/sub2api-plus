<!-- [plus] 分组页里展开的一条线路：每个账号的基准权重、状态、目标份额 / 实际份额 / 份额偏差；零权重又没有流量的账号收成一行说明 -->
<template>
  <div data-testid="dispatch-lane">
    <div class="overflow-x-auto">
      <table class="table min-w-[860px] table-fixed">
        <colgroup>
          <col class="w-[19%]" /><col class="w-[13%]" /><col class="w-[15%]" /><col class="w-[12%]" /><col class="w-[17%]" /><col class="w-[10%]" /><col class="w-[14%]" />
        </colgroup>
        <thead>
          <tr><th>账号</th><th>基准权重</th><th>状态</th><th>目标份额</th><th>实际份额</th><th>份额偏差</th><th>成功 / 失败</th></tr>
        </thead>
        <tbody>
          <tr v-for="r in lane.rows" :key="r.account_id">
            <td class="truncate font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="hover:underline">{{ aname(r.account_id) }}</router-link></td>
            <td>
              <div class="font-semibold tabular-nums">权重 {{ weightText(r.weight) }}</div>
              <div class="text-xs text-gray-500" :title="sourceTip(r.base_source)">{{ sourceText(r.base_source) }}</div>
            </td>
            <td>
              <Tag :text="STATE_META[r.state].label" :tone="STATE_META[r.state].tone" :tip="STATE_META[r.state].tip" :sub="stateSub(r)" />
              <div v-if="whyText(r)" class="mt-1 text-xs text-gray-500">{{ whyText(r) }}</div>
            </td>
            <td>
              <div class="font-semibold tabular-nums">{{ shareText(r.target) }}</div>
              <div v-if="Math.abs(r.base_pct - r.target) >= 0.5" class="text-xs tabular-nums text-gray-500">基准 {{ shareText(r.base_pct) }}</div>
            </td>
            <td>
              <span class="mr-2 inline-block h-1.5 w-14 overflow-hidden rounded-full bg-gray-100 align-middle dark:bg-dark-700"><i class="block h-full rounded-full bg-gray-400" :style="{ width: `${Math.min(100, r.actual)}%` }" /></span>
              <span class="tabular-nums">{{ shareText(r.actual) }}</span>
            </td>
            <td class="font-semibold tabular-nums" :class="r.recent ? 'text-gray-400' : devTone(r.dev)" :title="r.recent ? '权重刚调整过，近 24 小时的实际份额还含调整前的流量，偏差先不判断' : undefined">{{ r.recent ? '刚调整' : devText(r.dev) }}</td>
            <td class="tabular-nums">{{ num(r.ok) }} <span class="text-gray-400">/</span> <span :class="r.fail && !r.ok ? 'text-red-600' : ''">{{ num(r.fail) }}</span></td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="lane.idle_rows.length" class="space-y-1 border-t border-gray-100 px-5 py-2.5 text-xs text-gray-500 dark:border-dark-700" data-testid="dispatch-lane-idle">
      <div>另有 {{ lane.idle_rows.length }} 个零权重账号近 24 小时没有流量：</div>
      <div v-for="r in lane.idle_rows" :key="r.account_id" data-testid="dispatch-lane-idle-row">
        <router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="font-semibold hover:underline">{{ aname(r.account_id) }}</router-link>
        <span class="text-gray-400"> · </span>{{ sourceText(r.base_source) }}<span class="text-gray-400"> · </span>{{ whyText(r) }}
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { GroupLane, GroupLaneRow, NameMap } from '../api'
import { DISPATCH_BASE } from '../routes'
import Tag from './Tag.vue'
import { STATE_META } from './stateMeta'
import { num } from './format'
import { devText, devTone, shareText, weightText } from './rate'

const props = defineProps<{ lane: GroupLane; names: NameMap }>()

const aname = (id: number) => props.names.accounts[String(id)] ?? `#${id}`
const sourceText = (s: GroupLaneRow['base_source']) => (s === 'manual' ? '人工设定' : s === 'migrate' ? '初始基线' : '默认权重')
const stateSub = (r: GroupLaneRow) => (r.inherited ? '随账号整体' : r.locked ? '已锁定' : undefined)
const sourceTip = (s: GroupLaneRow['base_source']) =>
  s === 'migrate' ? '切换到分配表时，按这个账号近 7 天在这条线路上的实际占比写入的，不是人工设的' : s === 'manual' ? '人工在分组页设定的权重' : '没有设置过权重，按默认权重（一份普通份额）'
// 一句话说明为什么是现在这样：只写运营最常问「为什么没流量」的几种情形
function whyText(r: GroupLaneRow): string {
  if (r.hard) return '人工设成了全停：不接任何请求，线路上没有别的账号时请求会失败'
  if (r.state === 'zero') {
    const from = r.base_source === 'migrate' ? '切换时按近 7 天占比写入的初始基线，当时它在这条线路上没有流量' : r.base_source === 'manual' ? '人工设成了零权重' : '权重为 0'
    return `${from}；不分份额，排在名单最后，前面的账号都失败或被排除时才轮到它`
  }
  if (r.state === 'fresh') return '新接入（创建不足 3 天）：份额从低档起步，攒够成功次数自动升档，走完后按基准权重分'
  return ''
}
</script>
