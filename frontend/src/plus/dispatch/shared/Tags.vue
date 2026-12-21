<!-- [plus] 一行的状态标签：新接入、权重设置（写出哪些分组 / 模型）、调用失败多（真实流量）、每个检测项的结果。
     「模型异常」只来自判模型身份的检测项（指纹识别）没通过，和调用失败是两回事。检测项标签可点开详情 -->
<template>
  <div class="flex min-w-[220px] max-w-[440px] flex-wrap items-start gap-x-2.5 gap-y-2">
    <Tag v-if="isNew" text="新接入" tone="violet" :tip="`${createdAt?.slice(0, 10)} 接入`" />
    <Tag v-if="billingTag" v-bind="billingTag" data-testid="dispatch-billing-tag" />
    <Tag v-if="gateTag" v-bind="gateTag" data-testid="dispatch-gate-row-tag" />
    <Tag v-if="paused.length" :text="pausedText" :tone="pausedHard ? 'dark' : 'gray'" :sub="pausedSub" :tip="tipOf(paused)" />
    <Tag v-if="showReduced" :text="STATE_META.reduced.label" :tone="STATE_META.reduced.tone" :tip="STATE_META.reduced.tip" />
    <Tag v-if="showZero" :text="STATE_META.zero.label" :tone="STATE_META.zero.tone" :tip="STATE_META.zero.tip" />
    <Tag v-if="tuned.length" :text="tuned.length === 1 ? `权重 ${ruleText(tuned[0])}` : '权重已调'" tone="tint" :sub="tunedSub" :tip="tipOf(tuned)" />
    <template v-if="!model">
      <Tag v-for="m in modelRules" :key="m.label" :text="m.label" tone="amber" :sub="someNames(m.models)" :tip="m.tip" />
    </template>
    <Tag v-if="fails.length" :text="STATE_META.failing.label" :tone="STATE_META.failing.tone" :sub="failSub" :tip="failTip" />
    <Tag v-for="g in guards" :key="g.model + '-' + g.kind" v-bind="guardTag(g)" />
    <Tag v-for="p in probes" :key="p.item_id" v-bind="probeTag(p)" clickable :data-testid="`dispatch-probe-tag-${p.item_id}`" :data-probe-state="p.state" @click="emit('probe', p.item_id)" />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { BillingBrief, DispatchState, FailModel, GateBrief, GuardTag, ProbeTag, Rule } from '../api'
import { useIncidentText } from './incidents'
import { urgent } from './billingText'
import { ruleText, someNames } from './format'
import Tag from './Tag.vue'
import { STATE_META } from './stateMeta'

const props = defineProps<{
  rules: Rule[]
  probes: ProbeTag[]
  groups: number
  groupName: (id: number) => string
  model?: string // 模型行：只看这个模型的设置
  isNew?: boolean
  createdAt?: string
  failModels?: FailModel[]
  guard?: GuardTag[] // 故障保护的状态（只在账号行和对应模型行显示）
  state?: DispatchState // 调度状态（只在账号行用）：故障降权、零权重
  failReason?: string // 近 24 小时最多的失败原因（只在账号行用），例如「上游余额不足」
  billing?: BillingBrief // 上游余额快用完（只在账号行用）
  gate?: GateBrief // 余额 / Key 闸门（只在账号行用）：明确读到用完时亮「已停分配」
}>()
const emit = defineEmits<{ probe: [itemId: number] }>()

const { label } = useIncidentText()
const own = computed(() => props.rules.filter((r) => (r.model || '') === (props.model || '')))
// 上游余额：已用完或 6 小时内用完是红色；悬停写余额和预计用完的时间
const billingTag = computed(() => {
  const b = props.billing
  if (props.model || !b) return null
  if (b.empty) return { text: label('emptyBalance'), tone: 'red' as const, tip: label('summaryEmpty') }
  const n = b.hours_left == null ? null : +b.hours_left.toFixed(1)
  return {
    text: label('BALANCE_LOW'), sub: n == null ? '' : label('remaining', { n }),
    tone: urgent(b) ? ('red' as const) : ('amber' as const),
    tip: n == null ? label('low') : label('balanceWarning', { n })
  }
})
const gateTag = computed(() => {
  const g = props.gate
  if (props.model || !g || g.state !== 'empty') return null
  const key = g.kind === 'key'
  if (g.blocked) return { text: label(key ? 'keyPaused' : 'balancePaused'), tone: 'red' as const, tip: label(key ? 'gateKeyAdvice' : 'gateBalanceAdvice') }
  if (g.acked) return { text: label(key ? 'replaced' : 'paid'), tone: 'amber' as const, tip: label('override') }
  return null
})

const paused = computed(() => own.value.filter((r) => r.weight <= 0))
const tuned = computed(() => own.value.filter((r) => r.weight > 0))
const tipOf = (rs: Rule[]) => rs.map((r) => `${props.groupName(r.group_id)}  ${ruleText(r)}`).join('\n')
const subOf = (rs: Rule[], all: boolean) => (props.groups > 1 && !all ? someNames(rs.map((r) => props.groupName(r.group_id))) : '')
const pausedSub = computed(() => subOf(paused.value, paused.value.length >= props.groups))
// 人工设成权重 0：不分份额的叫「零权重」，连零权重也不接的叫「全停」，不再叫「暂停」，免得和故障保护的「暂停分配」混在一起
const pausedHard = computed(() => paused.value.some((r) => r.hard))
const pausedText = computed(() => (pausedHard.value ? '全停' : STATE_META.zero.label))
// 账号行才看调度状态；人工设成零权重的已经有上面的标签，不重复写
const showReduced = computed(() => !props.model && props.state === 'reduced')
const showZero = computed(() => !props.model && props.state === 'zero' && !paused.value.length)
const tunedSub = computed(() => subOf(tuned.value, false))

const fails = computed(() => props.failModels ?? [])
const failText = (f: FailModel) => `近 ${f.hours} 小时失败 ${f.failed} / ${f.total} 次`
const failSub = computed(() => {
  if (!props.model && props.failReason) return props.failReason
  if (fails.value.length === 1) return props.model ? failText(fails.value[0]) : fails.value[0].model
  return `${fails.value.length} 个模型`
})
const failTip = computed(() => fails.value.map((f) => `${props.model ? '' : f.model + '  '}${failText(f)}（已排除渠道状态里不算失败的错误）`).join('\n'))

// 故障保护：账号行写出是哪个模型，模型行只看这个模型
const guards = computed(() => (props.guard ?? []).filter((g) => !props.model || !g.model || g.model.toLowerCase() === props.model.toLowerCase()))
const clock = (iso?: string) => (iso ? new Date(iso).toLocaleTimeString('zh-CN', { hour12: false }) : '')
function guardTag(g: GuardTag): { text: string; sub?: string; tone: 'amber' | 'red' | 'gray'; tip: string } {
  const sub = props.model ? undefined : g.model
  switch (g.kind) {
    case 'escalate':
      return { text: '反复暂停', sub, tone: 'red', tip: '短时间内多次暂停分配，建议转入受限；目前只记录，由人决定怎么处理' }
    case 'stalled':
      return {
        text: '恢复期久未升档',
        sub: props.model ? `第 ${g.tier}/${g.tiers} 档` : `${g.model} · 第 ${g.tier}/${g.tiers} 档`,
        tone: 'red',
        tip: `分配上限卡在 ${Math.round((g.tier_cap ?? 0) * 100)}%，一直没攒够成功的请求；不会自动放开，请人决定放回、继续压着还是暂停`
      }
    default:
      return { text: '暂停分配中', sub, tone: 'amber', tip: `故障保护暂停了分配，${clock(g.until)} 前不会再给它分请求；之后自动进入恢复期` }
  }
}

// 账号行：单独调过的模型直接写出模型名
const modelRules = computed(() => {
  const mr = props.rules.filter((r) => r.model)
  const out: { label: string; models: string[]; tip: string }[] = []
  for (const [label, pick] of [['模型暂停', (r: Rule) => r.weight <= 0], ['模型权重', (r: Rule) => r.weight > 0]] as const) {
    const rs = mr.filter(pick)
    if (rs.length) out.push({ label, models: [...new Set(rs.map((r) => r.model))], tip: rs.map((r) => `${r.model}  ${props.groupName(r.group_id)}  ${ruleText(r)}`).join('\n') })
  }
  return out
})

function probeTag(p: ProbeTag): { text: string; sub?: string; tone: 'green' | 'oamber' | 'gray' | 'red'; tip?: string } {
  const sub = p.models?.length ? (props.model ? p.short : someNames(p.models)) : p.short
  const untested = !props.model && p.untested?.length ? `${p.untested.length} 个模型未检测` : undefined
  switch (p.state) {
    case 'fail':
      // 判模型身份的检测没通过：识别成了别的模型
      return p.identity ? { text: '模型异常', sub, tone: 'red', tip: `${p.name}：识别成了别的模型\n${(p.models ?? []).join('\n')}` } : { text: `${p.name}未通过`, sub, tone: 'oamber' }
    case 'pass':
      return { text: `${p.name}通过`, sub: untested, tone: 'green', tip: p.untested?.length ? `未检测：${p.untested.join('、')}` : undefined }
    case 'ignored':
      return { text: `${p.name}已标误报`, sub, tone: 'gray' }
    case 'fault':
      return { text: `${p.name}测不了`, sub: props.model ? p.short : sub, tone: 'red' }
    case 'few':
      return { text: `${p.name}数据不足`, sub: props.model ? p.short : undefined, tone: 'gray' }
    default:
      return { text: `${p.name}未检测`, tone: 'gray' }
  }
}
</script>
