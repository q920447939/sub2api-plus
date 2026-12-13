<!-- [plus] 分组页里展开的一条线路：每个账号的基准权重、状态、目标份额 / 实际份额 / 份额偏差；零权重又没有流量的账号收成一行说明。
     每行右边「调整」：直接给这个账号在这个分组、这个模型上设权重 -->
<template>
  <div data-testid="dispatch-lane">
    <div class="overflow-x-auto">
      <table class="table min-w-[920px] table-fixed">
        <colgroup>
          <col class="w-[18%]" /><col class="w-[12%]" /><col class="w-[15%]" /><col class="w-[11%]" /><col class="w-[16%]" /><col class="w-[10%]" /><col class="w-[11%]" /><col class="w-[7%]" />
        </colgroup>
        <thead>
          <tr><th>账号</th><th>基准权重</th><th>状态</th><th>目标份额</th><th :title="ACTUAL_TIP">实际份额<span class="font-normal text-gray-400">（最近）</span></th><th :title="DEV_TIP">份额偏差<span class="font-normal text-gray-400">（百分点）</span></th><th>成功 / 失败</th><th></th></tr>
        </thead>
        <tbody>
          <tr v-for="r in lane.rows" :key="r.account_id">
            <td class="truncate font-semibold"><router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="hover:underline">{{ aname(r.account_id) }}</router-link></td>
            <td>
              <div class="font-semibold tabular-nums">权重 {{ weightText(r.weight) }}</div>
              <div class="text-xs text-gray-500" :title="sourceTip(r.base_source)">{{ sourceText(r.base_source) }}<template v-if="r.expires_at"> · {{ expiresText(r.expires_at) }}</template></div>
              <div v-if="r.auto" class="mt-0.5 text-xs text-gray-400" :title="autoTip(r.auto)" data-testid="dispatch-lane-auto">{{ autoText(r.auto) }}</div>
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
              <span class="mr-2 inline-block h-1.5 w-14 overflow-hidden rounded-full bg-gray-100 align-middle dark:bg-dark-700"><i class="block h-full rounded-full bg-gray-400" :style="{ width: lane.no_recent ? '0%' : `${Math.min(100, r.actual)}%` }" /></span>
              <span class="tabular-nums">{{ lane.no_recent ? '—' : shareText(r.actual) }}</span>
              <div class="text-xs tabular-nums text-gray-400">24 小时 {{ shareText(r.actual_24h) }}</div>
            </td>
            <td
              class="font-semibold tabular-nums"
              :class="lane.no_recent || r.recent ? 'text-gray-400' : devTone(r.dev)"
              :title="lane.no_recent ? DEV_TIP : r.recent ? '权重刚调整过（不到 2 小时），实际份额还含调整前的流量，偏差先不判断' : DEV_TIP"
            >
              {{ lane.no_recent ? '—' : r.recent ? '刚调整' : devText(r.dev) }}
            </td>
            <td class="tabular-nums">{{ num(r.ok) }} <span class="text-gray-400">/</span> <span :class="r.fail && !r.ok ? 'text-red-600' : ''">{{ num(r.fail) }}</span></td>
            <td class="text-right"><button type="button" class="btn btn-secondary btn-sm" data-testid="dispatch-lane-adjust" @click="emit('adjust', r.account_id)">调整</button></td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="lane.idle_rows.length" class="space-y-1 border-t border-gray-100 px-5 py-2.5 text-xs text-gray-500 dark:border-dark-700" data-testid="dispatch-lane-idle">
      <div>另有 {{ lane.idle_rows.length }} 个零权重账号近 24 小时没有流量：</div>
      <div v-for="r in lane.idle_rows" :key="r.account_id" data-testid="dispatch-lane-idle-row">
        <router-link :to="`${DISPATCH_BASE}/account/${r.account_id}`" class="font-semibold hover:underline">{{ aname(r.account_id) }}</router-link>
        <span class="text-gray-400"> · </span>{{ sourceText(r.base_source) }}<span class="text-gray-400"> · </span>{{ whyText(r) }}
        <button type="button" class="ml-2 text-primary-600 hover:underline" @click="emit('adjust', r.account_id)">调整</button>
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
import { ACTUAL_TIP, DEV_TIP, autoText, autoTip, expiresText, sourceText, sourceTip, whyText } from './laneText'
import { devText, devTone, shareText, weightText } from './rate'

const props = defineProps<{ lane: GroupLane; names: NameMap }>()
const emit = defineEmits<{ adjust: [accountId: number] }>()

const aname = (id: number) => props.names.accounts[String(id)] ?? `#${id}`
const stateSub = (r: GroupLaneRow) => (r.inherited ? '随账号整体' : r.locked ? '已锁定' : undefined)
</script>
