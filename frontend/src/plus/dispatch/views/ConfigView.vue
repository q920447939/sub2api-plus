<!-- [plus] 上游调度台 · 检测配置：定时检测开关；检测项（计划、覆盖、没覆盖的模型、近 24 小时、花费，都能编辑 / 停用 / 删除）；
     检测怎么跑（范围规则写在页面上）；健康分规则（默认和渠道状态同一套，改了马上看到正常 / 降级 / 异常各几个） -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-config">
      <div v-if="!cfg" class="py-16 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
      <template v-else>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="定时检测"><Toggle :model-value="cfg.config.detect" @update:model-value="saveCfg({ detect: $event })" /></Row>
          <Row v-if="health" label="检测健康">
            <span data-testid="dispatch-config-health">正在跑 {{ health.running }} 个、排队 {{ health.queued }} 个<template v-if="health.oldest_wait_seconds">（最久等了 {{ waitText(health.oldest_wait_seconds) }}）</template>；覆盖 <b class="tabular-nums">{{ health.coverage.tested }}</b> / {{ health.coverage.total }} 个 账号 × 模型；近 24 小时 {{ health.runs_24h }} 次检测、{{ health.faults_24h }} 次出错</span>
            <span v-if="health.plans.overdue.length" class="ml-3 text-amber-600 dark:text-amber-400">{{ health.plans.overdue.length }} 个计划到期没跑</span>
            <span v-else-if="health.plans.enabled" class="ml-3 text-gray-500">启用中的计划都在按时跑</span>
          </Row>
        </div>

        <div class="flex items-center px-1 pt-2">
          <span class="text-sm text-gray-500">检测项</span>
          <button type="button" class="btn btn-primary btn-sm ml-auto" data-testid="dispatch-item-new" @click="edit(null)">新建检测项</button>
        </div>
        <div class="card overflow-x-auto p-0">
          <table class="table min-w-[1180px]">
            <thead><tr><th>检测项</th><th>计划</th><th>覆盖</th><th>没覆盖的模型</th><th>近 24 小时</th><th>未通过</th><th>花费</th><th>启用</th><th></th></tr></thead>
            <tbody>
              <tr v-for="it in items" :key="it.id" data-testid="dispatch-item-row">
                <td class="whitespace-nowrap"><div class="font-semibold">{{ it.name }}</div><div class="text-xs text-gray-500">{{ it.spec.name }}</div></td>
                <td class="min-w-[320px]">
                  <div v-if="!it.plans.length" class="text-sm text-gray-400">还没有计划</div>
                  <div v-for="p in it.plans" :key="p.id" class="flex items-center gap-2 py-0.5 text-xs" :class="p.enabled ? '' : 'opacity-50'">
                    <Toggle :model-value="p.enabled" @update:model-value="togglePlan(p.id, $event)" />
                    <span class="min-w-0 flex-1 truncate" :title="planTitle(p)">{{ platformName(p.platform) }} · <span class="font-mono">{{ someNames(p.models) }}</span> · {{ p.account_ids.length ? `${p.account_ids.length} 个账号` : '全部账号' }} · {{ everyText(p.interval_minutes) }}</span>
                    <span class="whitespace-nowrap text-gray-400">测 {{ p.targets }} 个</span>
                    <button type="button" class="whitespace-nowrap text-primary-600 hover:underline" @click="runPlan(p.id)">立即执行</button>
                  </div>
                </td>
                <td class="whitespace-nowrap"><div class="font-semibold tabular-nums">{{ it.covered == null ? '—' : `${it.covered}%` }}<small class="ml-1 text-xs font-normal text-gray-400">的流量</small></div><div class="text-xs text-gray-500">{{ it.targets }} 个账号 × 模型</div></td>
                <td class="whitespace-nowrap">
                  <template v-if="it.missing.length">
                    <div class="font-mono text-sm font-semibold" :title="it.missing.map((m) => `${missName(m.model)}  占流量 ${m.share}%`).join('\n')">{{ missName(it.missing[0].model) }}</div>
                    <div class="text-xs text-gray-500">{{ it.missing.length > 1 ? `等 ${it.missing.length} 个模型 · ` : '' }}占流量 {{ Math.round(it.missing.reduce((s, m) => s + m.share, 0)) }}%</div>
                  </template>
                  <span v-else class="text-gray-400">—</span>
                </td>
                <td class="whitespace-nowrap"><div class="font-semibold tabular-nums">{{ it.runs24 ? `${num(it.runs24)} 次` : '—' }}</div><div class="text-xs text-gray-500">{{ it.spec.judges ? (it.judged24 ? `通过 ${Math.round((it.pass24 * 100) / it.judged24)}%` : '\u00a0') : '只存作品，不判对错' }}</div></td>
                <td class="whitespace-nowrap"><span v-if="it.spec.judges" class="font-semibold tabular-nums" :class="it.failing ? 'text-red-600' : ''">{{ it.failing }} 个</span><span v-else class="text-gray-400">—</span></td>
                <td class="whitespace-nowrap"><div class="font-semibold tabular-nums">{{ it.tokens24 ? tok(it.tokens24) : '—' }}<small v-if="it.tokens24" class="ml-1 text-xs font-normal text-gray-400">token</small></div><div v-if="it.runs24" class="text-xs text-gray-500">平均每次 {{ tok(it.tokens24 / it.runs24) }}</div></td>
                <td><Toggle :model-value="it.enabled" @update:model-value="toggleItem(it, $event)" /></td>
                <td class="whitespace-nowrap text-right">
                  <button type="button" class="btn btn-secondary btn-sm" @click="edit(it)">编辑</button>
                  <button type="button" class="btn btn-ghost btn-sm text-red-600" @click="removing = it">删除</button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">检测怎么跑</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="检测哪些账号"><span class="text-gray-900 dark:text-white">调度开着的 {{ cfg.serving }} 个</span><span class="ml-3">调度已关闭的 {{ cfg.closed }} 个不测</span></Row>
          <Row label="检测哪些模型"><span class="text-gray-900 dark:text-white">计划里选的、账号自己提供的模型</span></Row>
          <Row label="暂停或调低权重的账号"><span class="text-gray-900 dark:text-white">照常检测</span></Row>
          <Row label="同时检测"><NumInput :value="cfg.config.concurrency" @change="saveCfg({ concurrency: $event })" /> 个</Row>
          <Row label="连续出错">检测请求连着 <NumInput :value="cfg.config.fault_runs" @change="saveCfg({ fault_runs: $event })" /> 次出错算「测不了」</Row>
        </div>

        <div class="flex flex-wrap items-center gap-3 px-1 pt-2 text-sm text-gray-500">
          健康分
          <span class="ml-auto inline-flex items-center gap-3 text-xs">
            <span v-for="s in STATUS_ORDER" :key="s" class="inline-flex items-center gap-1.5"><i class="h-2 w-2 rounded-full" :class="STATUS_META[s].dot" />{{ STATUS_META[s].label }} {{ cfg.counts[s] ?? 0 }}</span>
          </span>
        </div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="和渠道状态用同一套规则"><Toggle :model-value="cfg.config.same_as_channel" @update:model-value="saveCfg({ same_as_channel: $event, rules: $event ? cfg.config.rules : { ...cfg.effective_rules } })" /></Row>
          <Row label="正常">健康分不低于 <NumInput :value="R.up_min" :disabled="same" @change="setRule('up_min', $event)" /></Row>
          <Row label="降级">健康分不低于 <NumInput :value="R.warn_min" :disabled="same" @change="setRule('warn_min', $event)" />，再低是异常</Row>
          <Row label="失败率">到 <NumInput :value="Math.round(R.critical_error_rate * 100)" :disabled="same" @change="setRule('critical_error_rate', $event / 100)" /> % 时这一项记 0 分</Row>
          <Row label="首字耗时"><NumInput :value="R.target_ttft_ms / 1000" :disabled="same" @change="setRule('target_ttft_ms', $event * 1000)" /> 秒以内满分，<NumInput :value="R.critical_ttft_ms / 1000" :disabled="same" @change="setRule('critical_ttft_ms', $event * 1000)" /> 秒以上记 0 分</Row>
          <Row label="比重">失败率 <NumInput :value="Math.round(R.error_weight * 100)" :disabled="same" @change="setWeight('error_weight', $event)" />，首字耗时 <NumInput :value="Math.round(R.ttft_weight * 100)" :disabled="same" @change="setWeight('ttft_weight', $event)" />（两项合计 100，改一项另一项自动补齐；缓存命中率不计入健康分）</Row>
          <Row label="最少请求数">状态条每一格 <NumInput :value="R.history_min_sample" :disabled="same" @change="setRule('history_min_sample', $event)" /> 次，当前状态 <NumInput :value="R.min_sample" :disabled="same" @change="setRule('min_sample', $event)" /> 次</Row>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">自动分配</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700" data-testid="dispatch-config-auto">
          <Row label="启用"><Toggle :model-value="au.enabled" @update:model-value="setAuto({ enabled: $event })" /></Row>
          <Row label="策略">
            <Select :model-value="au.strategy" :options="AUTO_STRATEGY_OPTIONS" class="w-40" data-testid="dispatch-config-strategy" @update:model-value="setAutoStrategy" />
          </Row>
          <Row label="分组策略">
            <div class="flex flex-wrap items-center justify-end gap-2" data-testid="dispatch-config-group-strategy">
              <span v-for="g in groupStrategyRows" :key="g.id" class="inline-flex items-center gap-1.5">
                <span class="text-xs text-gray-500">{{ g.name }}</span>
                <Select :model-value="au.strategies?.[String(g.id)] ?? ''" :options="GROUP_STRATEGY_OPTIONS" class="w-36" @update:model-value="setGroupStrategy(g.id, $event)" />
              </span>
              <Select v-if="addableGroups.length" :model-value="0" :options="addableGroupOptions" class="w-40" placeholder="加一个分组…" @update:model-value="addGroupStrategy" />
            </div>
          </Row>
          <Row label="重算">每 <NumInput :value="au.interval_minutes" @change="setAuto({ interval_minutes: $event })" /> 分钟按近 24 小时的真实流量重算一次；每次一个账号的权重最多变 <NumInput :value="au.max_step" @change="setAuto({ max_step: $event })" /> 倍</Row>
          <div class="px-5 py-2.5 text-xs text-gray-400">
            每条线路（分组 × 模型）上，按客户实际要等多久（首字 + 按线路平均长度的生成时间 + 失败折算：换号救回 3 秒、回答中途断开 20 秒、客户看到报错 60 秒）和有效倍率（上游倍率 × 缓存折算）给每个账号打分，权重按得分分配，线路平均是 1。
            均衡两项同等看待；质量优先更看重等待时间，成本优先更看重倍率。上游倍率依次取实测、上游声明、账号倍率，都没有时按同线路的中位数。人工设定优先于自动权重。关闭后自动权重清空，没有人工设定的账号按普通份额分。
          </div>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">故障保护</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="启用"><Toggle :model-value="rt.enabled" @update:model-value="setRt({ enabled: $event })" /></Row>
          <div class="px-5 py-2.5 text-xs text-gray-400">按真实请求的结果，自动降低账号的分配比例或暂停向账号分配请求；仅在「权重设置生效」开启时起作用，已锁定的账号不受影响。</div>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">故障保护 · 降低分配比例</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="统计窗口">最近 <NumInput :value="rt.window_seconds" @change="setRt({ window_seconds: $event })" /> 秒内的请求</Row>
          <Row label="最少请求数">攒到的请求不足 <NumInput :value="rt.min_samples" @change="setRt({ min_samples: $event })" /> 次时，不调整分配比例</Row>
          <Row label="样本条数">窗口里请求不够 <NumInput :value="rt.evidence_samples" @change="setRt({ evidence_samples: $event })" /> 次时，往前多看一会儿凑够，最长看 <NumInput :value="rt.evidence_max_seconds" @change="setRt({ evidence_max_seconds: $event })" /> 秒</Row>
          <Row label="最低分配比例">压低时最低保留原分配比例与 <NumInput :value="pctOf(rt.min_share)" @change="setRt({ min_share: $event / 100 })" /> % 中较小的一个</Row>
          <Row label="对比死区">失败率比同线路其他账号高出不到 <NumInput :value="pctOf(rt.dead_zone)" @change="setRt({ dead_zone: $event / 100 })" /> 个百分点时，不调整</Row>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">故障保护 · 暂停分配与恢复</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="触发条件">窗口内失败达到 <NumInput :value="rt.avoid_failures" @change="setRt({ avoid_failures: $event })" /> 次，且失败率达到 <NumInput :value="pctOf(rt.avoid_rate)" @change="setRt({ avoid_rate: $event / 100 })" /> %</Row>
          <Row label="暂停时长">首次 <NumInput :value="rt.avoid_base_seconds" @change="setRt({ avoid_base_seconds: $event })" /> 秒，再次触发时翻倍，最长 <NumInput :value="rt.avoid_max_seconds" @change="setRt({ avoid_max_seconds: $event })" /> 秒</Row>
          <Row label="恢复档位">暂停结束后，分配上限按 <PctListInput :value="rt.ramp_steps" @change="setRt({ ramp_steps: $event })" /> % 逐档放开，走完回到原分配比例</Row>
          <Row label="升档条件">每档累计成功 <NumInput :value="rt.ramp_successes" @change="setRt({ ramp_successes: $event })" /> 次，且至少停留 <NumInput :value="rt.ramp_stay_seconds" @change="setRt({ ramp_stay_seconds: $event })" /> 秒</Row>
          <Row label="久未升档提示">在同一档停满 <NumInput :value="rt.ramp_stall_minutes" @change="setRt({ ramp_stall_minutes: $event })" /> 分钟仍没有攒够成功次数，页面提示人来处理（没有成功的请求不会自动升档）</Row>
          <Row label="放量验证">账号在一个模型上 <NumInput :value="rt.proven_hours" @change="setRt({ proven_hours: $event })" /> 小时内没有成功过（新账号、新加的模型、很久没流量），先从最低一档放量验证</Row>
          <Row label="小流量保底">放量和恢复期里，每条线路每小时至少分到 <NumInput :value="rt.probe_per_hour" @change="setRt({ probe_per_hour: $event })" /> 次真实请求，流量少的线路也能攒够样本升档</Row>
          <Row label="退档">一档里失败率达到 <NumInput :value="pctOf(rt.ramp_fail_rate)" @change="setRt({ ramp_fail_rate: $event / 100 })" /> %（至少失败 2 次）退回上一档，之后每档停留时间翻倍</Row>
          <div class="px-5 py-2.5 text-xs text-gray-400">首字超时由网关判定，依赖配置项 gateway.openai_first_output_timeout_seconds（仅 OpenAI；0 表示关闭，关闭时系统看不到卡住的请求）。</div>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">故障保护 · 保护与升级</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="最少保留账号数">每条线路至少保留 <NumInput :value="rt.keep_healthy" @change="setRt({ keep_healthy: $event })" /> 个账号不暂停分配；全部账号都在报错时不暂停分配</Row>
          <Row label="反复暂停提示"><NumInput :value="rt.escalate_minutes" @change="setRt({ escalate_minutes: $event })" /> 分钟内第 <NumInput :value="rt.escalate_count" @change="setRt({ escalate_count: $event })" /> 次暂停分配时，提示「建议转入受限」</Row>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">故障保护 · 失败归因</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="默认计入">连接失败、408 / 504、429、529、5xx、401、402、403；首字超时、流中断始终计入</Row>
          <Row label="额外计入的状态码"><CodesInput :value="attr.count_statuses" @change="setAttribution('count_statuses', $event)" /></Row>
          <Row label="不计入的状态码"><CodesInput :value="attr.ignore_statuses" @change="setAttribution('ignore_statuses', $event)" /></Row>
          <div class="px-5 py-2.5 text-xs text-gray-400">两栏都可以填多个状态码，用逗号或空格隔开。例如某个上游站点用 403 拦截请求、账号本身没有问题时，可将 403 加入「不计入的状态码」；两边都填写时以「不计入」为准。上游标明「与账号无关」的失败，以及内容超长、签名类错误，始终不计入。</div>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">上游余额和实际倍率</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700" data-testid="dispatch-config-billing">
          <Row label="定时读取"><Toggle :model-value="bl.enabled" @update:model-value="setBilling({ enabled: $event })" /></Row>
          <Row label="读取频率">平时每 <NumInput :value="bl.interval_hours" @change="setBilling({ interval_hours: $event })" /> 小时一次；预计不到 <NumInput :value="bl.alert_hours" @change="setBilling({ alert_hours: $event })" /> 小时用完时，改为每 <NumInput :value="bl.low_interval_hours" @change="setBilling({ low_interval_hours: $event })" /> 小时一次，并在待处理事项里提醒</Row>
          <Row label="实际倍率">近 24 小时的请求按原价至少 $<NumInput :value="bl.min_sample_usd" @change="setBilling({ min_sample_usd: $event })" /> 才算，太少不算</Row>
          <div class="px-5 py-2.5 text-xs text-gray-400">用每个账号自己的 Key 只读请求它的上游：Sub2API 读 /v1/usage，New API 读 /api/usage/token/，每次每个账号一个请求。官方地址、走代理的账号不读。实际倍率 = 上游扣费的增量 ÷ 同一段时间我们按原价算的费用。</div>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">余额与 Key 失效保护</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700" data-testid="dispatch-config-gate">
          <Row label="启用"><Toggle :model-value="gt.enabled" @update:model-value="setGate({ enabled: $event })" /></Row>
          <Row label="读到余额用完时">
            <Select :model-value="gt.mode" :options="GATE_MODE_OPTIONS" class="w-48" data-testid="dispatch-config-gate-mode" @update:model-value="setGateMode" />
          </Row>
          <Row label="读到多久前的算数">读到的余额、Key 状态 <NumInput :value="Math.round(gt.stale_seconds / 3600)" @change="setGate({ stale_seconds: $event * 3600 })" /> 小时内有效，更早的不再据此停分配</Row>
          <Row label="人工确认后">点「确认已充值 · 恢复分配」后，默认先恢复 <NumInput :value="gt.ack_hours" @change="setGate({ ack_hours: $event })" /> 小时</Row>
          <Row label="调用被上游拒绝">同一个账号 <NumInput :value="gt.hot_path_window_seconds" @change="setGate({ hot_path_window_seconds: $event })" /> 秒内被以余额不足拒绝 <NumInput :value="gt.hot_path_failures" @change="setGate({ hot_path_failures: $event })" /> 次，或 Key 鉴权失败 <NumInput :value="gt.key_auth_failures" @change="setGate({ key_auth_failures: $event })" /> 次，就当作余额用完 / Key 失效</Row>
          <div class="px-5 py-2.5 text-xs text-gray-400">
            「仅兜底」：被拦下的账号不再分份额，只在线路上没有别的账号可用时留作兜底，请求照样发给上游，客户端看到的是上游的真实错误，而不是我们返回的 503，适合多数情况。
            「完全不分配」：被拦下的账号不接任何请求；所有账号都被拦时，这条线路直接按没有可用账号处理（客户端看到 503），不会留兜底。
            读取结果会过期；更新的正常结果（读到有余额、调用成功）会直接解除；人工「确认已充值」只压住比确认时间更早的读取结果，之后再有新的余额用完记录会推翻确认。
          </div>
        </div>

        <div class="px-1 pt-2 text-sm text-gray-500">数据保留</div>
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <Row label="作品（存档题）">每个账号 × 模型留最近 <NumInput :value="cfg.config.works_keep" @change="saveCfg({ works_keep: $event })" /> 份，更早的删掉（不按天数；生成失败的记录跟其他检测记录一样留 30 天）</Row>
          <Row label="其他检测记录"><span class="text-gray-900 dark:text-white">30 天</span></Row>
          <Row label="操作日志">留 <NumInput :value="cfg.config.audit_days" @change="saveCfg({ audit_days: $event })" /> 天</Row>
          <Row label="账号履历">留 <NumInput :value="cfg.config.timeline_days" @change="saveCfg({ timeline_days: $event })" /> 天（系统自动处置的记录：暂停分配、压到最低、反复暂停；在账号详情的「履历」里看，最多看近 180 天）</Row>
        </div>
      </template>
    </div>
    <ItemDialog :show="editing" :source="source" :meta="meta" @close="editing = false" @saved="load" />
    <ConfirmDialog
      :show="!!removing" title="删除检测项" danger confirm-text="删除"
      :message="`删除「${removing?.name}」后，它的计划和检测记录都会一起删除，不能恢复。`" @confirm="remove" @cancel="removing = null"
    />
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, defineComponent, h, ref } from 'vue'
import { useRoute } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { STATUS_ORDER } from '@/plus/channelstatus/status'
import { dispatchApi, type Attribution, type AutoConfig, type AutoStrategy, type BillingConfig, type Config, type ConfigView, type DetectHealth, type GateConfig, type HealthRules, type ItemView, type Meta, type Plan, type RuntimeConfig } from '../api'
import ItemDialog from '../shared/ItemDialog.vue'
import { STATUS_META, everyText, num, platformName, someNames, tok } from '../shared/format'

// 设置行：左边粗体标签，右边内容
const Row = defineComponent({
  props: { label: { type: String, required: true } },
  setup: (p, { slots }) => () =>
    h('div', { class: 'flex min-h-[52px] items-center gap-2 px-5 py-2.5 text-sm text-gray-500' }, [
      h('span', { class: 'text-[15px] font-semibold text-gray-900 dark:text-white' }, p.label),
      h('span', { class: 'flex-1' }),
      slots.default?.()
    ])
})
// 数字框：失焦或回车时提交
const NumInput = defineComponent({
  props: { value: { type: Number, required: true }, disabled: Boolean },
  emits: ['change'],
  setup: (p, { emit }) => () =>
    h('input', {
      type: 'number', value: p.value, disabled: p.disabled,
      class: 'input inline-block w-20 px-2 py-1 text-center font-semibold disabled:bg-transparent disabled:shadow-none',
      onChange: (e: Event) => emit('change', Number((e.target as HTMLInputElement).value))
    })
})

// 状态码名单框：用逗号或空格隔开，失焦或回车时提交
const CodesInput = defineComponent({
  props: { value: { type: Array as () => number[], required: true } },
  emits: ['change'],
  setup: (p, { emit }) => () =>
    h('input', {
      type: 'text', value: p.value.join(', '), placeholder: '没有（例：400, 404）',
      class: 'input inline-block w-48 px-2 py-1 text-center font-semibold',
      onChange: (e: Event) =>
        emit('change', (e.target as HTMLInputElement).value.split(/[\s,，、]+/).map(Number).filter((n) => Number.isInteger(n) && n > 0))
    })
})

// 档位框：百分比，用逗号或空格隔开（如 1, 5, 20, 50），失焦或回车时提交
const PctListInput = defineComponent({
  props: { value: { type: Array as () => number[], required: true } },
  emits: ['change'],
  setup: (p, { emit }) => () =>
    h('input', {
      type: 'text', value: p.value.map((x) => Math.round(x * 1000) / 10).join(', '), placeholder: '1, 5, 20, 50',
      class: 'input inline-block w-48 px-2 py-1 text-center font-semibold',
      onChange: (e: Event) =>
        emit('change', (e.target as HTMLInputElement).value.split(/[\s,，、]+/).map(Number).filter((n) => n > 0 && n < 100).map((n) => n / 100))
    })
})

const route = useRoute()
const appStore = useAppStore()
const cfg = ref<ConfigView | null>(null)
const health = ref<DetectHealth | null>(null)
const items = ref<ItemView[]>([])
const meta = ref<Meta | null>(null)
const error = ref('')
const editing = ref(false)
const source = ref<ItemView | null>(null)
const removing = ref<ItemView | null>(null)

const same = computed(() => !!cfg.value?.config.same_as_channel)
const R = computed<HealthRules>(() => (same.value ? cfg.value!.effective_rules : cfg.value!.config.rules))

const groups = ref<{ id: number; name: string }[]>([])

async function load() {
  try {
    const [c, i, m, h] = await Promise.all([dispatchApi.config(), dispatchApi.items(), dispatchApi.meta(), dispatchApi.detectHealth().catch(() => null)])
    health.value = h
    cfg.value = c
    items.value = i
    meta.value = m
    error.value = ''
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  }
  // 分组策略要知道分组叫什么；拿不到就不显示名称以外的部分（不影响保存）
  void dispatchApi.board('hour').then((b) => (groups.value = b.groups.map((g) => ({ id: g.id, name: g.name })))).catch(() => (groups.value = []))
}
void load().then(() => {
  const want = Number(route.query.item)
  const it = items.value.find((x) => x.id === want)
  if (it) edit(it)
})

async function act(fn: () => Promise<unknown>, ok: string) {
  try {
    await fn()
    appStore.showSuccess(ok)
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
  await load()
}

function saveCfg(patch: Partial<Config>) {
  const c = cfg.value!
  return act(async () => {
    cfg.value = await dispatchApi.saveConfig({ ...c.config, ...patch }, c.version)
  }, '已保存')
}
const attr = computed(() => cfg.value?.config.runtime.attribution ?? { ignore_statuses: [], count_statuses: [] })
const rt = computed(() => cfg.value!.config.runtime)
const bl = computed(() => cfg.value!.config.billing)
const gt = computed(() => cfg.value!.config.gate)
const GATE_MODE_OPTIONS = [
  { value: 'fallback', label: '仅兜底（推荐）' },
  { value: 'block', label: '完全不分配' }
]
function setGate(patch: Partial<GateConfig>) {
  void saveCfg({ gate: { ...cfg.value!.config.gate, ...patch } })
}
function setGateMode(v: string | number | boolean | null) {
  setGate({ mode: (v === 'block' ? 'block' : 'fallback') as GateConfig['mode'] })
}
const au = computed(() => cfg.value!.config.auto)
function setAuto(patch: Partial<AutoConfig>) {
  void saveCfg({ auto: { ...cfg.value!.config.auto, ...patch } })
}
const AUTO_STRATEGY_OPTIONS = [
  { value: 'balanced', label: '均衡' },
  { value: 'quality', label: '质量优先' },
  { value: 'cost', label: '成本优先' }
]
function setAutoStrategy(v: string | number | boolean | null) {
  const s = v === 'quality' || v === 'cost' ? v : 'balanced'
  setAuto({ strategy: s as AutoStrategy })
}
// 分组策略：只列出已经单独设过的分组；'' = 继承全局
const GROUP_STRATEGY_OPTIONS = [
  { value: '', label: '继承全局' },
  { value: 'balanced', label: '均衡' },
  { value: 'quality', label: '质量优先' },
  { value: 'cost', label: '成本优先' }
]
const nameOfGroup = (id: number) => groups.value.find((g) => g.id === id)?.name ?? `分组 ${id}`
const groupStrategyRows = computed(() =>
  Object.keys(au.value.strategies ?? {}).map((k) => ({ id: Number(k), name: nameOfGroup(Number(k)) }))
)
const addableGroups = computed(() => groups.value.filter((g) => !(au.value.strategies ?? {})[String(g.id)]))
const addableGroupOptions = computed(() => addableGroups.value.map((g) => ({ value: g.id, label: g.name })))
function setGroupStrategy(id: number, v: string | number | boolean | null) {
  const next = { ...(au.value.strategies ?? {}) }
  if (v === 'quality' || v === 'cost' || v === 'balanced') next[String(id)] = v
  else delete next[String(id)]
  setAuto({ strategies: Object.keys(next).length ? next : undefined })
}
function addGroupStrategy(v: string | number | boolean | null) {
  const id = Number(v)
  if (id > 0) setGroupStrategy(id, au.value.strategy)
}
function setBilling(patch: Partial<BillingConfig>) {
  void saveCfg({ billing: { ...cfg.value!.config.billing, ...patch } })
}
const pctOf = (x: number) => Math.round(x * 100)
function setRt(patch: Partial<RuntimeConfig>) {
  void saveCfg({ runtime: { ...cfg.value!.config.runtime, ...patch } })
}
function setAttribution(k: keyof Attribution, v: number[]) {
  const rt = cfg.value!.config.runtime
  void saveCfg({ runtime: { ...rt, attribution: { ...attr.value, [k]: v } } })
}
function setRule(k: keyof HealthRules, v: number) {
  void saveCfg({ rules: { ...cfg.value!.config.rules, [k]: v } })
}
// 比重两项互补：改一项，另一项 = 100 - 这一项
function setWeight(k: 'error_weight' | 'ttft_weight', pct: number) {
  const v = Math.min(100, Math.max(0, pct)) / 100
  const other = k === 'error_weight' ? 'ttft_weight' : 'error_weight'
  void saveCfg({ rules: { ...cfg.value!.config.rules, [k]: v, [other]: Math.round((1 - v) * 100) / 100 } })
}

const missName = (k: string) => {
  const [p, m] = k.split('|')
  return `${platformName(p)} ${m}`
}
const planTitle = (p: Plan) => {
  const names = (meta.value?.accounts[p.platform] ?? []).filter((a) => p.account_ids.includes(a.id)).map((a) => a.name)
  return `${p.models.join('、')}\n${names.length ? names.join('、') : '全部账号'}`
}

function edit(it: ItemView | null) {
  source.value = it
  editing.value = true
}
const waitText = (sec: number) => (sec >= 3600 ? `${Math.floor(sec / 3600)} 小时 ${Math.floor((sec % 3600) / 60)} 分` : sec >= 60 ? `${Math.floor(sec / 60)} 分钟` : `${sec} 秒`)
const toggleItem = (it: ItemView, on: boolean) => act(() => dispatchApi.toggleItem(it.id, on), on ? '已启用' : '已停用')
const togglePlan = (id: number, on: boolean) => act(() => dispatchApi.togglePlan(id, on), on ? '计划已启用' : '计划已停用')
async function runPlan(id: number) {
  try {
    const r = await dispatchApi.runPlan(id)
    appStore.showSuccess(r.queued ? `已排队 ${r.queued} 次检测` : '没有要测的，或者都已经在排队了')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}
function remove() {
  const it = removing.value!
  removing.value = null
  void act(() => dispatchApi.deleteItem(it.id), '已删除')
}
</script>
